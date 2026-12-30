package api_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func putPath(t *testing.T) string {
	t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	return base + "/" + id.String()
}

func TestPutCreateRetry(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	path := putPath(t)
	for _, invalid := range []string{"bad", uuid.NewString(), strings.ToUpper(strings.TrimPrefix(path, base+"/")), "01890abc-1234-7abc-0123-123456789abc"} {
		f.req(t, f.data, "owner", "PUT", base+"/"+invalid, `{}`, "", 400)
	}
	f.req(t, f.data, "anonymous", "PUT", path, `{}`, "", 401)
	f.req(t, f.data, "admin", "PUT", path, `{}`, "", 403)
	f.req(t, f.data, "owner", "PUT", path, `{"state":"blocked"}`, "", 403)
	f.req(t, f.data, "owner", "PUT", path, `{"state":42}`, "", 403)
	f.req(t, f.data, "owner", "PUT", path, `{"owner":"alice","state":"draft"}`, "", 422)
	body := `{"state":"draft","extra":{"b":1.0,"a":[true,3]}}`
	created := f.req(t, f.data, "owner", "PUT", path, body, "", 201)
	if created.Header().Get("Location") != path || created.Header().Get("ETag") != `"1"` || !strings.Contains(created.Body.String(), `"org":"a"`) || !strings.Contains(created.Body.String(), `"owner":"alice"`) {
		t.Fatal(created.Header(), created.Body.String())
	}
	f.req(t, f.data, "owner", "PUT", path, ` { "extra": {"a":[true,3e0],"b":1}, "state":"draft" } `, "", 200)
	conflict := f.req(t, f.data, "owner", "PUT", path, `{"state":"changed"}`, "", 409).Body.String()
	for _, user := range []string{"other", "otherTenant"} {
		if got := f.req(t, f.data, user, "PUT", path, body, "", 409).Body.String(); got != conflict {
			t.Fatal(got)
		}
	}
	f.req(t, f.data, "admin", "PUT", path, body, "", 403)
	post := f.create(t, "owner", "draft", 201).Header().Get("Location")
	if got := f.req(t, f.data, "otherTenant", "PUT", post, body, "", 409).Body.String(); got != conflict {
		t.Fatal(got)
	}
	f.req(t, f.data, "owner", "DELETE", post, "", "", 204)
	if got := f.req(t, f.data, "owner", "PUT", post, body, "", 409).Body.String(); got != conflict {
		t.Fatal(got)
	}
	f.req(t, f.data, "owner", "DELETE", path, "", "", 204)
	f.req(t, f.data, "owner", "PUT", path, body, "", 410)
	f.req(t, f.data, "other", "PUT", path, body, "", 409)
	f.req(t, f.data, "otherTenant", "PUT", path, body, "", 409)
	f.req(t, f.data, "admin", "PUT", path, body, "", 403)
	checkPage(t, f.req(t, f.data, "owner", "GET", base+"?count=true", "", "", 200), 0)
}

func TestJSONPatchRecord(t *testing.T) {
	f := setup(t, true)
	f.publish(t, `{"name":"patches","schema":{"type":"object","properties":{"owner":{"type":"string"},"items":{"type":"array","items":{"type":"integer"}}}},"defaults":{"owner":"$auth.sub"},"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub","update":"owner = $auth.sub"}}`, 201)
	created := f.req(t, f.data, "owner", "POST", "/api/v1/entities/patches", `{"items":[1,2]}`, "", 201)
	path := created.Header().Get("Location")
	patch := func(body, match string, want int) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PATCH", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json-patch+json")
		r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
		if match != "" {
			r.Header.Set("If-Match", match)
		}
		w := httptest.NewRecorder()
		f.data.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("PATCH: got %d want %d: %s", w.Code, want, w.Body.String())
		}
		return w
	}
	added := patch(`[{"op":"add","path":"/items/1","value":9}]`, `"1"`, 200)
	if !strings.Contains(added.Body.String(), `"items":[1,9,2]`) {
		t.Fatal(added.Body.String())
	}
	removed := patch(`[{"op":"remove","path":"/items/0"}]`, `"2"`, 200)
	if !strings.Contains(removed.Body.String(), `"items":[9,2]`) {
		t.Fatal(removed.Body.String())
	}
	failed := patch(`[{"op":"test","path":"/items/0","value":8}]`, `"3"`, 409)
	if !strings.Contains(failed.Body.String(), `"title":"Patch test failed"`) || !strings.Contains(failed.Body.String(), `"path":"/items/0"`) {
		t.Fatal(failed.Body.String())
	}
	invalidOperation := patch(`[{"op":"replace","path":"/items/8","value":3}]`, `"3"`, 422)
	if !strings.Contains(invalidOperation.Body.String(), `"path":"/items/8"`) || !strings.Contains(invalidOperation.Body.String(), `"message":"array index out of bounds"`) {
		t.Fatal(invalidOperation.Body.String())
	}
	patch(`[{`, `"3"`, 400)
	patch(`[]`, `"99"`, 412)
	for _, method := range []string{"POST", "PUT"} {
		target := "/api/v1/entities/patches"
		if method == "PUT" {
			target = path
		}
		r := httptest.NewRequest(method, target, strings.NewReader(`[]`))
		r.Header.Set("Content-Type", "application/json-patch+json")
		r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
		w := httptest.NewRecorder()
		f.data.ServeHTTP(w, r)
		if w.Code != 415 {
			t.Fatalf("%s accepted JSON Patch: %d %s", method, w.Code, w.Body.String())
		}
	}
	spec := f.req(t, f.admin, "admin", "GET", "/openapi.json", "", "", 200)
	if !strings.Contains(spec.Body.String(), `"application/json-patch+json"`) || !strings.Contains(spec.Body.String(), `"maxItems":100`) || !strings.Contains(spec.Body.String(), `"enum":["add","remove","replace","test"]`) {
		t.Fatal(spec.Body.String())
	}
}

func TestPutRetryCurrentRecordAndDefinition(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	path := putPath(t)
	body := `{"state":"draft"}`
	f.req(t, f.data, "owner", "PUT", path, body, "", 201)
	f.req(t, f.data, "owner", "PATCH", path, `{"state":"hidden"}`, "", 200)
	checkMetadata(t, f.req(t, f.data, "owner", "PUT", path, body, "", 200))
	changed := strings.Replace(definition, `"required":["owner","state"]`, `"required":["owner","state","org","new_field"]`, 1)
	changed = strings.Replace(changed, `"org":{"type":"string"}`, `"org":{"type":"string"},"new_field":{"type":"string"}`, 1)
	changed = strings.Replace(changed, ` && state != \"hidden\"`, "", 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders?force=true", changed, "", 200)
	w := f.req(t, f.data, "owner", "PUT", path, body, "", 200)
	if w.Header().Get("ETag") != `"2"` || !strings.Contains(w.Body.String(), `"state":"hidden"`) || strings.Contains(w.Body.String(), `"warnings"`) {
		t.Fatal(w.Header(), w.Body.String())
	}
	f.req(t, f.data, "owner", "PUT", putPath(t), body, "", 422)
	changed = strings.Replace(changed, `"create":"owner = $auth.sub && state != \"blocked\" && $auth.roles contains \"writer\"",`, "", 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders?force=true", changed, "", 200)
	f.req(t, f.data, "owner", "PUT", path, body, "", 403)
}

func TestPutConcurrent(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	path := putPath(t)
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			<-start
			r := httptest.NewRequest("PUT", path, strings.NewReader(`{"state":"draft"}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
			w := httptest.NewRecorder()
			f.data.ServeHTTP(w, r)
			results <- w
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.Code > b.Code {
		a, b = b, a
	}
	if a.Code != 200 || b.Code != 201 || a.Body.String() != b.Body.String() {
		t.Fatal(a.Code, a.Body.String(), b.Code, b.Body.String())
	}
	checkPage(t, f.req(t, f.data, "owner", "GET", base+"?count=true", "", "", 200), 1)
}

func TestPutUniqueReadOnlyAndOpenAPI(t *testing.T) {
	f := setup(t, true)
	def := strings.Replace(definition, `"org":{"type":"string"}`, `"org":{"type":"string","readOnly":true}`, 1)
	def = strings.Replace(def, `"defaults":`, `"unique":[["state"]],"defaults":`, 1)
	f.publish(t, def, 201)
	path := putPath(t)
	f.req(t, f.data, "owner", "PUT", path, `{"state":"draft","org":"a"}`, "", 422)
	f.req(t, f.data, "owner", "PUT", path, `{"state":"draft"}`, "", 201)
	other := putPath(t)
	f.req(t, f.data, "other", "PUT", other, `{"state":"draft"}`, "", 409)
	f.req(t, f.data, "otherTenant", "PUT", other, `{"state":"draft"}`, "", 201)
	f.req(t, f.data, "owner", "PUT", path, `{"state":"draft"}`, "", 200)
	r := httptest.NewRequest(http.MethodPut, putPath(t), strings.NewReader(`{"state":"draft"}`))
	r.Header.Set("Content-Type", "application/merge-patch+json")
	r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
	w := httptest.NewRecorder()
	f.data.ServeHTTP(w, r)
	if w.Code == 415 {
		t.Fatal("PUT rejected application/merge-patch+json")
	}
	w = f.req(t, f.admin, "admin", "GET", "/openapi.json", "", "", 200)
	var spec struct {
		Paths map[string]map[string]struct{ Responses map[string]json.RawMessage }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"200", "201", "400", "401", "403", "409", "410", "412", "415", "422"} {
		if _, ok := spec.Paths[base+"/{id}"]["put"].Responses[status]; !ok {
			t.Fatal("missing PUT response", status)
		}
	}
}

func TestPutDoesNotLogInput(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	sink := &auditCapture{}
	f := setup(t, true, sink)
	f.publish(t, definition, 201)
	path := putPath(t)
	const body = `{"state":"draft","secret":"private-client-value"}`
	f.req(t, f.data, "owner", "PUT", path, body, "", 201)
	f.req(t, f.data, "otherTenant", "PUT", path, body, "", 409)
	f.req(t, f.data, "admin", "PUT", path, body, "", 403)
	f.req(t, f.data, "owner", "PUT", path, body, "", 200)
	if strings.Contains(logs.String(), "private-client-value") {
		t.Fatal("request data in logs")
	}
	for _, event := range sink.entries {
		if strings.Contains(event.Details, "private-client-value") {
			t.Fatal("request data in audit")
		}
	}
}

func TestPutCreateRulePrecedesRecordLookup(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	const draft = `{"state":"draft"}`
	free, own, otherTenant, deleted := putPath(t), putPath(t), putPath(t), putPath(t)
	f.req(t, f.data, "owner", "PUT", own, draft, "", 201)
	f.req(t, f.data, "otherTenant", "PUT", otherTenant, draft, "", 201)
	f.req(t, f.data, "owner", "PUT", deleted, draft, "", 201)
	f.req(t, f.data, "owner", "DELETE", deleted, "", "", 204)

	changed := strings.Replace(definition, `state != \"blocked\" && $auth.roles`, `state = \"closed\" && $auth.roles`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/orders", changed, "", 200)
	want := f.req(t, f.data, "owner", "PUT", free, draft, "", 403).Body.String()
	for _, path := range []string{own, otherTenant, deleted} {
		if got := f.req(t, f.data, "owner", "PUT", path, draft, "", 403).Body.String(); got != want {
			t.Fatalf("denial for %s: got %q want %q", path, got, want)
		}
	}
	f.req(t, f.data, "owner", "PUT", own, `{"state":"blocked"}`, "", 403)
}

func TestPutIfMatchNeverWrites(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	path := putPath(t)
	const body = `{"state":"draft"}`
	for _, value := range []string{"*", `"1"`, ""} {
		r := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+f.tokens["owner"])
		r.Header.Set("If-Match", value)
		w := httptest.NewRecorder()
		f.data.ServeHTTP(w, r)
		if w.Code != http.StatusPreconditionFailed {
			t.Fatalf("If-Match %q: %d %s", value, w.Code, w.Body.String())
		}
	}
	f.req(t, f.data, "owner", "GET", path, "", "", 404)
	f.req(t, f.data, "owner", "PUT", path, body, "", 201)
	f.req(t, f.data, "owner", "PUT", path, body, `"1"`, 412)
}
