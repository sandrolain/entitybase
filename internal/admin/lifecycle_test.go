package admin_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/api"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

type auditSpy struct{ entries []store.AuditEntry }

func (s *auditSpy) Record(e store.AuditEntry) { s.entries = append(s.entries, e) }

func TestPublishRejectsMissingWebhookSecret(t *testing.T) {
	const secretName = "ENTITYBASE_WEBHOOK_TEST_MISSING_SECRET"
	_ = os.Unsetenv(secretName)
	h, _ := handlers(t)
	body := `{"name":"hooked","schema":{"type":"object","properties":{}},"webhooks":[{"name":"push","events":["create"],"url":"https://example.test/hook","secretEnv":"` + secretName + `"}]}`
	w := request(h, "POST", "/_admin/v1/entities", body, "application/json", "")
	expect(t, w, 422)
	if !strings.Contains(w.Body.String(), secretName) || !strings.Contains(w.Body.String(), "missing or empty") {
		t.Fatalf("unclear webhook secret error: %s", w.Body.String())
	}
}

func TestTenantWebhookAdminBoundary(t *testing.T) {
	const secretName = "ENTITYBASE_WEBHOOK_ADMIN_TEST_SECRET"
	if err := os.Setenv(secretName, "test-secret"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Unsetenv(secretName) }()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import(public)
	if err != nil {
		t.Fatal(err)
	}
	if err := key.Set(jwk.KeyIDKey, "admin-test"); err != nil {
		t.Fatal(err)
	}
	set := jwk.NewSet()
	if err := set.AddKey(key); err != nil {
		t.Fatal(err)
	}
	keyBytes, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	keysPath := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(keysPath, keyBytes, 0600); err != nil {
		t.Fatal(err)
	}

	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	c, err := catalog.New(context.Background(), db, true)
	if err != nil {
		t.Fatal(err)
	}

	spy := &auditSpy{}
	makeHandler := func(globalRole string, tenant bool) (http.Handler, string, string) {
		cfg := config.DefaultAuthConfig()
		cfg.Issuer, cfg.Audience, cfg.AdminRole = "https://issuer.example", "entitybase", "admin"
		cfg.JWKSFile = keysPath
		if tenant {
			cfg.Claims.Tenant = "tenant"
		}
		cfg.GlobalAdminRole = globalRole
		v, e := auth.New(context.Background(), cfg)
		if e != nil {
			t.Fatal(e)
		}
		mint := func(roles []string) string {
			claims := map[string]any{"iss": "https://issuer.example", "aud": "entitybase", "exp": time.Now().Add(time.Hour).Unix(), "sub": "alice", "tenant": "tenant-a", "roles": roles}
			payload, e := json.Marshal(claims)
			if e != nil {
				t.Fatal(e)
			}
			headers := jws.NewHeaders()
			if e = headers.Set(jws.KeyIDKey, "admin-test"); e != nil {
				t.Fatal(e)
			}
			token, e := jws.Sign(payload, jws.WithKey(jwa.EdDSA(), private, jws.WithProtectedHeaders(headers)))
			if e != nil {
				t.Fatal(e)
			}
			return string(token)
		}
		return admin.HandlerWithOptions(db, 1<<20, v, nil, spy, c), mint([]string{"admin"}), mint([]string{"admin", "global-admin"})
	}
	adminHandler, tenantAdmin, globalAdmin := makeHandler("global-admin", true)
	const js = "application/json"
	base := "/_admin/v1/entities"
	withAuth := func(token, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", js)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		adminHandler.ServeHTTP(w, r)
		return w
	}
	webhook := `"webhooks":[{"name":"push","events":["create","update"],"url":"https://example.test/one","secretEnv":"` + secretName + `"}]`
	definition := func(name, hooks string) string {
		return `{"name":"` + name + `","schema":{"type":"object","properties":{}}` + hooks + `}`
	}
	plain := definition("plain_entity", "")
	hooked := definition("secured_hooks", ","+webhook)
	denials := []struct{ method, path, body string }{
		{"POST", base, plain},
		{"POST", base, hooked},
		{"POST", base, `{"bad":`},
		{"PUT", base + "/plain_entity", plain},
		{"PUT", base + "/secured_hooks", hooked},
		{"PUT", base + "/missing?force=true", `{"bad":`},
		{"POST", base + "/plain_entity/validate", plain},
		{"POST", base + "/secured_hooks/validate", hooked},
		{"POST", base + "/missing/validate", `{"bad":`},
		{"POST", "/_admin/v1/apply", "[" + plain + "]"},
		{"POST", "/_admin/v1/apply", `not json`},
		{"DELETE", base + "/missing", ""},
		{"POST", base + "/missing/enable", ""},
	}
	for _, tc := range denials {
		if w := withAuth(tenantAdmin, tc.method, tc.path, tc.body); w.Code != 403 {
			t.Fatalf("tenant admin %s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	if len(spy.entries) != len(denials) {
		t.Fatalf("expected one denial audit per request: %#v", spy.entries)
	}
	for _, entry := range spy.entries {
		if entry.Action != "access_denied" || !strings.Contains(entry.Details, "403") {
			t.Fatalf("unexpected denial audit: %#v", entry)
		}
	}
	if w := withAuth(globalAdmin, "POST", base, plain); w.Code != 201 {
		t.Fatalf("global create without webhook: %d %s", w.Code, w.Body)
	}
	if w := withAuth(globalAdmin, "POST", base, hooked); w.Code != 201 {
		t.Fatalf("global create with webhook: %d %s", w.Code, w.Body)
	}
	for _, name := range []string{"plain_entity", "secured_hooks"} {
		for _, tc := range []struct {
			role, token string
			wantStatus  int
		}{{"tenant", tenantAdmin, 403}, {"global", globalAdmin, 204}} {
			if w := withAuth(tc.token, "DELETE", base+"/"+name, ""); w.Code != tc.wantStatus {
				t.Fatalf("%s disable %s: %d %s", tc.role, name, w.Code, w.Body)
			}
			if w := withAuth(tc.token, "POST", base+"/"+name+"/enable", ""); w.Code != tc.wantStatus {
				t.Fatalf("%s enable %s: %d %s", tc.role, name, w.Code, w.Body)
			}
		}
	}
	without := definition("secured_hooks", "")
	noGlobalHandler, noGlobalTenant, _ := makeHandler("", true)
	r := httptest.NewRequest("PUT", base+"/secured_hooks", strings.NewReader(without))
	r.Header.Set("Content-Type", js)
	r.Header.Set("Authorization", "Bearer "+noGlobalTenant)
	w := httptest.NewRecorder()
	noGlobalHandler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("unconfigured global role: %d %s", w.Code, w.Body)
	}
	noTenantHandler, noTenantAdmin, _ := makeHandler("global-admin", false)
	r = httptest.NewRequest("PUT", base+"/secured_hooks", strings.NewReader(without))
	r.Header.Set("Content-Type", js)
	r.Header.Set("Authorization", "Bearer "+noTenantAdmin)
	w = httptest.NewRecorder()
	noTenantHandler.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("without tenant: %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct{ method, path string }{{"DELETE", base + "/secured_hooks"}, {"POST", base + "/secured_hooks/enable"}} {
		r = httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set("Authorization", "Bearer "+noTenantAdmin)
		w = httptest.NewRecorder()
		noTenantHandler.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatalf("without tenant %s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	if w := withAuth(globalAdmin, "PUT", base+"/secured_hooks", without); w.Code != 200 {
		t.Fatalf("global remove: %d %s", w.Code, w.Body)
	}
}

const initial = `{"name":"orders","schema":{"type":"object","required":["status"],"properties":{"status":{"type":"string"},"number":{"type":"integer"},"owner":{"type":"string","readOnly":true}}},"defaults":{"owner":"server"},"indexes":["status","number"]}`
const changed = `{"name":"orders","schema":{"type":"object","required":["status"],"properties":{"status":{"enum":["paid"]},"number":{"type":"integer"},"owner":{"type":"string","readOnly":true}}},"defaults":{"owner":"server"},"indexes":["status","number"]}`

func handlers(t *testing.T, wrappers ...func(store.Store) store.Store) (http.Handler, http.Handler) {
	t.Helper()
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	var st store.Store = db
	for _, wrap := range wrappers {
		st = wrap(st)
	}
	c, err := catalog.New(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	v, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return admin.Handler(st, 1<<20, v, c), api.Handler(1<<20, v, c)
}
func request(h http.Handler, method, path, body, typ, match string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", typ)
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func expect(t *testing.T, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("expected %d, got %d: %s", code, w.Code, w.Body.String())
	}
}
func TestLifecycle(t *testing.T) {
	a, d := handlers(t)
	const ab = "/_admin/v1/entities"
	const b = "/api/v1/entities/orders"
	const js = "application/json"
	expect(t, request(a, "POST", ab, initial, js, ""), 201)
	expect(t, request(a, "POST", ab, initial, js, ""), 409)
	rec := request(d, "POST", b, `{"status":"draft","number":9007199254740993}`, js, "")
	expect(t, rec, 201)
	path := rec.Header().Get("Location")
	if rec.Header().Get("ETag") != `"1"` || path == "" {
		t.Fatal(rec.Header())
	}
	expect(t, request(d, "PATCH", path, `{"status":"draft"}`, "text/plain", ""), 415)
	expect(t, request(d, "PATCH", path, `{"owner":"x"}`, js, ""), 422)
	expect(t, request(d, "PATCH", path, `{"status":"draft"}`, js, `"9"`), 412)
	updated := request(d, "PATCH", path, `{"status":"draft"}`, "application/merge-patch+json", `"1"`)
	expect(t, updated, 200)
	if !strings.Contains(updated.Body.String(), "9007199254740993") {
		t.Fatal(updated.Body.String())
	}
	second := request(d, "POST", b, `{"status":"draft","number":2}`, js, "")
	expect(t, second, 201)
	page := request(d, "GET", b+"?sort=number&limit=1&count=true", "", js, "")
	expect(t, page, 200)
	var result struct {
		Next  string `json:"next_cursor"`
		Total int    `json:"total"`
	}
	if err := json.Unmarshal(page.Body.Bytes(), &result); err != nil || result.Next == "" || result.Total != 2 {
		t.Fatal(page.Body.String())
	}
	expect(t, request(d, "GET", b+"?sort=number&limit=1&cursor="+result.Next, "", js, ""), 200)
	expect(t, request(a, "PUT", ab+"/orders", changed, js, ""), 409)
	expect(t, request(a, "PUT", ab+"/orders?force=true", changed, js, ""), 200)
	got := request(d, "GET", path, "", js, "")
	expect(t, got, 200)
	if !strings.Contains(got.Body.String(), "warnings") {
		t.Fatal(got.Body.String())
	}
	expect(t, request(d, "PATCH", path, `{"number":1}`, js, ""), 422)
	records := ab + "/orders/records/"
	patched := request(a, "PATCH", records+strings.TrimPrefix(second.Header().Get("Location"), b+"/"), `[{"op":"replace","path":"/status","value":"paid"},{"op":"replace","path":"/owner","value":"patched"}]`, "application/json-patch+json", "")
	expect(t, patched, 200)
	if strings.Contains(patched.Body.String(), "warnings") || !strings.Contains(patched.Body.String(), `"owner":"patched"`) {
		t.Fatal(patched.Body.String())
	}
	fixed := request(a, "PATCH", records+strings.TrimPrefix(path, b+"/"), `{"status":"paid","owner":"fixed"}`, js, "")
	expect(t, fixed, 200)
	if strings.Contains(fixed.Body.String(), "warnings") {
		t.Fatal(fixed.Body.String())
	}
	expect(t, request(a, "POST", "/_admin/v1/apply", "["+changed+"]", js, ""), 200)
	spec := request(a, "GET", "/openapi.json", "", js, "")
	expect(t, spec, 200)
	if !strings.Contains(spec.Body.String(), b) || !strings.Contains(spec.Body.String(), "Entity_orders") || !strings.Contains(spec.Body.String(), `"application/json-patch+json"`) || !strings.Contains(spec.Body.String(), `"maxItems":100`) {
		t.Fatal(spec.Body.String())
	}
	expect(t, request(d, "GET", "/openapi.json", "", js, ""), 404)
	expect(t, request(d, "DELETE", path, "", js, `"3"`), 204)
	expect(t, request(a, "DELETE", ab+"/orders", "", js, ""), 204)
	expect(t, request(d, "GET", b, "", js, ""), 409)
	req := httptest.NewRequest("POST", ab+"/orders/enable", nil)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	expect(t, w, 204)
	expect(t, request(d, "GET", b, "", js, ""), 200)
	req = httptest.NewRequest("POST", "/_admin/v1/jwks/reload", nil)
	w = httptest.NewRecorder()
	a.ServeHTTP(w, req)
	expect(t, w, 503)
}

func TestOpenAPISecurity(t *testing.T) {
	a, _ := handlers(t)
	public := `{"name":"public_orders","schema":{"type":"object","properties":{"state":{"type":"string"}}},"rules":{"read":"public"}}`
	expect(t, request(a, "POST", "/_admin/v1/entities", public, "application/json", ""), 201)
	spec := request(a, "GET", "/openapi.json", "", "application/json", "")
	expect(t, spec, 200)
	var doc map[string]any
	if err := json.Unmarshal(spec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	components := doc["components"].(map[string]any)
	scheme := components["securitySchemes"].(map[string]any)["BearerAuth"].(map[string]any)
	if scheme["type"] != "http" || scheme["scheme"] != "bearer" || scheme["bearerFormat"] != "JWT" {
		t.Fatalf("bad bearer scheme: %#v", scheme)
	}
	paths := doc["paths"].(map[string]any)
	publicOp := paths["/api/v1/entities/public_orders"].(map[string]any)["get"].(map[string]any)
	if len(publicOp["security"].([]any)) != 2 {
		t.Fatalf("public operation should allow anonymous access: %#v", publicOp["security"])
	}
	privateOp := paths["/api/v1/entities/public_orders"].(map[string]any)["post"].(map[string]any)
	if len(privateOp["security"].([]any)) != 1 {
		t.Fatalf("create operation should require bearer: %#v", privateOp["security"])
	}
	for _, key := range []string{"/_admin/v1/entities/{name}/enable", "/_admin/v1/jwks/reload"} {
		var op map[string]any
		if key == "/_admin/v1/jwks/reload" {
			op = paths[key].(map[string]any)["post"].(map[string]any)
		} else {
			op = paths[key].(map[string]any)["post"].(map[string]any)
		}
		if len(op["security"].([]any)) == 0 {
			t.Errorf("missing security for %s", key)
		}
		responses := op["responses"].(map[string]any)
		for _, code := range []string{"401", "403", "429"} {
			if responses[code] == nil {
				t.Errorf("missing %s response for %s", code, key)
			}
		}
	}
}

func TestOpenAPIFileRoutes(t *testing.T) {
	a, _ := handlers(t)
	definition := `{"name":"with_files","schema":{"type":"object","properties":{"title":{"type":"string"}}},"files":{"attachments":{"multiple":true,"maxSize":"1MB","types":["application/pdf"]}}}`
	expect(t, request(a, "POST", "/_admin/v1/entities", definition, "application/json", ""), 201)
	expect(t, request(a, "POST", "/_admin/v1/entities", initial, "application/json", ""), 201)
	spec := request(a, "GET", "/openapi.json", "", "application/json", "")
	expect(t, spec, 200)
	var doc map[string]any
	if err := json.Unmarshal(spec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	paths := doc["paths"].(map[string]any)
	base := "/api/v1/entities/with_files"
	list := paths[base+"/{id}/files"].(map[string]any)["get"].(map[string]any)
	if list["security"] == nil || list["responses"].(map[string]any)["200"] == nil {
		t.Fatalf("bad list operation: %#v", list)
	}
	upload := paths[base+"/{id}/files/{field}"].(map[string]any)["post"].(map[string]any)
	uploadBody := upload["requestBody"].(map[string]any)["content"].(map[string]any)["multipart/form-data"].(map[string]any)["schema"].(map[string]any)
	if upload["responses"].(map[string]any)["201"] == nil || uploadBody["properties"].(map[string]any)["file"].(map[string]any)["format"] != "binary" {
		t.Fatalf("bad upload operation: %#v", upload)
	}
	for _, code := range []string{"404", "409", "412", "413", "415", "422"} {
		if upload["responses"].(map[string]any)[code] == nil {
			t.Errorf("missing upload response %s", code)
		}
	}
	filePath := paths[base+"/{id}/files/{field}/{fileId}"].(map[string]any)
	if filePath["get"].(map[string]any)["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)["application/octet-stream"] == nil || filePath["delete"].(map[string]any)["responses"].(map[string]any)["204"] == nil {
		t.Fatalf("bad file operations: %#v", filePath)
	}
	if _, exists := paths["/api/v1/entities/orders/{id}/files"]; exists {
		t.Fatal("file routes documented for entity without files")
	}
}

func TestOpenAPIDataQueryParameters(t *testing.T) {
	a, _ := handlers(t)
	definition := `{"name":"trashed","trash":{"retention":"1h"},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`
	expect(t, request(a, "POST", "/_admin/v1/entities", definition, "application/json", ""), 201)
	spec := request(a, "GET", "/openapi.json", "", "application/json", "")
	expect(t, spec, 200)
	var doc map[string]any
	if err := json.Unmarshal(spec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	paths := doc["paths"].(map[string]any)
	base := "/api/v1/entities/trashed"
	names := func(op map[string]any) map[string]bool {
		found := map[string]bool{}
		for _, p := range op["parameters"].([]any) {
			param := p.(map[string]any)
			found[param["name"].(string)] = true
		}
		return found
	}
	get := names(paths[base+"/{id}"].(map[string]any)["get"].(map[string]any))
	if !get["id"] || !get["fields"] || !get["expand"] {
		t.Fatalf("GET /{id} should document id, fields and expand: %#v", get)
	}
	for _, method := range []string{"put", "patch", "delete"} {
		params := names(paths[base+"/{id}"].(map[string]any)[method].(map[string]any))
		if len(params) != 1 || !params["id"] {
			t.Errorf("%s /{id} should only have id: %#v", method, params)
		}
	}
	for _, path := range []string{base + "/trash/{id}/restore", base + "/trash/{id}"} {
		for method, raw := range paths[path].(map[string]any) {
			params := names(raw.(map[string]any))
			if params["fields"] || params["expand"] {
				t.Errorf("%s %s should not document fields or expand: %#v", method, path, params)
			}
		}
	}
}

type blockedStore struct {
	store.Store
	inserted, release chan struct{}
	once              sync.Once
}
type blockedTx struct {
	store.Tx
	parent *blockedStore
}

func (s *blockedStore) WithTx(ctx context.Context, fn func(store.Tx) error) error {
	return s.Store.WithTx(ctx, func(tx store.Tx) error { return fn(blockedTx{tx, s}) })
}
func (tx blockedTx) InsertRecord(ctx context.Context, name string, r store.Record) error {
	if err := tx.Tx.InsertRecord(ctx, name, r); err != nil {
		return err
	}
	tx.parent.once.Do(func() { close(tx.parent.inserted); <-tx.parent.release })
	return nil
}
func TestConcurrentPublication(t *testing.T) {
	gate := &blockedStore{inserted: make(chan struct{}), release: make(chan struct{})}
	a, d := handlers(t, func(s store.Store) store.Store { gate.Store = s; return gate })
	const ab = "/_admin/v1/entities"
	const b = "/api/v1/entities/orders"
	const js = "application/json"
	expect(t, request(a, "POST", ab, initial, js, ""), 201)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			w := request(d, "POST", b, `{"status":"draft"}`, js, "")
			if w.Code != 201 && w.Code != 422 {
				t.Errorf("unexpected response %d: %s", w.Code, w.Body.String())
			}
		}()
	}
	close(start)
	<-gate.inserted
	published := make(chan *httptest.ResponseRecorder, 1)
	go func() { published <- request(a, "PUT", ab+"/orders?force=true", changed, js, "") }()
	close(gate.release)
	expect(t, <-published, 200)
	wg.Wait()
	w := request(d, "GET", b+"?limit=200", "", js, "")
	expect(t, w, 200)
	var page struct {
		Items []api.Record `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) == 0 {
		t.Fatal("expected at least one concurrent record")
	}
	for _, item := range page.Items {
		if len(item.Warnings) == 0 {
			t.Errorf("unmarked record %s", item.ID)
		}
	}
}

func TestApplyAtomicAndReferences(t *testing.T) {
	a, d := handlers(t)
	const js = "application/json"
	const b = "/_admin/v1/apply"
	const referenced = `{"name":"products","schema":{"type":"object","$defs":{"label":{"type":"string"}},"properties":{"name":{"$ref":"#/$defs/label"}}}}`
	expect(t, request(a, "POST", b, "["+initial+"]", js, ""), 200)
	expect(t, request(d, "POST", "/api/v1/entities/orders", `{"status":"draft"}`, js, ""), 201)
	expect(t, request(a, "POST", b, "["+referenced+","+changed+"]", js, ""), 409)
	expect(t, request(d, "GET", "/api/v1/entities/products", "", js, ""), 404)
	expect(t, request(a, "POST", b+"?force=true", "["+referenced+","+changed+"]", js, ""), 200)
	expect(t, request(a, "POST", b, "["+referenced+","+changed+"]", js, ""), 200)
	expect(t, request(d, "GET", "/api/v1/entities/orders/schema?version=3", "", js, ""), 404)
	expect(t, request(d, "POST", "/api/v1/entities/products", `{"name":"ok"}`, js, ""), 201)
	spec := request(a, "GET", "/openapi.json", "", js, "")
	expect(t, spec, 200)
	if !strings.Contains(spec.Body.String(), "#/components/schemas/Entity_products/$defs/label") {
		t.Fatal(spec.Body.String())
	}
	expect(t, request(a, "POST", "/_admin/v1/entities/orders/validate", changed, js, ""), 200)
	invalid := request(a, "GET", "/_admin/v1/entities/orders/invalid?limit=1", "", js, "")
	expect(t, invalid, 200)
	if !strings.Contains(invalid.Body.String(), "warnings") {
		t.Fatal(invalid.Body.String())
	}
	expect(t, request(d, "POST", "/api/v1/entities/orders/query", `{"filter":{"field":"status","op":"eq","value":"draft"},"count":true}`, js, ""), 200)
	expect(t, request(d, "POST", "/api/v1/entities/orders/query", `{"filter":{"field":"owner","op":"eq","value":"server"}}`, js, ""), 400)
	expect(t, request(d, "GET", "/api/v1/entities/orders?sort=owner", "", js, ""), 400)
	expect(t, request(d, "GET", "/api/v1/entities/orders?cursor=invalid", "", js, ""), 400)
	expect(t, request(d, "GET", "/api/v1/entities/orders?limit=0", "", js, ""), 400)
}

func TestRuleTestsRejectPublishApplyAndValidate(t *testing.T) {
	a, d := handlers(t)
	const js = "application/json"
	bad := `{"name":"guarded","schema":{"type":"object","required":["owner"],"properties":{"owner":{"type":"string"}}},"rules":{"read":"owner = $auth.sub"},"tests":[{"name":"wrong-owner","as":{"sub":"alice"},"record":{"owner":"bob"},"expect":{"read":true}}]}`
	w := request(a, "POST", "/_admin/v1/entities", bad, js, "")
	expect(t, w, 422)
	if !strings.Contains(w.Body.String(), `"entity":"guarded"`) || !strings.Contains(w.Body.String(), `"operation":"read"`) || !strings.Contains(w.Body.String(), `"got":false`) {
		t.Fatalf("missing rule failure details: %s", w.Body.String())
	}
	expect(t, request(d, "GET", "/api/v1/entities/guarded", "", js, ""), 404)
	expect(t, request(a, "POST", "/_admin/v1/entities/guarded/validate", bad, js, ""), 422)

	valid := `{"name":"other","schema":{"type":"object","properties":{"title":{"type":"string"}}}}`
	w = request(a, "POST", "/_admin/v1/apply?force=true", "["+valid+","+bad+"]", js, "")
	expect(t, w, 422)
	expect(t, request(d, "GET", "/api/v1/entities/other", "", js, ""), 404)
	expect(t, request(d, "GET", "/api/v1/entities/guarded", "", js, ""), 404)
}

func TestApplyRuleTestsCanUseRelatedRecords(t *testing.T) {
	a, _ := handlers(t)
	const js = "application/json"
	projects := `{"name":"projects","schema":{"type":"object","properties":{"members":{"type":"array","items":{"type":"string"}}}}}`
	orders := `{"name":"orders","schema":{"type":"object","properties":{"project_id":{"type":"string"}}},"relations":{"project_id":{"entity":"projects","kind":"one"}},"rules":{"read":"project_id.members contains $auth.sub"},"tests":[{"as":{"sub":"anna","tenant":"one"},"record":{"project_id":"p1"},"related":{"project_id":{"members":["anna"]}},"expect":{"read":true}},{"as":{"sub":"bob","tenant":"two"},"record":{"project_id":"p1"},"related":{"project_id":{"members":["anna"]}},"expect":{"read":false}}]}`
	expect(t, request(a, "POST", "/_admin/v1/apply", "["+projects+","+orders+"]", js, ""), 200)
}

func TestValidateUsesPublishedRelatedDefinitionsAndFindsMissingReferences(t *testing.T) {
	a, d := handlers(t)
	const js = "application/json"
	projects := `{"name":"projects","schema":{"type":"object","properties":{"members":{"type":"array","items":{"type":"string"}}}}}`
	expect(t, request(a, "POST", "/_admin/v1/entities", projects, js, ""), 201)
	base := `{"name":"orders","schema":{"type":"object","properties":{"project_id":{"type":"string"},"title":{"type":"string"}}}}`
	expect(t, request(a, "POST", "/_admin/v1/entities", base, js, ""), 201)
	expect(t, request(d, "POST", "/api/v1/entities/orders", `{"project_id":"missing","title":"before"}`, js, ""), 201)
	definition := `{"name":"orders","schema":{"type":"object","properties":{"project_id":{"type":"string"},"title":{"type":"string"}}},"relations":{"project_id":{"entity":"projects","kind":"one"}},"rules":{"read":"project_id.members contains $auth.sub"},"tests":[{"as":{"sub":"anna"},"record":{"project_id":"p1","title":"before"},"related":{"project_id":{"members":["anna"]}},"expect":{"read":true}}]}`
	w := request(a, "POST", "/_admin/v1/entities/orders/validate", definition, js, "")
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"count":1`) || !strings.Contains(w.Body.String(), "referenced record does not exist") {
		t.Fatalf("missing reference was not reported: %s", w.Body.String())
	}
}

func TestUniqueConstraintsPublishAndWrite(t *testing.T) {
	a, d := handlers(t)
	const js = "application/json"
	base := `{"name":"uniques","schema":{"type":"object","properties":{"group":{"type":"string"},"code":{"type":"integer"}}}}`
	constrained := `{"name":"uniques","schema":{"type":"object","properties":{"group":{"type":"string"},"code":{"type":"integer"}}},"unique":[["group","code"]]}`
	expect(t, request(a, "POST", "/_admin/v1/entities", base, js, ""), 201)
	expect(t, request(d, "POST", "/api/v1/entities/uniques", `{"group":"same","code":7}`, js, ""), 201)
	expect(t, request(d, "POST", "/api/v1/entities/uniques", `{"group":"same","code":7}`, js, ""), 201)
	check := request(a, "POST", "/_admin/v1/entities/uniques/validate", constrained, js, "")
	expect(t, check, 200)
	if !strings.Contains(check.Body.String(), "duplicates") {
		t.Fatal(check.Body.String())
	}
	w := request(a, "PUT", "/_admin/v1/entities/uniques?force=true", constrained, js, "")
	expect(t, w, 422)
	if !strings.Contains(w.Body.String(), "duplicates") || !strings.Contains(w.Body.String(), "fields") {
		t.Fatal(w.Body.String())
	}
	// Remove one old duplicate, publish the constraint, then check conflict privacy.
	items := request(d, "GET", "/api/v1/entities/uniques", "", js, "")
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(items.Body.Bytes(), &page); err != nil || len(page.Items) != 2 {
		t.Fatalf("%s %v", items.Body.String(), err)
	}
	// Recreate a clean entity in a second name to exercise write errors.
	clean := strings.ReplaceAll(base, "uniques", "unique_clean")
	cleanUnique := strings.ReplaceAll(constrained, "uniques", "unique_clean")
	expect(t, request(a, "POST", "/_admin/v1/entities", clean, js, ""), 201)
	expect(t, request(a, "PUT", "/_admin/v1/entities/unique_clean", cleanUnique, js, ""), 200)
	freshUnique := strings.ReplaceAll(constrained, "uniques", "unique_fresh")
	expect(t, request(a, "POST", "/_admin/v1/entities", freshUnique, js, ""), 201)
	expect(t, request(d, "POST", "/api/v1/entities/unique_clean", `{"group":"private","code":9}`, js, ""), 201)
	w = request(d, "POST", "/api/v1/entities/unique_clean", `{"group":"private","code":9}`, js, "")
	expect(t, w, 409)
	if !strings.Contains(w.Body.String(), `"fields":["group","code"]`) || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), `"id"`) {
		t.Fatal(w.Body.String())
	}
}

func TestSlowBodyDoesNotBlockPublication(t *testing.T) {
	a, d := handlers(t)
	const js = "application/json"
	const ab = "/_admin/v1/entities"
	const b = "/api/v1/entities/orders"
	expect(t, request(a, "POST", ab, initial, js, ""), 201)
	record := request(d, "POST", b, `{"status":"draft"}`, js, "")
	expect(t, record, 201)
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	started := make(chan struct{})
	body := &signalReader{Reader: reader, started: started}
	r := httptest.NewRequest("PATCH", record.Header().Get("Location"), body)
	r.Header.Set("Content-Type", js)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { d.ServeHTTP(response, r); close(done) }()
	<-started
	published := make(chan *httptest.ResponseRecorder, 1)
	go func() { published <- request(a, "PUT", ab+"/orders?force=true", changed, js, "") }()
	select {
	case w := <-published:
		expect(t, w, 200)
	case <-time.After(2 * time.Second):
		t.Fatal("publication blocked by request body")
	}
	_, err := io.WriteString(writer, `{"status":"draft"}`)
	if err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()
	<-done
	expect(t, response, 422)
}

type signalReader struct {
	io.Reader
	started chan struct{}
	once    sync.Once
}

func (r *signalReader) Read(p []byte) (int, error) {
	r.once.Do(func() { close(r.started) })
	return r.Reader.Read(p)
}
func TestIntegerFilterDecimal(t *testing.T) {
	a, d := handlers(t)
	const b = "/api/v1/entities/orders"
	const js = "application/json"
	expect(t, request(a, "POST", "/_admin/v1/entities", initial, js, ""), 201)
	expect(t, request(d, "POST", b, `{"status":"draft","number":1.0}`, js, ""), 201)
	w := request(d, "POST", b+"/query", `{"filter":{"field":"number","op":"eq","value":1.0},"count":true}`, js, "")
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"total":1`) {
		t.Fatal(w.Body.String())
	}
	expect(t, request(d, "POST", b+"/query", `{"filter":{"field":"number","op":"eq","value":1.5}}`, js, ""), 400)
}

type beforeWriteStore struct {
	store.Store
	pause            atomic.Bool
	started, release chan struct{}
}

func (s *beforeWriteStore) WithTx(ctx context.Context, fn func(store.Tx) error) error {
	if s.pause.CompareAndSwap(true, false) {
		close(s.started)
		<-s.release
	}
	return s.Store.WithTx(ctx, fn)
}
func TestPublicationBetweenValidationAndWrite(t *testing.T) {
	gate := &beforeWriteStore{started: make(chan struct{}), release: make(chan struct{})}
	a, d := handlers(t, func(s store.Store) store.Store { gate.Store = s; return gate })
	const js = "application/json"
	const ab = "/_admin/v1/entities"
	const b = "/api/v1/entities/orders"
	expect(t, request(a, "POST", ab, initial, js, ""), 201)
	gate.pause.Store(true)
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- request(d, "POST", b, `{"status":"draft"}`, js, "") }()
	<-gate.started
	expect(t, request(a, "PUT", ab+"/orders", changed, js, ""), 200)
	close(gate.release)
	expect(t, <-result, 422)
	w := request(d, "GET", b+"?count=true", "", js, "")
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"total":0`) {
		t.Fatal(w.Body.String())
	}
}
