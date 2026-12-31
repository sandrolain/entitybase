package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/store"
	_ "modernc.org/sqlite"
)

func TestBatchRollsBackEveryTable(t *testing.T) {
	f := setup(t, false)
	t.Setenv("ENTITYBASE_WEBHOOK_BATCH_TEST", "test-secret")
	def := `{"name":"items","trash":{},"files":{"attachment":{"types":["text/plain"]}},"secrets":{"token":{}},"indexes":["when"],"webhooks":[{"name":"updates","events":["update"],"url":"https://example.test/hook","secretEnv":"ENTITYBASE_WEBHOOK_BATCH_TEST"},{"name":"remind","schedule":{"field":"when"},"url":"https://example.test/hook","secretEnv":"ENTITYBASE_WEBHOOK_BATCH_TEST"}],"schema":{"type":"object","required":["state","when"],"properties":{"state":{"type":"string"},"when":{"type":"string","format":"date-time"}}},"rules":{"read":"public","create":"public","update":"public","delete":"public"}}`
	f.publish(t, def, 201)
	id, _ := uuid.NewV7()
	other, _ := uuid.NewV7()
	date := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	f.req(t, f.data, "", http.MethodPost, "/api/v1/batch", `{"operations":[{"op":"create","entity":"items","id":"`+id.String()+`","data":{"state":"draft","when":"`+date+`"}},{"op":"create","entity":"items","id":"`+other.String()+`","data":{"state":"draft","when":"`+date+`"}}]}`, "", 200)
	ctx := context.Background()
	if err := f.db.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.AddFile(ctx, store.File{ID: uuid.NewString(), Entity: "items", RecordID: id.String(), Field: "attachment", Name: "a.txt", ContentType: "text/plain", Size: 1, SHA256: "x"}); err != nil {
			return err
		}
		return tx.SetSecret(ctx, store.Secret{Entity: "items", RecordID: id.String(), Field: "token", TenantID: "", Mode: "owner", Version: 1, Ciphertext: []byte("secret"), UpdatedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	before := sqliteDump(t, f.dbPath)
	body := `{"operations":[{"op":"create","entity":"items","data":{"state":"created","when":"` + date + `"}},{"op":"update","entity":"items","id":"` + id.String() + `","if_match":1,"merge":{"state":"changed","when":"` + date + `"}},{"op":"delete","entity":"items","id":"` + other.String() + `","if_match":99}]}`
	f.req(t, f.data, "", http.MethodPost, "/api/v1/batch", body, "", 412)
	after := sqliteDump(t, f.dbPath)
	if before != after {
		t.Fatal("failed batch changed SQLite tables")
	}
}

func sqliteDump(t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		// Audit rows are intentionally excluded from the rollback comparison.
		if name != "audit_logs" {
			tables = append(tables, name)
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, table := range tables {
		q := `SELECT * FROM "` + strings.ReplaceAll(table, `"`, `""`) + `"`
		rs, err := db.QueryContext(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rs.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var records []string
		for rs.Next() {
			vals := make([]any, len(cols))
			dest := make([]any, len(cols))
			for i := range vals {
				dest[i] = &vals[i]
			}
			if err := rs.Scan(dest...); err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(vals)
			if err != nil {
				t.Fatal(err)
			}
			records = append(records, string(b))
		}
		if err := rs.Close(); err != nil {
			t.Fatal(err)
		}
		sort.Strings(records)
		fmt.Fprintf(&out, "%s:%s\n", table, strings.Join(records, "\n"))
	}
	return out.String()
}

func TestBatchTenantIsolationAndOwnership(t *testing.T) {
	f := setup(t, true)
	f.publish(t, `{"name":"owned","schema":{"type":"object","required":["owner"],"properties":{"owner":{"type":"string"},"ref":{"type":"string"}}},"defaults":{"owner":"$auth.sub"},"relations":{"ref":{"entity":"owned","kind":"one"}},"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub","update":"owner = $auth.sub","delete":"owner = $auth.sub"}}`, 201)
	a, _ := uuid.NewV7()
	b, _ := uuid.NewV7()
	f.req(t, f.data, "owner", "POST", "/api/v1/batch", `{"operations":[{"op":"create","entity":"owned","id":"`+a.String()+`","data":{}}]}`, "", 200)
	f.req(t, f.data, "otherTenant", "POST", "/api/v1/batch", `{"operations":[{"op":"create","entity":"owned","id":"`+b.String()+`","data":{}}]}`, "", 200)
	f.req(t, f.data, "owner", "GET", "/api/v1/entities/owned/"+b.String(), "", "", 404)
	f.req(t, f.data, "otherTenant", "GET", "/api/v1/entities/owned/"+a.String(), "", "", 404)
	for _, op := range []string{`"op":"update","entity":"owned","id":"` + b.String() + `","merge":{"owner":"alice"}`, `"op":"delete","entity":"owned","id":"` + b.String() + `"`, `"op":"create","entity":"owned","data":{"ref":"` + b.String() + `"}`} {
		status := 404
		if strings.Contains(op, `"op":"create"`) {
			status = 422
		}
		f.req(t, f.data, "owner", "POST", "/api/v1/batch", `{"operations":[{`+op+`}]}`, "", status)
	}
}

func TestBatchAuditAndPublicCreate(t *testing.T) {
	sink := &auditCapture{}
	f := setup(t, true, sink)
	f.publish(t, definition, 201)
	own := f.create(t, "owner", "draft", 201).Header().Get("Location")
	hidden := f.create(t, "owner", "hidden", 201).Header().Get("Location")
	for _, body := range []string{`{"operations":[{"op":"create","entity":"orders","data":{"state":"blocked"}}]}`, `{"operations":[{"op":"update","entity":"orders","id":"` + strings.TrimPrefix(hidden, base+"/") + `","merge":{"state":"draft"}}]}`} {
		want := 403
		if strings.Contains(body, `"op":"update"`) {
			want = 404
		}
		f.req(t, f.data, "owner", "POST", "/api/v1/batch", body, "", want)
	}
	if len(sink.entries) != 2 {
		t.Fatalf("audit events: %#v", sink.entries)
	}
	for i, e := range sink.entries {
		wantOp := "create"
		if i == 1 {
			wantOp = "update"
		}
		if e.Action != "access_denied" || !strings.Contains(e.Details, wantOp+" orders") {
			t.Errorf("audit event: %#v", e)
		}
	}
	_ = own
	noAudit := &auditCapture{}
	f2 := setup(t, false, noAudit)
	f2.publish(t, `{"name":"open","schema":{"type":"object","properties":{"value":{"type":"string"}}},"rules":{"create":"public","read":"public"}}`, 201)
	f2.req(t, f2.data, "", "POST", "/api/v1/batch", `{"operations":[{"op":"create","entity":"open","data":{"value":"ok"}}]}`, "", 200)
	if cfg := config.DefaultAuthConfig(); cfg.Disabled {
		t.Fatal("default auth unexpectedly disabled")
	}
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	v, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	f2.data = api.Handler(1<<20, v, f2.catalog)
	f2.req(t, f2.data, "", "POST", "/api/v1/batch", `{"operations":[{"op":"create","entity":"open","data":{"value":"anonymous"}}]}`, "", 200)
	if len(noAudit.entries) != 0 {
		t.Fatalf("disabled authentication emitted audit entries: %#v", noAudit.entries)
	}
}

func TestBatchAggregateReferenceBudget(t *testing.T) {
	f, ids := relationFixture(t)
	item := fmt.Sprintf("%q", ids["owner"])
	body := `{"operations":[{"op":"create","entity":"orders","data":{"code":"aggregate","customers":[` + strings.TrimSuffix(strings.Repeat(item+",", 1001), ",") + `]}}]}`
	// Each item counts as a checked reference; a 1001-reference write has the same validation problem as a single write.
	single := f.req(t, f.data, "owner", "POST", base, `{"code":"over","customers":[`+strings.TrimSuffix(strings.Repeat(item+",", 1001), ",")+`]}`, "", 422)
	before := sqliteDump(t, f.dbPath)
	batch := f.req(t, f.data, "owner", "POST", "/api/v1/batch", body, "", 422)
	if !sameProblem(single, batch) {
		t.Fatalf("single=%s batch=%s", single.Body, batch.Body)
	}
	if after := sqliteDump(t, f.dbPath); after != before {
		t.Fatal("over-budget batch saved records")
	}
	f.req(t, f.data, "owner", "POST", "/api/v1/batch", `{"operations":[{"op":"create","entity":"orders","data":{"code":"limit","customers":[`+strings.TrimSuffix(strings.Repeat(item+",", 1000), ",")+`]}}]}`, "", 200)
}

func TestBatchConcurrentPublishAndUpdates(t *testing.T) {
	f := setup(t, true)
	def := `{"name":"racing","schema":{"type":"object","required":["owner","left","right"],"properties":{"owner":{"type":"string"},"left":{"type":"integer"},"right":{"type":"integer"}}},"defaults":{"owner":"$auth.sub"},"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub","update":"owner = $auth.sub"}}`
	f.publish(t, def, 201)
	var ids []string
	for i := 0; i < 4; i++ {
		id, _ := uuid.NewV7()
		ids = append(ids, id.String())
		f.req(t, f.data, "owner", "POST", "/api/v1/batch", `{"operations":[{"op":"create","entity":"racing","id":"`+id.String()+`","data":{"left":0,"right":0}}]}`, "", 200)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []string
	record := func(s string) { mu.Lock(); failures = append(failures, s); mu.Unlock() }
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for n := 0; n < 20; n++ {
				body := fmt.Sprintf(`{"operations":[{"op":"update","entity":"racing","id":%q,"merge":{"left":%d,"right":%d}}]}`, ids[i], n, n)
				r := httptest.NewRequest(http.MethodPost, "/api/v1/batch", strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				f.data.ServeHTTP(w, r)
				if w.Code != 200 && w.Code != 409 {
					record(fmt.Sprintf("update status %d: %s", w.Code, w.Body.String()))
				}
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPut, adminBase+"/racing", strings.NewReader(def))
			r.Header.Set("Authorization", "Bearer "+f.tokens["admin"])
			r.Header.Set("Content-Type", "application/json")
			f.admin.ServeHTTP(w, r)
			if w.Code != 200 {
				record(fmt.Sprintf("publish status %d: %s", w.Code, w.Body.String()))
			}
		}
	}()
	wg.Wait()
	if len(failures) > 0 {
		t.Fatal(strings.Join(failures, "; "))
	}
	for _, id := range ids {
		rec, err := f.db.GetRecord(context.Background(), "racing", id)
		if err != nil {
			t.Fatal(err)
		}
		var data map[string]any
		if err := json.Unmarshal(rec.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data["left"] != data["right"] {
			t.Fatalf("partial batch update for %s: %s", id, rec.Data)
		}
	}
}
