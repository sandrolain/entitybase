package api_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

const base = "/api/v1/entities/orders"
const adminBase = "/_admin/v1/entities"
const definition = `{"name":"orders","schema":{"type":"object","required":["owner","state"],"properties":{"owner":{"type":"string"},"state":{"type":"string"},"org":{"type":"string"}}},"defaults":{"owner":"$auth.sub","org":"$auth.tenant"},"rules":{"read":"owner = $auth.sub && state != \"hidden\"","create":"owner = $auth.sub && state != \"blocked\" && $auth.roles contains \"writer\"","update":"owner = $auth.sub && $old.state = \"draft\" && state != \"blocked\"","delete":"owner = $auth.sub && state = \"draft\""}}`

type fixture struct {
	data, admin http.Handler
	tokens      map[string]string
	db          *sqlite.DB
	dbPath      string
	catalog     *catalog.Catalog
	verifier    *auth.Verifier
	authConfig  config.AuthConfig
}

func setup(t testing.TB, tenant bool, sinks ...audit.Sink) fixture {
	t.Helper()
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import(pub)
	if err != nil {
		t.Fatal(err)
	}
	if err = key.Set(jwk.KeyIDKey, "test"); err != nil {
		t.Fatal(err)
	}
	set := jwk.NewSet()
	if err = set.AddKey(key); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultAuthConfig()
	cfg.Issuer, cfg.Audience, cfg.AdminRole = "https://issuer.example", "entitybase", "admin"
	cfg.GlobalAdminRole = "global-admin"
	if tenant {
		cfg.Claims.Tenant = "tenant"
	}
	cfg.JWKSFile = filepath.Join(t.TempDir(), "jwks.json")
	if err = os.WriteFile(cfg.JWKSFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	v, err := auth.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{}
	for _, user := range []struct {
		name, sub, tenant string
		roles             []string
	}{
		{"owner", "alice", "a", []string{"writer"}},
		{"other", "bob", "a", []string{"writer"}},
		{"changedRole", "alice", "a", []string{"reader"}},
		{"twoRoles", "alice", "a", []string{"writer", "reader"}},
		{"reorderedRoles", "alice", "a", []string{"reader", "writer"}},
		{"otherTenant", "alice", "b", []string{"writer"}},
		{"admin", "administrator", "a", []string{"admin", "global-admin"}},
	} {
		claims, err := json.Marshal(map[string]any{"iss": cfg.Issuer, "aud": cfg.Audience, "exp": time.Now().Add(time.Hour).Unix(), "sub": user.sub, "tenant": user.tenant, "org": user.tenant, "roles": user.roles})
		if err != nil {
			t.Fatal(err)
		}
		headers := jws.NewHeaders()
		if err = headers.Set(jwk.KeyIDKey, "test"); err != nil {
			t.Fatal(err)
		}
		token, err := jws.Sign(claims, jws.WithKey(jwa.EdDSA(), priv, jws.WithProtectedHeaders(headers)))
		if err != nil {
			t.Fatal(err)
		}
		tokens[user.name] = string(token)
	}
	dbPath := filepath.Join(t.TempDir(), "db.sqlite")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{ReadPoolSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	c, err := catalog.New(ctx, db, tenant)
	if err != nil {
		t.Fatal(err)
	}
	var sink audit.Sink
	if len(sinks) > 0 {
		sink = sinks[0]
	}
	return fixture{api.HandlerWithOptions(1<<20, v, nil, sink, c), admin.HandlerWithSecrets(db, 1<<20, v, nil, sink, nil, true, c), tokens, db, dbPath, c, v, cfg}
}
func (f fixture) req(t *testing.T, h http.Handler, user, method, path, body, match string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	if token := f.tokens[user]; token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, user, w.Code, want, w.Body.String())
	}
	return w
}
func (f fixture) publish(t *testing.T, definition string, want int) {
	t.Helper()
	f.req(t, f.admin, "admin", "POST", adminBase, definition, "", want)
}
func (f fixture) create(t *testing.T, user, state string, want int) *httptest.ResponseRecorder {
	t.Helper()
	return f.req(t, f.data, user, "POST", base, `{"state":"`+state+`"}`, "", want)
}
func checkPage(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	var page struct {
		Items []json.RawMessage
		Total int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != want || page.Total != want {
		t.Fatalf("page: %s", w.Body.String())
	}
}
func checkMetadata(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "revision", "schema_version", "created_at", "updated_at"} {
		if _, ok := doc[key]; !ok {
			t.Fatalf("missing %s: %s", key, w.Body.String())
		}
	}
	if len(doc) != 5 {
		t.Fatalf("unexpected fields: %s", w.Body.String())
	}
}

func TestTenantAccessMatrix(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	public := `{"name":"public_orders","schema":{"type":"object","properties":{"state":{"type":"string"}}},"rules":{"read":"public"}}`
	f.publish(t, public, 422)
	f.req(t, f.admin, "admin", "POST", "/_admin/v1/apply", "["+public+"]", "", 422)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", strings.Replace(public, "public_orders", "orders", 1), "", 422)
	for _, tc := range []struct {
		user                                            string
		get, list, total, create, patch, delete, schema int
	}{
		{"anonymous", 401, 401, 0, 401, 401, 401, 401},
		{"owner", 200, 200, 1, 201, 200, 204, 200},
		{"other", 404, 200, 0, 201, 404, 404, 200},
		{"otherTenant", 404, 200, 0, 201, 404, 404, 200},
		{"admin", 404, 200, 0, 403, 404, 404, 200},
	} {
		t.Run(tc.user, func(t *testing.T) {
			target := f.create(t, "owner", "draft", 201).Header().Get("Location")
			f.req(t, f.data, tc.user, "GET", target, "", "", tc.get)
			total := f.req(t, f.data, tc.user, "GET", base+"?count=true", "", "", tc.list)
			if tc.list == 200 {
				checkPage(t, total, tc.total)
			}
			total = f.req(t, f.data, tc.user, "POST", base+"/query", `{"count":true}`, "", tc.list)
			if tc.list == 200 {
				checkPage(t, total, tc.total)
			}
			w := f.req(t, f.data, tc.user, "GET", base+"/schema", "", "", tc.schema)
			if tc.schema == 200 && strings.Contains(w.Body.String(), "rules") {
				t.Fatal(w.Body.String())
			}
			f.req(t, f.data, tc.user, "PATCH", target, `{"state":"draft"}`, "", tc.patch)
			if tc.patch == 404 {
				f.req(t, f.data, tc.user, "PATCH", target, `{"state":"draft"}`, `"99"`, 404)
				f.req(t, f.data, tc.user, "PATCH", target, `{"state":42}`, "", 404)
				f.req(t, f.data, tc.user, "PATCH", target, `[]`, "", 404)
				f.req(t, f.data, tc.user, "DELETE", target, "", `"99"`, 404)
			}
			f.req(t, f.data, tc.user, "DELETE", target, "", "", tc.delete)
			if tc.delete != 204 {
				f.req(t, f.data, "owner", "DELETE", target, "", "", 204)
			}
			created := f.create(t, tc.user, "draft", tc.create)
			if tc.create == 201 {
				if !strings.Contains(created.Body.String(), `"org":`) {
					t.Fatal(created.Body.String())
				}
				f.req(t, f.data, tc.user, "DELETE", created.Header().Get("Location"), "", "", 204)
			}
		})
	}
}

func TestMutationRules(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	f.create(t, "owner", "blocked", 403)
	checkPage(t, f.req(t, f.data, "owner", "GET", base+"?count=true", "", "", 200), 0)
	hidden := f.create(t, "owner", "hidden", 201)
	checkMetadata(t, hidden)
	f.req(t, f.data, "owner", "GET", hidden.Header().Get("Location"), "", "", 404)
	target := f.create(t, "owner", "draft", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "PATCH", target, `{"state":"draft"}`, `"99"`, 412)
	f.req(t, f.data, "owner", "PATCH", target, `{"state":42}`, `"1"`, 422)
	f.req(t, f.data, "owner", "PATCH", target, `{"state":"blocked"}`, `"1"`, 403)
	f.req(t, f.data, "owner", "PATCH", target, `{"owner":"bob"}`, `"1"`, 403)
	w := f.req(t, f.data, "owner", "PATCH", target, `{"state":"closed"}`, `"1"`, 200)
	if w.Header().Get("ETag") != `"2"` {
		t.Fatal(w.Header())
	}
	f.req(t, f.data, "owner", "PATCH", target, `{"state":"draft"}`, `"2"`, 403)
	f.req(t, f.data, "owner", "DELETE", target, "", `"99"`, 403)
	id := strings.TrimPrefix(target, base+"/")
	f.req(t, f.admin, "admin", "PATCH", adminBase+"/orders/records/"+id, `{"state":"draft"}`, `"2"`, 409)
	if err := f.db.WithTx(context.Background(), func(tx store.Tx) error {
		return tx.SetRecordInvalid(context.Background(), "orders", id, 1)
	}); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.admin, "admin", "PATCH", adminBase+"/orders/records/"+id, `{"state":"draft"}`, `"2"`, 200)
	record, err := f.db.GetRecord(context.Background(), "orders", id)
	if err != nil || record.TenantID != "a" {
		t.Fatalf("admin correction: %#v %v", record, err)
	}
	w = f.req(t, f.data, "owner", "PATCH", target, `{"state":"hidden"}`, `"3"`, 200)
	checkMetadata(t, w)
	f.req(t, f.data, "owner", "GET", target, "", "", 404)
}

func TestPublicAndMissingRules(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"orders","schema":{"type":"object","properties":{"state":{"type":"string"}}},"rules":{"create":"public","read":"public","update":"public","delete":"public"}}`, 201)
	path := f.create(t, "anonymous", "draft", 201).Header().Get("Location")
	f.req(t, f.data, "anonymous", "GET", path, "", "", 200)
	checkPage(t, f.req(t, f.data, "anonymous", "GET", base+"?count=true", "", "", 200), 1)
	f.req(t, f.data, "anonymous", "PATCH", path, `{"state":"closed"}`, "", 200)
	f.req(t, f.data, "anonymous", "GET", base+"/schema", "", "", 200)
	f.req(t, f.data, "anonymous", "DELETE", path, "", "", 204)
	f.publish(t, `{"name":"denied","schema":{"type":"object","properties":{"state":{"type":"string"}}}}`, 201)
	for _, tc := range []struct {
		user   string
		status int
	}{{"anonymous", 401}, {"owner", 403}, {"admin", 403}} {
		for _, route := range []struct{ method, path, body string }{{"GET", "/schema", ""}, {"GET", "", ""}, {"GET", "/x", ""}, {"POST", "", "{}"}, {"POST", "/query", "{}"}, {"PATCH", "/x", "{}"}, {"DELETE", "/x", ""}} {
			f.req(t, f.data, tc.user, route.method, "/api/v1/entities/denied"+route.path, route.body, "", tc.status)
		}
	}
}

func TestSchemaAndWriteOnly(t *testing.T) {
	f := setup(t, false)
	f.publish(t, definition, 201)
	for _, route := range []struct{ method, path, body string }{{"GET", "/schema", ""}, {"GET", "", ""}, {"GET", "/x", ""}, {"POST", "", "{}"}, {"POST", "/query", "{}"}, {"PATCH", "/x", "{}"}, {"DELETE", "/x", ""}} {
		f.req(t, f.data, "anonymous", route.method, base+route.path, route.body, "", 401)
	}
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", `{"name":"orders","schema":{"type":"object","properties":{"state":{"type":"string"}}},"rules":{"create":"public"}}`, "", 200)
	f.req(t, f.data, "anonymous", "GET", base+"/schema", "", "", 200)
	w := f.create(t, "anonymous", "draft", 201)
	checkMetadata(t, w)
	f.req(t, f.data, "anonymous", "GET", w.Header().Get("Location"), "", "", 401)
	f.req(t, f.data, "owner", "GET", w.Header().Get("Location"), "", "", 403)
}

// correctionStore simulates a record becoming valid after the initial read,
// before the correction transaction starts.
type correctionStore struct {
	store.Store
	beforeTx func(context.Context) error
}

func (s correctionStore) WithTx(ctx context.Context, fn func(store.Tx) error) error {
	if err := s.beforeTx(ctx); err != nil {
		return err
	}
	return s.Store.WithTx(ctx, fn)
}

func TestAdminCorrectionRequiresInvalidRecordInOwnTenant(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	own := strings.TrimPrefix(f.create(t, "owner", "draft", 201).Header().Get("Location"), base+"/")
	other := strings.TrimPrefix(f.create(t, "otherTenant", "draft", 201).Header().Get("Location"), base+"/")
	correction := adminBase + "/orders/records/"
	f.req(t, f.admin, "admin", "PATCH", correction+own, `{"state":"closed"}`, "", 409)
	f.req(t, f.admin, "admin", "PATCH", correction+other, `{"state":"closed"}`, "", 404)
	ctx := context.Background()
	if err := f.db.WithTx(ctx, func(tx store.Tx) error {
		for _, id := range []string{own, other} {
			if err := tx.SetRecordInvalid(ctx, "orders", id, 1); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.admin, "admin", "PATCH", correction+other, `{"state":"closed"}`, "", 404)
	f.catalog.Store = correctionStore{Store: f.db, beforeTx: func(ctx context.Context) error {
		return f.db.WithTx(ctx, func(tx store.Tx) error {
			return tx.SetRecordInvalid(ctx, "orders", own, 0)
		})
	}}
	f.req(t, f.admin, "admin", "PATCH", correction+own, `{"state":"closed"}`, "", 409)
	f.catalog.Store = f.db
	if err := f.db.WithTx(ctx, func(tx store.Tx) error {
		return tx.SetRecordInvalid(ctx, "orders", own, 1)
	}); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.admin, "admin", "PATCH", correction+own, `{"state":"closed"}`, "", 200)
	f.req(t, f.admin, "admin", "PATCH", correction+own, `{"state":"draft"}`, "", 409)
	entries, err := f.db.ListAudit(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[1].Action != "correct" || entries[1].EntityID != own || entries[1].Actor != "administrator" {
		t.Fatalf("correction audit: %#v", entries)
	}

	for _, tc := range []struct {
		id                string
		revision, invalid int
	}{{own, 2, 0}, {other, 1, 1}} {
		rec, err := f.db.GetRecord(ctx, "orders", tc.id)
		if err != nil || rec.Revision != tc.revision || rec.InvalidSince != tc.invalid {
			t.Fatalf("record: %+v, error: %v", rec, err)
		}
	}
}

type auditCapture struct{ entries []store.AuditEntry }

func (c *auditCapture) Record(e store.AuditEntry) { c.entries = append(c.entries, e) }

func TestRecordDenialsAudited(t *testing.T) {
	sink := &auditCapture{}
	f := setup(t, true, sink)
	f.publish(t, definition, 201)
	target := f.create(t, "owner", "draft", 201).Header().Get("Location")
	f.create(t, "owner", "blocked", 403)
	f.req(t, f.data, "owner", "PATCH", target, `{"state":"blocked"}`, "", 403)
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		f.req(t, f.data, "other", method, target, `{}`, "", 404)
	}
	f.req(t, f.admin, "admin", "PATCH", adminBase+"/orders/records/missing", `{}`, "", 404)
	if len(sink.entries) != 6 {
		t.Fatalf("events: %#v", sink.entries)
	}
	for i, e := range sink.entries {
		actor, status := "alice", "403"
		if i >= 2 {
			actor, status = "bob", "404"
		}
		if i == 5 {
			actor = "administrator"
		}
		if e.Action != "access_denied" || e.Actor != actor || !strings.HasSuffix(e.Details, "status="+status) {
			t.Errorf("event %d: %#v", i, e)
		}
	}
}

func TestDefinitionAndLifecycleAuditPersistWithoutSink(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	f.req(t, f.admin, "admin", "DELETE", adminBase+"/orders", "", "", 204)
	f.req(t, f.admin, "admin", "POST", adminBase+"/orders/enable", "", "", 204)
	entries, err := f.db.ListAudit(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("events: %#v", entries)
	}
	for i, action := range []string{"create", "disable", "enable"} {
		if entries[i].Action != action || entries[i].Actor != "administrator" {
			t.Errorf("event: %#v", entries[i])
		}
	}
}

type auditFailStore struct{ store.Store }
type auditFailTx struct{ store.Tx }

func (s auditFailStore) WithTx(ctx context.Context, fn func(store.Tx) error) error {
	return s.Store.WithTx(ctx, func(tx store.Tx) error { return fn(auditFailTx{tx}) })
}
func (auditFailTx) AppendAudit(context.Context, store.AuditEntry) error {
	return errors.New("audit unavailable")
}

func TestDefinitionAuditFailureRollsBackPublication(t *testing.T) {
	f := setup(t, true)
	f.catalog.Store = auditFailStore{f.db}
	f.publish(t, definition, 500)
	if _, ok := f.catalog.Get("orders"); ok {
		t.Fatal("definition published despite audit failure")
	}
	if _, err := f.db.GetEntity(context.Background(), "orders"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("definition persisted: %v", err)
	}
}

func TestMutationRulesPrecedeUniqueConflicts(t *testing.T) {
	f := setup(t, true)
	def := strings.Replace(definition, `"defaults":`, `"unique":[["state"]],"defaults":`, 1)
	def = strings.Replace(def, `state != \"blocked\" && $auth.roles`, `(state != \"blocked\" || $auth.sub = \"bob\") && $auth.roles`, 1)
	f.publish(t, def, 201)
	f.create(t, "other", "blocked", 201)
	draft := f.create(t, "owner", "draft", 201).Header().Get("Location")

	const blocked = `{"state":"blocked"}`
	for _, tc := range []struct{ method, path string }{
		{"POST", base},
		{"PUT", putPath(t)},
		{"PATCH", draft},
	} {
		t.Run(tc.method, func(t *testing.T) {
			f.req(t, f.data, "owner", tc.method, tc.path, blocked, "", 403)
		})
	}
	f.req(t, f.data, "other", "POST", base, blocked, "", 409)
	if got := f.req(t, f.data, "owner", "GET", draft, "", "", 200).Header().Get("ETag"); got != `"1"` {
		t.Fatalf("denied patch changed revision: %s", got)
	}
}

func TestIndexedContainsAfterPatch(t *testing.T) {
	f := setup(t, true)
	f.publish(t, `{"name":"orders","schema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string"}}}},"indexes":["tags"],"rules":{"read":"tags contains $auth.sub","create":"tags contains $auth.sub","update":"tags contains $auth.sub"}}`, 201)
	created := f.req(t, f.data, "owner", "POST", base, `{"tags":["alice","before"]}`, "", 201)
	path := created.Header().Get("Location")
	check := func(user, value string, want int) {
		t.Helper()
		body := `{"filter":{"field":"tags","op":"contains","value":"` + value + `"},"count":true}`
		checkPage(t, f.req(t, f.data, user, "POST", base+"/query", body, "", 200), want)
	}
	check("owner", "before", 1)
	f.req(t, f.data, "owner", "PATCH", path, `{"tags":["alice","after"]}`, created.Header().Get("ETag"), 200)
	check("owner", "before", 0)
	check("owner", "after", 1)
	check("other", "after", 0)
	check("otherTenant", "after", 0)
}
