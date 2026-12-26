package admin_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

type tenantTestClient struct {
	admin http.Handler
	data  http.Handler
	mint  func(tenant string, roles ...string) string
	audit *auditSpy
}

// newTenantTestClient creates authenticated admin and data handlers and signs requests for a tenant.
func newTenantTestClient(t *testing.T) *tenantTestClient {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import(public)
	if err != nil {
		t.Fatal(err)
	}
	if err := key.Set(jwk.KeyIDKey, "tenant-test"); err != nil {
		t.Fatal(err)
	}
	keys := jwk.NewSet()
	if err := keys.AddKey(key); err != nil {
		t.Fatal(err)
	}
	keyBytes, err := json.Marshal(keys)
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
	t.Cleanup(func() { _ = db.Close() })
	c, err := catalog.New(context.Background(), db, true)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultAuthConfig()
	cfg.Issuer, cfg.Audience, cfg.AdminRole = "https://issuer.example", "entitybase", "admin"
	cfg.JWKSFile = keysPath
	cfg.Claims.Tenant = "tenant"
	cfg.GlobalAdminRole = "global-admin"
	v, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	spy := &auditSpy{}
	return &tenantTestClient{
		admin: admin.HandlerWithOptions(db, 1<<20, v, nil, spy, c),
		data:  v.Middleware(api.Service(1<<20, "tenant", nil, c), false),
		audit: spy,
		mint: func(tenant string, roles ...string) string {
			claims := map[string]any{"iss": "https://issuer.example", "aud": "entitybase", "exp": time.Now().Add(time.Hour).Unix(), "sub": "tenant-test-user", "tenant": tenant, "roles": roles}
			payload, err := json.Marshal(claims)
			if err != nil {
				t.Fatal(err)
			}
			headers := jws.NewHeaders()
			if err := headers.Set(jws.KeyIDKey, "tenant-test"); err != nil {
				t.Fatal(err)
			}
			token, err := jws.Sign(payload, jws.WithKey(jwa.EdDSA(), private, jws.WithProtectedHeaders(headers)))
			if err != nil {
				t.Fatal(err)
			}
			return string(token)
		},
	}
}

func TestTenantDefinitionPublishingRequiresGlobalAdmin(t *testing.T) {
	c := newTenantTestClient(t)
	const base = "/_admin/v1/entities"
	valid := `{"name":"guarded_definition","schema":{"type":"object","properties":{}}}`
	tests := []struct{ method, path, body string }{
		{"POST", base, valid},
		{"POST", base, `{"schema":`},
		{"PUT", base + "/missing", valid},
		{"PUT", base + "/missing?force=true", `no json`},
		{"POST", base + "/missing/validate", valid},
		{"POST", base + "/missing/validate", `no json`},
		{"POST", "/_admin/v1/apply", "[" + valid + "]"},
		{"POST", "/_admin/v1/apply", `no json`},
	}
	for i, tc := range tests {
		w := c.requestAs(t, false, "tenant-a", []string{"admin"}, tc.method, tc.path, tc.body)
		if w.Code != http.StatusForbidden {
			t.Fatalf("case %d %s %s: %d %s", i, tc.method, tc.path, w.Code, w.Body)
		}
		if len(c.audit.entries) != 1 || c.audit.entries[0].Action != "access_denied" {
			t.Fatalf("case %d expected one denial audit entry, got %#v", i, c.audit.entries)
		}
		c.audit.entries = nil
	}
	list := c.requestAs(t, false, "tenant-a", []string{"admin", "global-admin"}, "GET", base, "")
	if list.Code != http.StatusOK || strings.TrimSpace(list.Body.String()) != "[]" {
		t.Fatalf("denied requests changed definitions: %d %s", list.Code, list.Body)
	}
}

func (c *tenantTestClient) request(t *testing.T, data bool, tenant, method, path, body string) *httptest.ResponseRecorder {
	return c.requestAs(t, data, tenant, []string{"admin", "global-admin"}, method, path, body)
}

func (c *tenantTestClient) requestAs(t *testing.T, data bool, tenant string, roles []string, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	h := c.admin
	if data {
		h = c.data
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+c.mint(tenant, roles...))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestInvalidRecordsAreTenantScoped(t *testing.T) {
	c := newTenantTestClient(t)
	const base = "/_admin/v1/entities"
	const dataBase = "/api/v1/entities/tenant_invalid"
	const rules = `"rules":{"create":"$auth.roles contains \"admin\"","read":"$auth.roles contains \"admin\""}`
	const schemaV1 = `{"name":"tenant_invalid","schema":{"type":"object","required":["status"],"properties":{"status":{"type":"string"},"secret":{"type":"string"}}},` + rules + `}`
	if w := c.request(t, false, "tenant-a", "POST", base, schemaV1); w.Code != http.StatusCreated {
		t.Fatalf("publish initial schema: %d %s", w.Code, w.Body)
	}
	ids := map[string]string{}
	for _, record := range []struct{ tenant, body string }{
		{"tenant-a", `{"status":"draft","secret":"only-a"}`},
		{"tenant-b", `{"status":"draft","secret":"only-b"}`},
	} {
		w := c.request(t, true, record.tenant, "POST", dataBase, record.body)
		if w.Code != http.StatusCreated {
			t.Fatalf("create record for %s: %d %s", record.tenant, w.Code, w.Body)
		}
		ids[record.tenant] = strings.TrimPrefix(w.Header().Get("Location"), dataBase+"/")
		if ids[record.tenant] == "" {
			t.Fatalf("create record for %s returned no record ID", record.tenant)
		}
	}
	changed := `{"name":"tenant_invalid","schema":{"type":"object","required":["status"],"properties":{"status":{"enum":["published"]},"secret":{"type":"string"}}},` + rules + `}`
	if w := c.request(t, false, "tenant-a", "PUT", base+"/tenant_invalid?force=true", changed); w.Code != http.StatusOK {
		t.Fatalf("publish changed schema: %d %s", w.Code, w.Body)
	}
	for own, other := range map[string]string{"tenant-a": "only-b", "tenant-b": "only-a"} {
		w := c.requestAs(t, false, own, []string{"admin"}, "GET", base+"/tenant_invalid/invalid", "")
		if w.Code != http.StatusOK {
			t.Fatalf("invalid records for %s: %d %s", own, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), other) || strings.Contains(w.Body.String(), ids[map[string]string{"tenant-a": "tenant-b", "tenant-b": "tenant-a"}[own]]) {
			t.Fatalf("tenant %s response exposed other tenant data: %s", own, w.Body)
		}
		if !strings.Contains(w.Body.String(), ids[own]) {
			t.Fatalf("tenant %s response omitted own record: %s", own, w.Body)
		}
	}
}

func TestTenantAdminValidationAndPublicationHideOtherRecords(t *testing.T) {
	c := newTenantTestClient(t)
	const base = "/_admin/v1/entities"
	const rules = `"rules":{"create":"$auth.roles contains \"admin\"","read":"$auth.roles contains \"admin\""}`
	initial := `{"name":"hidden_invalid","schema":{"type":"object","properties":{"state":{"type":"string"}}},` + rules + `}`
	if w := c.request(t, false, "tenant-a", "POST", base, initial); w.Code != http.StatusCreated {
		t.Fatalf("publish initial schema: %d %s", w.Code, w.Body)
	}
	created := c.request(t, true, "tenant-b", "POST", "/api/v1/entities/hidden_invalid", `{"state":"draft"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create other tenant record: %d %s", created.Code, created.Body)
	}
	otherID := strings.TrimPrefix(created.Header().Get("Location"), "/api/v1/entities/hidden_invalid/")
	changed := `{"name":"hidden_invalid","schema":{"type":"object","required":["state"],"properties":{"state":{"enum":["published"]}}},` + rules + `}`
	validated := c.request(t, false, "tenant-a", "POST", base+"/hidden_invalid/validate", changed)
	if validated.Code != http.StatusOK || !strings.Contains(validated.Body.String(), `"count":1`) || !strings.Contains(validated.Body.String(), `"examples":[]`) || strings.Contains(validated.Body.String(), otherID) {
		t.Fatalf("validate exposed other tenant record: %d %s", validated.Code, validated.Body)
	}
	put := c.request(t, false, "tenant-a", "PUT", base+"/hidden_invalid", changed)
	if put.Code != http.StatusConflict || !strings.Contains(put.Body.String(), `"examples":[]`) || strings.Contains(put.Body.String(), otherID) {
		t.Fatalf("PUT rejection exposed other tenant record: %d %s", put.Code, put.Body)
	}

	applyInitial := `{"name":"hidden_apply","schema":{"type":"object","properties":{"state":{"type":"string"}}},` + rules + `}`
	if w := c.request(t, false, "tenant-a", "POST", base, applyInitial); w.Code != http.StatusCreated {
		t.Fatalf("publish apply schema: %d %s", w.Code, w.Body)
	}
	applyCreated := c.request(t, true, "tenant-b", "POST", "/api/v1/entities/hidden_apply", `{"state":"draft"}`)
	if applyCreated.Code != http.StatusCreated {
		t.Fatalf("create apply record: %d %s", applyCreated.Code, applyCreated.Body)
	}
	applyChanged := strings.ReplaceAll(strings.ReplaceAll(changed, "hidden_invalid", "hidden_apply"), "published", "ready")
	apply := c.request(t, false, "tenant-a", "POST", "/_admin/v1/apply", "["+applyChanged+"]")
	if apply.Code != http.StatusConflict || !strings.Contains(apply.Body.String(), `"examples":[]`) || strings.Contains(apply.Body.String(), strings.TrimPrefix(applyCreated.Header().Get("Location"), "/api/v1/entities/hidden_apply/")) {
		t.Fatalf("apply rejection exposed other tenant record: %d %s", apply.Code, apply.Body)
	}

	manyInitial := `{"name":"many_invalid","schema":{"type":"object","properties":{"state":{"type":"string"}}},` + rules + `}`
	if w := c.request(t, false, "tenant-a", "POST", base, manyInitial); w.Code != http.StatusCreated {
		t.Fatalf("publish many-record schema: %d %s", w.Code, w.Body)
	}
	firstOtherID := ""
	for i := 0; i < 21; i++ {
		w := c.request(t, true, "tenant-b", "POST", "/api/v1/entities/many_invalid", `{"state":"draft"}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("create other invalid record: %d %s", w.Code, w.Body)
		}
		if i == 0 {
			firstOtherID = strings.TrimPrefix(w.Header().Get("Location"), "/api/v1/entities/many_invalid/")
		}
	}
	own := c.request(t, true, "tenant-a", "POST", "/api/v1/entities/many_invalid", `{"state":"draft"}`)
	if own.Code != http.StatusCreated {
		t.Fatalf("create own invalid record: %d %s", own.Code, own.Body)
	}
	ownID := strings.TrimPrefix(own.Header().Get("Location"), "/api/v1/entities/many_invalid/")
	manyChanged := `{"name":"many_invalid","schema":{"type":"object","required":["state"],"properties":{"state":{"enum":["published"]}}},` + rules + `}`
	manyValidated := c.request(t, false, "tenant-a", "POST", base+"/many_invalid/validate", manyChanged)
	if manyValidated.Code != http.StatusOK || !strings.Contains(manyValidated.Body.String(), ownID) || strings.Contains(manyValidated.Body.String(), firstOtherID) {
		t.Fatalf("validation limit hid own record or exposed other record: %d %s", manyValidated.Code, manyValidated.Body)
	}
	manyRejected := c.request(t, false, "tenant-a", "PUT", base+"/many_invalid", manyChanged)
	if manyRejected.Code != http.StatusConflict || !strings.Contains(manyRejected.Body.String(), ownID) || strings.Contains(manyRejected.Body.String(), firstOtherID) {
		t.Fatalf("publication limit hid own record or exposed other record: %d %s", manyRejected.Code, manyRejected.Body)
	}
}

func TestTenantAdminDuplicateVisibilityAndLimit(t *testing.T) {
	c := newTenantTestClient(t)
	const base = "/_admin/v1/entities"
	const entity = "hidden_unique"
	const rules = `"rules":{"create":"$auth.roles contains \"admin\"","read":"$auth.roles contains \"admin\""}`
	initial := `{"name":"hidden_unique","schema":{"type":"object","properties":{"key":{"type":"string"}}},` + rules + `}`
	if w := c.request(t, false, "tenant-a", "POST", base, initial); w.Code != http.StatusCreated {
		t.Fatalf("publish initial schema: %d %s", w.Code, w.Body)
	}
	otherIDs := []string{}
	for i := 0; i < 21; i++ {
		for j := 0; j < 2; j++ {
			w := c.request(t, true, "tenant-b", "POST", "/api/v1/entities/"+entity, `{"key":"other-`+strconv.Itoa(i)+`"}`)
			if w.Code != http.StatusCreated {
				t.Fatalf("create other duplicate: %d %s", w.Code, w.Body)
			}
			otherIDs = append(otherIDs, strings.TrimPrefix(w.Header().Get("Location"), "/api/v1/entities/"+entity+"/"))
		}
	}
	ownIDs := []string{}
	for i := 0; i < 2; i++ {
		w := c.request(t, true, "tenant-a", "POST", "/api/v1/entities/"+entity, `{"key":"own-value"}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("create own duplicate: %d %s", w.Code, w.Body)
		}
		ownIDs = append(ownIDs, strings.TrimPrefix(w.Header().Get("Location"), "/api/v1/entities/"+entity+"/"))
	}
	constrained := `{"name":"hidden_unique","schema":{"type":"object","properties":{"key":{"type":"string"}}},"unique":[["key"]],` + rules + `}`
	validated := c.request(t, false, "tenant-a", "POST", base+"/"+entity+"/validate", constrained)
	if validated.Code != http.StatusOK || !strings.Contains(validated.Body.String(), `"hidden_duplicates":true`) || !strings.Contains(validated.Body.String(), ownIDs[0]) || strings.Contains(validated.Body.String(), otherIDs[0]) {
		t.Fatalf("validate duplicate visibility: %d %s", validated.Code, validated.Body)
	}
	rejected := c.request(t, false, "tenant-a", "PUT", base+"/"+entity, constrained)
	if rejected.Code != http.StatusUnprocessableEntity || !strings.Contains(rejected.Body.String(), `"hidden_duplicates":true`) || !strings.Contains(rejected.Body.String(), ownIDs[0]) || strings.Contains(rejected.Body.String(), otherIDs[0]) {
		t.Fatalf("duplicate rejection visibility: %d %s", rejected.Code, rejected.Body)
	}

	const onlyOther = "hidden_unique_other"
	otherInitial := `{"name":"hidden_unique_other","schema":{"type":"object","properties":{"key":{"type":"string"}}},` + rules + `}`
	if w := c.request(t, false, "tenant-a", "POST", base, otherInitial); w.Code != http.StatusCreated {
		t.Fatalf("publish other-only schema: %d %s", w.Code, w.Body)
	}
	for i := 0; i < 2; i++ {
		w := c.request(t, true, "tenant-b", "POST", "/api/v1/entities/"+onlyOther, `{"key":"private"}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("create other-only duplicate: %d %s", w.Code, w.Body)
		}
	}
	otherConstrained := `{"name":"hidden_unique_other","schema":{"type":"object","properties":{"key":{"type":"string"}}},"unique":[["key"]],` + rules + `}`
	otherValidated := c.request(t, false, "tenant-a", "POST", base+"/"+onlyOther+"/validate", otherConstrained)
	if otherValidated.Code != http.StatusOK || strings.Contains(otherValidated.Body.String(), `"duplicates"`) || !strings.Contains(otherValidated.Body.String(), `"hidden_duplicates":true`) {
		t.Fatalf("other-only duplicate validation: %d %s", otherValidated.Code, otherValidated.Body)
	}
	otherRejected := c.request(t, false, "tenant-a", "PUT", base+"/"+onlyOther, otherConstrained)
	if otherRejected.Code != http.StatusUnprocessableEntity || !strings.Contains(otherRejected.Body.String(), `"duplicates":[]`) || !strings.Contains(otherRejected.Body.String(), `"hidden_duplicates":true`) {
		t.Fatalf("other-only duplicate rejection: %d %s", otherRejected.Code, otherRejected.Body)
	}
}

func TestTenantAdminApplyHidesMissingRelationRecords(t *testing.T) {
	c := newTenantTestClient(t)
	const base = "/_admin/v1/entities"
	const rules = `"rules":{"create":"$auth.roles contains \"admin\"","read":"$auth.roles contains \"admin\""}`
	initial := `{"name":"hidden_relation","schema":{"type":"object","properties":{"target":{"type":"string"}}},` + rules + `}`
	if w := c.request(t, false, "tenant-a", "POST", base, initial); w.Code != http.StatusCreated {
		t.Fatalf("publish initial relation schema: %d %s", w.Code, w.Body)
	}
	created := c.request(t, true, "tenant-b", "POST", "/api/v1/entities/hidden_relation", `{"target":"missing"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create relation record: %d %s", created.Code, created.Body)
	}
	otherID := strings.TrimPrefix(created.Header().Get("Location"), "/api/v1/entities/hidden_relation/")
	withRelation := `{"name":"hidden_relation","schema":{"type":"object","properties":{"target":{"type":"string","description":"updated"}}},"relations":{"target":{"entity":"targets","kind":"one"}},` + rules + `}`
	apply := c.request(t, false, "tenant-a", "POST", "/_admin/v1/apply", "["+withRelation+"]")
	if apply.Code != http.StatusConflict || !strings.Contains(apply.Body.String(), `"count":1`) || !strings.Contains(apply.Body.String(), `"examples":[]`) || strings.Contains(apply.Body.String(), otherID) {
		t.Fatalf("apply relation rejection exposed other tenant record: %d %s", apply.Code, apply.Body)
	}
}
