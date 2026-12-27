package admin_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const publishBase = "/_admin/v1/entities"

func TestDefinitionETagsAndIfMatch(t *testing.T) {
	h, _ := handlers(t)
	first := `{"name":"etagged","schema":{"type":"object","properties":{"value":{"type":"string"}}}}`
	w := request(h, "POST", publishBase, first, "application/json", "")
	expect(t, w, http.StatusCreated)
	if got := w.Header().Get("ETag"); got != `"1"` {
		t.Fatalf("POST ETag=%q", got)
	}
	w = request(h, "GET", publishBase+"/etagged", "", "application/json", "")
	expect(t, w, http.StatusOK)
	if got := w.Header().Get("ETag"); got != `"1"` {
		t.Fatalf("GET ETag=%q", got)
	}

	cases := []struct {
		name, match string
		status      int
		body        string
	}{
		{"absent", "", 200, `{"name":"etagged","schema":{"type":"object","properties":{"value":{"type":"integer"}}}}`},
		{"wildcard", "*", 200, `{"name":"etagged","schema":{"type":"object","properties":{"value":{"type":"number"}}}}`},
		{"matching", `"3"`, 200, `{"name":"etagged","schema":{"type":"object","properties":{"value":{"type":"boolean"}}}}`},
		{"wrong", `"1"`, 412, `{"name":"etagged","schema":{"type":"object","properties":{"value":{"type":"string"}}}}`},
		{"unquoted", "3", 412, `{"name":"etagged","schema":{"type":"object","properties":{"value":{"type":"string"}}}}`},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := request(h, "PUT", publishBase+"/etagged", tc.body, "application/json", tc.match)
			expect(t, w, tc.status)
			if tc.status == 412 {
				get := request(h, "GET", publishBase+"/etagged", "", "application/json", "")
				// Successful updates before this case make the current version 4. A failed precondition must not add one.
				if !strings.Contains(get.Body.String(), `"version":4`) {
					t.Fatalf("version advanced on rejection: %s", get.Body)
				}
			}
			if tc.status == 200 && w.Header().Get("ETag") != fmt.Sprintf("%q", fmt.Sprint(i+2)) {
				t.Fatalf("PUT ETag=%q", w.Header().Get("ETag"))
			}
		})
	}
	absent := strings.Replace(first, "etagged", "absent", 1)
	expect(t, request(h, "PUT", publishBase+"/absent", absent, "application/json", "*"), http.StatusNotFound)
}

func TestConcurrentDefinitionIfMatch(t *testing.T) {
	h, _ := handlers(t)
	initial := `{"name":"race_entity","schema":{"type":"object","properties":{"v":{"type":"string"}}}}`
	expect(t, request(h, "POST", publishBase, initial, "application/json", ""), 201)
	start := make(chan struct{})
	results := make(chan int, 2)
	var wg sync.WaitGroup
	for _, typ := range []string{"integer", "boolean"} {
		wg.Add(1)
		go func(typ string) {
			defer wg.Done()
			<-start
			body := fmt.Sprintf(`{"name":"race_entity","schema":{"type":"object","properties":{"v":{"type":%q}}}}`, typ)
			results <- request(h, "PUT", publishBase+"/race_entity", body, "application/json", `"1"`).Code
		}(typ)
	}
	close(start)
	wg.Wait()
	close(results)
	counts := map[int]int{}
	for status := range results {
		counts[status]++
	}
	if counts[200] != 1 || counts[412] != 1 {
		t.Fatalf("statuses=%v", counts)
	}
	got := request(h, "GET", publishBase+"/race_entity", "", "application/json", "")
	var detail struct {
		Versions []any `json:"versions"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Versions) != 2 {
		t.Fatalf("versions=%d body=%s", len(detail.Versions), got.Body)
	}
}

func TestValidateAndPublishFailureParity(t *testing.T) {
	scored := `{"name":"target","schema":{"type":"object","properties":{"score":{"type":"integer"}}}}`
	source := `{"name":"source","schema":{"type":"object","properties":{"target_id":{"type":"string"}}},"relations":{"target_id":{"entity":"target","kind":"one"}},"rules":{"read":"target_id.score > 1"}}`
	tests := []struct {
		name, method string
		setup        []string
		body         string
		status       int
		title        string
	}{
		{"missing secret", "POST", nil, `{"name":"hooked","schema":{"type":"object","properties":{}},"webhooks":[{"name":"push","events":["create"],"url":"https://example.test/hook","secretEnv":"ENTITYBASE_WEBHOOK_PARITY_MISSING"}]}`, 422, "missing or empty: ENTITYBASE_WEBHOOK_PARITY_MISSING"},
		{"rule field changes type", "PUT", []string{scored, source}, `{"name":"target","schema":{"type":"object","properties":{"score":{"type":"string"}}}}`, 422, "score"},
		{"rule field disappears", "PUT", []string{scored, source}, `{"name":"target","schema":{"type":"object","properties":{}}}`, 422, "score"},
		{"cascade target without trash", "POST", []string{scored}, `{"name":"child","trash":{"retention":"1h"},"schema":{"type":"object","properties":{"parent_id":{"type":"string"}}},"relations":{"parent_id":{"entity":"target","kind":"one","onDelete":"cascade"}}}`, 409, "child.parent_id depends in cascade on target without trash"},
		{"missing relation target", "POST", nil, `{"name":"orphan","schema":{"type":"object","properties":{"missing_id":{"type":"string"}}},"relations":{"missing_id":{"entity":"not_here","kind":"one"}}}`, 422, "missing or disabled entity not_here"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := handlers(t)
			for _, setup := range tc.setup {
				expect(t, request(h, "POST", publishBase, setup, "application/json", ""), 201)
			}
			var definition struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal([]byte(tc.body), &definition); err != nil {
				t.Fatal(err)
			}
			entity, publish := publishBase+"/"+definition.Name, publishBase
			if tc.method == "PUT" {
				publish = entity
			}
			var titles []string
			for _, w := range []*httptest.ResponseRecorder{
				request(h, "POST", entity+"/validate", tc.body, "application/json", ""),
				request(h, tc.method, publish, tc.body, "application/json", ""),
			} {
				expect(t, w, tc.status)
				var problem struct {
					Title string `json:"title"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
					t.Fatal(err)
				}
				titles = append(titles, problem.Title)
			}
			if titles[0] != titles[1] || !strings.Contains(titles[0], tc.title) {
				t.Fatalf("titles=%q want %q", titles, tc.title)
			}
		})
	}
}

func TestValidateNewEntityIsReadOnly(t *testing.T) {
	h, _ := handlers(t)
	valid := `{"name":"checked_new","schema":{"type":"object","properties":{"code":{"type":"string"}}}}`
	if got := request(h, "GET", publishBase, "", "application/json", ""); got.Body.String() != "[]\n" {
		t.Fatalf("initial list=%s", got.Body)
	}
	check := request(h, "POST", publishBase+"/checked_new/validate", valid, "application/json", "")
	expect(t, check, 200)
	if got := request(h, "GET", publishBase, "", "application/json", ""); got.Body.String() != "[]\n" {
		t.Fatalf("validate wrote entity: %s", got.Body)
	}
	expect(t, request(h, "POST", publishBase, valid, "application/json", ""), 201)
}

func TestValidateExistingDoesNotChangeSnapshotAndListsDuplicates(t *testing.T) {
	h, d := handlers(t)
	const js = "application/json"
	base := `{"name":"checked_existing","schema":{"type":"object","properties":{"state":{"type":"string"}}}}`
	expect(t, request(h, "POST", publishBase, base, js, ""), 201)
	dataPath := "/api/v1/entities/checked_existing"
	for i := 0; i < 2; i++ {
		expect(t, request(d, "POST", dataPath, `{"state":"same"}`, js, ""), 201)
	}
	before := request(h, "GET", publishBase+"/checked_existing", "", js, "")
	changed := `{"name":"checked_existing","schema":{"type":"object","properties":{"state":{"type":"string"}}},"unique":[["state"]]}`
	validated := request(h, "POST", publishBase+"/checked_existing/validate", changed, js, "")
	expect(t, validated, 200)
	if !strings.Contains(validated.Body.String(), `"duplicates":[`) {
		t.Fatalf("duplicate response=%s", validated.Body)
	}
	expect(t, request(h, "POST", publishBase+"/checked_existing/validate", changed, js, `"1"`), 200)
	expect(t, request(h, "POST", publishBase+"/checked_existing/validate", changed, js, `"2"`), 412)
	after := request(h, "GET", publishBase+"/checked_existing", "", js, "")
	if before.Body.String() != after.Body.String() || before.Header().Get("ETag") != after.Header().Get("ETag") {
		t.Fatalf("validate changed detail: before=%s after=%s", before.Body, after.Body)
	}
}

func TestAdminMeAndOpenAPIPublishHeaders(t *testing.T) {
	h, _ := handlers(t)
	me := request(h, "GET", "/_admin/v1/me", "", "application/json", "")
	expect(t, me, 200)
	if !strings.Contains(me.Body.String(), `"subject":"anonymous"`) || !strings.Contains(me.Body.String(), `"can_publish":true`) {
		t.Fatalf("disabled-auth me=%s", me.Body)
	}
	spec := request(h, "GET", "/openapi.json", "", "application/json", "")
	expect(t, spec, 200)
	for _, needle := range []string{"/_admin/v1/me", "If-Match", "412"} {
		if !strings.Contains(spec.Body.String(), needle) {
			t.Fatalf("OpenAPI missing %q", needle)
		}
	}
}

func TestTenantMeAndDeniedPublishAudit(t *testing.T) {
	c := newTenantTestClient(t)
	c.audit.entries = nil
	for _, tc := range []struct {
		roles []string
		can   bool
	}{{[]string{"admin"}, false}, {[]string{"admin", "global-admin"}, true}} {
		w := c.requestAs(t, false, "tenant-a", tc.roles, "GET", "/_admin/v1/me", "")
		expect(t, w, 200)
		want := fmt.Sprintf(`"can_publish":%t`, tc.can)
		if !strings.Contains(w.Body.String(), want) || !strings.Contains(w.Body.String(), `"subject":"tenant-test-user"`) {
			t.Fatalf("me=%s", w.Body)
		}
	}
	if len(c.audit.entries) != 0 {
		t.Fatalf("reading permissions generated audit entries: %#v", c.audit.entries)
	}
	w := httptestNewNoToken(t, c.admin, "/_admin/v1/me")
	expect(t, w, 401)
	c.audit.entries = nil
	denied := c.requestAs(t, false, "tenant-a", []string{"admin"}, "POST", publishBase, `{"name":"denied","schema":{"type":"object","properties":{}}}`)
	expect(t, denied, 403)
	if len(c.audit.entries) != 1 || c.audit.entries[0].Action != "access_denied" {
		t.Fatalf("denial audit=%#v", c.audit.entries)
	}
	public := `{"name":"tenant_public","schema":{"type":"object","properties":{}},"rules":{"read":"public"}}`
	c.audit.entries = nil
	validated := c.requestAs(t, false, "tenant-a", []string{"admin", "global-admin"}, "POST", publishBase+"/tenant_public/validate", public)
	published := c.requestAs(t, false, "tenant-a", []string{"admin", "global-admin"}, "POST", publishBase, public)
	if validated.Code != 422 || published.Code != 422 {
		t.Fatalf("public rule validate=%d %s publish=%d %s", validated.Code, validated.Body, published.Code, published.Body)
	}
	var validationProblem, publishProblem struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal(validated.Body.Bytes(), &validationProblem)
	_ = json.Unmarshal(published.Body.Bytes(), &publishProblem)
	if validationProblem.Title != publishProblem.Title {
		t.Fatalf("public rule titles=%q/%q", validationProblem.Title, publishProblem.Title)
	}
	if len(c.audit.entries) != 0 {
		t.Fatalf("validation/publication generated audit entries: %#v", c.audit.entries)
	}
}

func httptestNewNoToken(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
