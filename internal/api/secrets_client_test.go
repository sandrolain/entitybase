package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestClientSecretRoundTripAndModeTransition(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	exporter := tracetest.NewInMemoryExporter()
	tracer := trace.NewTracerProvider(trace.WithSyncer(exporter))
	previousTracer := otel.GetTracerProvider()
	otel.SetTracerProvider(tracer)
	t.Cleanup(func() {
		otel.SetTracerProvider(previousTracer)
		if err := tracer.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})

	hpkeKey, err := secrets.GenerateClientHPKESecret()
	if err != nil {
		t.Fatal(err)
	}
	signKey, err := secrets.GenerateClientSigningSecret()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENTITYBASE_WEBHOOK_CLIENT_TEST", "test webhook secret")
	serverDefinition := strings.Replace(secretDefinition, `,"secrets":`, `,"trash":{},"webhooks":[{"name":"updates","events":["update"],"url":"https://example.test/hook","secretEnv":"ENTITYBASE_WEBHOOK_CLIENT_TEST"}],"secrets":`, 1)
	serverDefinition = strings.Replace(serverDefinition, `,"reveal":`, `,"delete":"owner = $auth.sub","reveal":`, 1)
	clientField := `"token":{"mode":"client","maxSize":"16B","recovery":"` + hpkeKey.Public().Fingerprint() + `"}`
	definition := strings.Replace(serverDefinition, `"token":{}`, clientField, 1)
	sink := &auditCapture{}
	f := setup(t, true, sink)
	f.publish(t, definition, 201)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	id := strings.TrimPrefix(path, base+"/")
	secretPath := path + "/secrets/token"
	revealPath := secretPath + "/reveal"
	noKeys := telemetry.Instrument(api.HandlerWithSecrets(1<<20, f.verifier, nil, sink, nil, 0, 0, nil, f.catalog), "data")
	withKeys := telemetry.Instrument(api.HandlerWithSecrets(1<<20, f.verifier, nil, sink, nil, 0, 0, mustKeyring(t), f.catalog), "data")
	binding := secrets.ClientBinding{Binding: secrets.Binding{Tenant: "a", Entity: "orders", Record: id, Field: "token"}, Label: "label"}
	seal := func(value, label string, recipient secrets.ClientHPKEPublic) secrets.ClientSealed {
		t.Helper()
		b := binding
		b.Label = label
		sealed, err := secrets.SealClient(b, []byte(value), []secrets.ClientHPKEPublic{recipient}, signKey)
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	sealed := seal("client secret", binding.Label, hpkeKey.Public())
	forbidden := []string{"client secret"}
	addBytes := func(raw []byte) {
		forbidden = append(forbidden, string(raw), hex.EncodeToString(raw), base64.StdEncoding.EncodeToString(raw), base64.RawStdEncoding.EncodeToString(raw), base64.RawURLEncoding.EncodeToString(raw), base64.URLEncoding.EncodeToString(raw))
	}
	addSeal := func(value secrets.ClientSealed) {
		addBytes(value.Ciphertext)
		for _, recipient := range value.Recipients {
			addBytes(recipient.Key)
		}
	}
	addSeal(sealed)
	marshal := func(value any) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	sealedBody := func(value secrets.ClientSealed) string {
		return string(marshal(map[string]any{"sealed": value}))
	}
	safe := func(surface string, raw []byte) {
		t.Helper()
		for _, marker := range forbidden {
			if bytes.Contains(raw, []byte(marker)) {
				t.Errorf("%s exposed client secret material", surface)
				return
			}
		}
	}
	req := func(h http.Handler, user, method, uri, body, match string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := f.req(t, h, user, method, uri, body, match, status)
		safe(method+" "+uri+" headers", marshal(w.Header()))
		if status != 200 || method != "POST" || !strings.HasSuffix(uri, "/secrets/token/reveal") {
			safe(method+" "+uri+" body", w.Body.Bytes())
		}
		return w
	}
	body := sealedBody(sealed)
	req(noKeys, "owner", "PUT", secretPath, body, `"1"`, 204)
	otherKey, err := secrets.GenerateClientHPKESecret()
	if err != nil {
		t.Fatal(err)
	}
	tooLarge := seal(strings.Repeat("v", 17), binding.Label, hpkeKey.Public())
	longLabel := seal("short value", strings.Repeat("é", 513), hpkeKey.Public())
	noRecovery := seal("short value", binding.Label, otherKey.Public())
	for _, value := range []secrets.ClientSealed{tooLarge, longLabel, noRecovery} {
		addSeal(value)
	}
	for _, tc := range []struct {
		name, body, match, violation string
		status                       int
	}{
		{"wrong member", `{"value":"x"}`, "", "/sealed", 422},
		{"both members", `{"sealed":{},"value":"x"}`, "", "/sealed", 422},
		{"missing recovery", sealedBody(noRecovery), "", "/sealed/recipients", 422},
		{"above value limit", sealedBody(tooLarge), "", "", 413},
		{"above label limit", sealedBody(longLabel), "", "/sealed/label", 422},
		{"stale revision", body, `"1"`, "", 412},
	} {
		w := req(noKeys, "owner", "PUT", secretPath, tc.body, tc.match, tc.status)
		if tc.violation != "" && !strings.Contains(w.Body.String(), `"path":"`+tc.violation+`"`) {
			t.Errorf("%s: expected validation at %s", tc.name, tc.violation)
		}
	}
	clientReveal := func() {
		t.Helper()
		w := req(noKeys, "owner", "POST", revealPath, "", "", 200)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("missing no-store")
		}
		var response struct {
			Sealed secrets.ClientSealed
			Tenant string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		b := binding
		b.Tenant = response.Tenant
		opened, err := secrets.OpenClient(b, response.Sealed, hpkeKey, []secrets.ClientSigningPublic{signKey.Public()})
		if err != nil || string(opened) != "client secret" {
			t.Fatalf("client reveal failed to open: %v", err)
		}
	}
	clientReveal()
	req(noKeys, "otherTenant", "POST", revealPath, "", "", 404)
	modes := func(configured, stored string) {
		t.Helper()
		w := req(noKeys, "owner", "GET", path+"/secrets", "", "", 200)
		var result struct {
			Items []struct {
				Field, Mode string
				StoredMode  string `json:"stored_mode"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		for _, item := range result.Items {
			if item.Field == "token" && item.Mode == configured && item.StoredMode == stored {
				return
			}
		}
		t.Fatalf("token modes should be %s/%s: %s", configured, stored, w.Body)
	}
	modes("client", "client")
	req(f.admin, "admin", "PUT", adminBase+"/orders", serverDefinition, "", 200)
	modes("server", "client")
	clientReveal()
	req(noKeys, "owner", "PUT", secretPath, body, "", 422)
	req(noKeys, "owner", "PUT", secretPath, `{"value":"server replacement"}`, "", 503)

	for _, uri := range []string{"/api/v1/entities", base, base + "/metadata", base + "/schema", path, path + "/permissions"} {
		req(noKeys, "owner", "GET", uri, "", "", 200)
	}
	req(noKeys, "owner", "POST", base+"/query", `{"count":true}`, "", 200)
	changes := req(noKeys, "owner", "GET", base+"/changes", "", "", 200)
	var page changePage
	if err := json.Unmarshal(changes.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	foundRevision := false
	for _, change := range page.Changes {
		var record struct {
			ID       string
			Revision int
		}
		if err := json.Unmarshal(change.Record, &record); err != nil {
			t.Fatal(err)
		}
		foundRevision = foundRevision || change.Op == "upsert" && record.ID == id && record.Revision == 2
	}
	if !foundRevision {
		t.Error("missing first client-secret revision in change feed")
	}
	req(noKeys, "owner", "DELETE", path, "", "", 204)
	trash := req(noKeys, "owner", "GET", trashPath, "", "", 200)
	group, _ := trashPage(t, f, "owner", "", path)
	if !bytes.Contains(trash.Body.Bytes(), []byte(group)) {
		t.Fatal("missing deleted record from trash")
	}
	req(noKeys, "owner", "POST", revealPath, "", "", 404)
	req(noKeys, "owner", "POST", trashPath+"/"+group+"/restore", "", "", 200)
	clientReveal()

	req(withKeys, "owner", "PUT", secretPath, `{"value":"server replacement"}`, "", 204)
	modes("server", "server")
	req(noKeys, "owner", "POST", revealPath, "", "", 503)
	req(f.admin, "admin", "PUT", adminBase+"/orders", definition, "", 200)
	modes("client", "server")
	w := req(withKeys, "owner", "POST", revealPath, "", "", 200)
	safe("server reveal", w.Body.Bytes())
	if !strings.Contains(w.Body.String(), `"value":"server replacement"`) {
		t.Fatal("stored server value did not survive definition change")
	}
	req(noKeys, "owner", "PUT", secretPath, body, "", 204)
	modes("client", "client")
	clientReveal()

	const corrupt = "corrupt-client-row-marker"
	forbidden = append(forbidden, corrupt)
	if err := f.db.WithTx(t.Context(), func(tx store.Tx) error {
		row, err := tx.GetSecret(t.Context(), "orders", id, "token")
		if err != nil {
			return err
		}
		row.Ciphertext = []byte(corrupt)
		return tx.SetSecret(t.Context(), row)
	}); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []struct{ path, body string }{
		{revealPath, ""},
		{base + "/secrets/reveal", `{"items":[{"id":"` + id + `","field":"token"}]}`},
	} {
		w := req(noKeys, "owner", "POST", endpoint.path, endpoint.body, "", 500)
		var problem map[string]any
		want := map[string]any{"type": "about:blank", "title": "Internal Server Error", "status": float64(500)}
		if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || !maps.Equal(problem, want) {
			t.Error("corrupt row response should contain only the generic problem")
		}
	}
	deliveries, err := f.db.ListDeliveries(t.Context(), "pending", 100)
	if err != nil || len(deliveries) == 0 {
		t.Fatalf("missing webhook deliveries: %v", err)
	}
	foundUpdate := false
	for _, delivery := range deliveries {
		foundUpdate = foundUpdate || delivery.RecordID == id && delivery.Event == "update" && delivery.Revision == 2
		safe("webhook payload", delivery.Data)
		safe("webhook delivery", marshal(delivery))
	}
	if !foundUpdate {
		t.Error("missing webhook for the first client secret write")
	}
	events, err := f.db.ListAudit(t.Context(), 100)
	if err != nil || len(events) == 0 {
		t.Fatalf("missing persisted audit events: %v", err)
	}
	secretActions := map[string]bool{}
	for _, event := range events {
		if event.EntityID == id {
			secretActions[event.Action] = true
		}
	}
	if !secretActions["set_secret"] || !secretActions["reveal_secret"] {
		t.Error("missing client secret audit events")
	}
	safe("persisted audit rows", marshal(events))
	safe("audit sink", marshal(sink.entries))
	if !strings.Contains(logs.String(), "secret cannot be read") {
		t.Error("missing corrupt-row log")
	}
	safe("logs", logs.Bytes())
	spans := exporter.GetSpans()
	if len(spans) == 0 {
		t.Fatal("missing exported traces")
	}
	for _, span := range spans {
		safe("trace export name", []byte(span.Name))
		safe("trace export attributes", marshal(span.Attributes))
		safe("trace export events", marshal(span.Events))
	}
}

func TestClientSecretDefaultBodyLimitAndBulkShape(t *testing.T) {
	hpkeKey, _ := secrets.GenerateClientHPKESecret()
	signKey, _ := secrets.GenerateClientSigningSecret()
	recovery := hpkeKey.Public().Fingerprint()
	definition := strings.Replace(secretDefinition, `"token":{}`, `"token":{"mode":"client","recovery":"`+recovery+`","maxSize":"64KB"}`, 1)
	f := setup(t, true)
	f.publish(t, definition, 201)
	path := f.create(t, "owner", "draft", 201).Header().Get("Location")
	id := strings.TrimPrefix(path, base+"/")
	h := api.HandlerWithSecrets(10<<20, f.verifier, nil, nil, nil, 0, 0, mustKeyring(t), f.catalog)
	binding := secrets.ClientBinding{Binding: secrets.Binding{Tenant: "a", Entity: "orders", Record: id}, Label: ""}
	sealed, err := secrets.SealClient(binding, []byte(strings.Repeat("v", 64<<10)), []secrets.ClientHPKEPublic{hpkeKey.Public()}, signKey)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"sealed": sealed})
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/token", string(body), "", 204)
	secretReq(t, f, h, "owner", "PUT", path+"/secrets/note", `{"value":"server"}`, "", 204)
	w := secretReq(t, f, h, "owner", "POST", base+"/secrets/reveal", `{"items":[{"id":"`+id+`","field":"token"},{"id":"`+id+`","field":"note"}]}`, "", 200)
	if !strings.Contains(w.Body.String(), `"sealed"`) || !strings.Contains(w.Body.String(), `"value":"server"`) {
		t.Fatalf("bulk shape: %s", w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing no-store")
	}
}
