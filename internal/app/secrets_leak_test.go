package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	internalmcp "github.com/sandrolain/entitybase/internal/mcp"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
	"github.com/sandrolain/entitybase/internal/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const leakMarker = "LEAKMARKER7f3a9c2e"
const controlMarker = "CONTROL7f3a9c2e"

type leakAudit struct{ entries []store.AuditEntry }

func (s *leakAudit) Record(e store.AuditEntry) { s.entries = append(s.entries, e) }

func TestSecretValueLeavesOnlyThroughReveal(t *testing.T) {
	ctx := context.Background()
	var logs bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(oldLogger)
	spanExporter := tracetest.NewInMemoryExporter()
	provider := trace.NewTracerProvider(trace.WithSyncer(spanExporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	defer func() { _ = provider.Shutdown(ctx); otel.SetTracerProvider(oldProvider) }()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "entitybase.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{ReadPoolSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	cat, err := catalog.New(ctx, db, false)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	verifier, err := auth.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := secrets.Parse([]byte(secrets.GenerateKey()))
	if err != nil {
		t.Fatal(err)
	}
	sink := &leakAudit{}
	data := telemetry.Instrument(api.HandlerWithSecrets(1<<20, verifier, nil, sink, nil, 0, 0, keys, cat), "data")
	management := admin.HandlerWithSecrets(db, 1<<20, verifier, nil, sink, nil, true, cat)
	req := func(h http.Handler, method, path, body, match string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if match != "" {
			r.Header.Set("If-Match", match)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	t.Setenv("LEAK_TEST_HOOK", "hook-secret")
	definition := `{"name":"vault","search":["text"],"trash":{},"schema":{"type":"object","properties":{"text":{"type":"string"}},"additionalProperties":false},"secrets":{"value":{"maxSize":"64B"}},"webhooks":[{"name":"events","events":["create","update","delete"],"url":"https://hooks.example/vault","secretEnv":"LEAK_TEST_HOOK"}]}`
	if body := req(management, http.MethodPost, "/_admin/v1/entities", definition, "", http.StatusCreated); strings.Contains(body, leakMarker) {
		t.Fatal("publish leaked secret")
	}
	if body := req(management, http.MethodPost, "/_admin/v1/entities", `{"name":"links","schema":{"type":"object","properties":{"vault_id":{"type":"string"}}},"relations":{"vault_id":{"entity":"vault","kind":"one"}}}`, "", http.StatusCreated); strings.Contains(body, leakMarker) {
		t.Fatal("publish leaked secret")
	}

	base := "/api/v1/entities/vault"
	created := req(data, http.MethodPost, base, `{"text":"`+controlMarker+`"}`, "", http.StatusCreated)
	var record struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
	}
	if err := json.Unmarshal([]byte(created), &record); err != nil {
		t.Fatal(err)
	}
	id := record.ID
	path := base + "/" + id
	assertSafe := func(label, value string) {
		t.Helper()
		for _, marker := range []string{leakMarker, base64.StdEncoding.EncodeToString([]byte(leakMarker)), hex.EncodeToString([]byte(leakMarker))} {
			if strings.Contains(value, marker) {
				t.Errorf("%s contains secret marker %q: %s", label, marker, value)
			}
		}
	}
	put := func(value string, match string, want int) string {
		return req(data, http.MethodPut, path+"/secrets/value", `{"value":"`+value+`"}`, match, want)
	}
	put(leakMarker, `"1"`, http.StatusNoContent)
	if revealed := req(data, http.MethodPost, path+"/secrets/value/reveal", "", "", http.StatusOK); !strings.Contains(revealed, `"value":"`+leakMarker+`"`) {
		t.Fatalf("reveal response: %s", revealed)
	}
	assertSafe("record", req(data, http.MethodGet, path, "", "", http.StatusOK))
	link := req(data, http.MethodPost, "/api/v1/entities/links", `{"vault_id":"`+id+`"}`, "", http.StatusCreated)
	var linked struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(link), &linked); err != nil {
		t.Fatal(err)
	}
	assertSafe("direct expand", req(data, http.MethodGet, "/api/v1/entities/links/"+linked.ID+"?expand=vault_id", "", "", http.StatusOK))
	assertSafe("inverse expand", req(data, http.MethodGet, path+"?expand=links.vault_id", "", "", http.StatusOK))
	req(data, http.MethodDelete, "/api/v1/entities/links/"+linked.ID, "", `"1"`, http.StatusNoContent)
	assertSafe("list", req(data, http.MethodGet, base, "", "", http.StatusOK))
	assertSafe("query", req(data, http.MethodGet, base+"?limit=20", "", "", http.StatusOK))
	assertSafe("search", req(data, http.MethodGet, base+"?search="+controlMarker, "", "", http.StatusOK))
	assertSafe("schema", req(data, http.MethodGet, base+"/schema", "", "", http.StatusOK))
	assertSafe("definition", req(management, http.MethodGet, "/_admin/v1/entities/vault", "", "", http.StatusOK))
	assertSafe("openapi", req(management, http.MethodGet, "/openapi.json", "", "", http.StatusOK))
	assertSafe("changes", req(data, http.MethodGet, base+"/changes", "", "", http.StatusOK))
	assertSafe("trash", req(data, http.MethodGet, base+"/trash", "", "", http.StatusOK))
	assertSafe("deliveries", req(management, http.MethodGet, "/_admin/v1/deliveries", "", "", http.StatusOK))
	assertSafe("validate", req(management, http.MethodPost, "/_admin/v1/entities/vault/validate", definition, "", http.StatusOK))
	put("rotated-"+leakMarker, `"2"`, http.StatusNoContent)
	if got := req(data, http.MethodPost, path+"/secrets/value/reveal", "", "", http.StatusOK); !strings.Contains(got, `"value":"rotated-`+leakMarker+`"`) {
		t.Fatalf("reveal response: %s", got)
	}
	// Invalid requests include the marker to check error and logging paths.
	assertSafe("unknown field error", req(data, http.MethodPatch, path, `{"unknown":"`+leakMarker+`"}`, `"3"`, http.StatusUnprocessableEntity))
	assertSafe("too large secret error", put(strings.Repeat("x", 65)+leakMarker, `"3"`, http.StatusRequestEntityTooLarge))
	assertSafe("wrong If-Match error", put(leakMarker, `"1"`, http.StatusPreconditionFailed))
	r := httptest.NewRequest(http.MethodPatch, path, strings.NewReader("{"+leakMarker))
	w := httptest.NewRecorder()
	data.ServeHTTP(w, r)
	assertSafe("invalid json", w.Body.String())
	assertSafe("invalid create error", req(data, http.MethodPost, base, `{"text":"x","value":"`+leakMarker+`"}`, "", http.StatusUnprocessableEntity))
	assertSafe("invalid patch error", req(data, http.MethodPatch, path, `{"value":"`+leakMarker+`"}`, `"3"`, http.StatusUnprocessableEntity))

	// MCP uses the SDK's in-memory transport, so this test never opens a port.
	t.Run("mcp", func(t *testing.T) {
		server := internalmcp.New(internalmcp.Options{Catalog: cat, Version: "test", MaxBodySize: 1 << 20}).Run
		ct, st := sdk.NewInMemoryTransports()
		go func() { _ = server(ctx, st, func(c context.Context) (context.Context, error) { return c, nil }) }()
		client := sdk.NewClient(&sdk.Implementation{Name: "leak-test", Version: "1"}, nil)
		session, err := client.Connect(ctx, ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = session.Close() }()
		entities, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "list_entities"})
		if err != nil {
			t.Fatal(err)
		}
		assertSafe("MCP list", string(mustJSON(t, entities)))
		list, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		assertSafe("MCP tools", string(mustJSON(t, list)))
		for _, call := range []struct {
			name string
			args map[string]any
		}{{"get", map[string]any{"entity": "vault", "id": id}}, {"query", map[string]any{"entity": "vault"}}, {"query", map[string]any{"entity": "vault", "search": controlMarker}}} {
			result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: call.name, Arguments: call.args})
			if err != nil {
				t.Fatal(err)
			}
			assertSafe("MCP "+call.name, string(mustJSON(t, result)))
		}
		resources, err := session.ListResources(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		assertSafe("MCP resources", string(mustJSON(t, resources)))
	})

	backup := filepath.Join(t.TempDir(), "backup.db")
	if err := sqlite.Backup(ctx, dbPath, backup, 0); err != nil {
		t.Fatal(err)
	}
	controlOnDisk := false
	for _, file := range []string{dbPath, dbPath + "-wal", backup} {
		raw, err := os.ReadFile(file)
		if err != nil {
			if file == dbPath+"-wal" && os.IsNotExist(err) {
				continue
			}
			t.Fatalf("read %s: %v", file, err)
		}
		assertSafe(file, string(raw))
		if file != backup && bytes.Contains(raw, []byte(controlMarker)) {
			controlOnDisk = true
		}
		if file == backup && !bytes.Contains(raw, []byte(controlMarker)) {
			t.Fatal("control marker missing from backup")
		}
	}
	if !strings.Contains(created, controlMarker) {
		t.Fatal("control marker missing from record response")
	}
	if !controlOnDisk {
		t.Fatal("control marker missing from database and WAL")
	}
	var secretRows int
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		secrets, err := tx.ListSecrets(ctx, "vault", id)
		secretRows = len(secrets)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if secretRows != 1 {
		t.Fatalf("expected one secret row before purge, got %d", secretRows)
	}
	trash := req(data, http.MethodDelete, path, "", `"3"`, http.StatusNoContent)
	assertSafe("delete", trash)
	page := req(data, http.MethodGet, base+"/trash", "", "", http.StatusOK)
	assertSafe("trash with a deleted record", page)
	var deleted struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(page), &deleted); err != nil || len(deleted.Items) == 0 {
		t.Fatalf("trash: %s %v", page, err)
	}
	trashID := deleted.Items[0].ID
	assertSafe("restore", req(data, http.MethodPost, base+"/trash/"+trashID+"/restore", "", "", http.StatusOK))
	req(data, http.MethodDelete, path, "", `"4"`, http.StatusNoContent)
	page = req(data, http.MethodGet, base+"/trash", "", "", http.StatusOK)
	if err := json.Unmarshal([]byte(page), &deleted); err != nil || len(deleted.Items) == 0 {
		t.Fatalf("trash after delete: %s %v", page, err)
	}
	req(data, http.MethodDelete, base+"/trash/"+deleted.Items[0].ID, "", "", http.StatusNoContent)
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		secrets, err := tx.ListSecrets(ctx, "vault", id)
		secretRows = len(secrets)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if secretRows != 0 {
		t.Fatalf("record_secrets retains %d rows after purge", secretRows)
	}
	stored, err := db.ListAudit(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	assertSafe("audit entries", string(mustJSON(t, sink.entries))+string(mustJSON(t, stored)))
	assertSafe("logs", logs.String())
	spans := spanExporter.GetSpans()
	if len(stored) == 0 || len(spans) == 0 {
		t.Fatalf("nothing to check: %d audit entries, %d spans", len(stored), len(spans))
	}
	for _, span := range spans {
		assertSafe("span", span.Name+string(mustJSON(t, span.Attributes))+string(mustJSON(t, span.Events)))
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
