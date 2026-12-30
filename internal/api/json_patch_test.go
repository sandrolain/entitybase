package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func patchRequest(t *testing.T, f fixture, user, path, mediaType, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(body))
	r.Header.Set("Content-Type", mediaType)
	if token := f.tokens[user]; token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.data.ServeHTTP(w, r)
	return w
}

func TestJSONPatchConcurrentAppend(t *testing.T) {
	f := setup(t, false)
	path := "/api/v1/entities/patchlists"
	f.publish(t, `{"name":"patchlists","schema":{"type":"object","properties":{"items":{"type":"array","items":{"type":"integer"}}}},"rules":{"read":"public","create":"public","update":"public"}}`, 201)
	path = f.req(t, f.data, "owner", "POST", path, `{"items":[]}`, "", 201).Header().Get("Location")
	const writers, rounds = 8, 4
	for round := range rounds {
		start := make(chan struct{})
		results := make(chan *httptest.ResponseRecorder, writers)
		var wg sync.WaitGroup
		for i := range writers {
			wg.Add(1)
			go func(value int) {
				defer wg.Done()
				<-start
				results <- patchRequest(t, f, "owner", path, "application/json-patch+json", fmt.Sprintf(`[{"op":"add","path":"/items/-","value":%d}]`, round*writers+value))
			}(i)
		}
		close(start)
		wg.Wait()
		close(results)
		for w := range results {
			if w.Code != 200 {
				t.Fatalf("concurrent append: got %d: %s", w.Code, w.Body.String())
			}
		}
	}
	got := f.req(t, f.data, "owner", "GET", path, "", "", 200)
	var response struct{ Data struct{ Items []int } }
	if err := json.Unmarshal(got.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for _, value := range response.Data.Items {
		seen[value] = true
	}
	if len(response.Data.Items) != writers*rounds || len(seen) != writers*rounds {
		t.Fatalf("got %d appended values, want %d", len(response.Data.Items), writers*rounds)
	}
}

func TestJSONPatchMatchesMergePatchWriteDenials(t *testing.T) {
	cases := []struct {
		name, definition, user, initial, merge, json string
		want                                         int
	}{
		{"update result rule", `{"name":"orders","schema":{"type":"object","properties":{"owner":{"type":"string"},"state":{"type":"string"}}},"defaults":{"owner":"$auth.sub"},"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub","update":"owner = $auth.sub && state != \"blocked\""}}`, "owner", `{"state":"draft"}`, `{"state":"blocked"}`, `[{"op":"replace","path":"/state","value":"blocked"}]`, 403},
		{"old value rule", `{"name":"orders","schema":{"type":"object","properties":{"owner":{"type":"string"},"state":{"type":"string"}}},"defaults":{"owner":"$auth.sub"},"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub","update":"owner = $auth.sub && $old.state = \"ready\""}}`, "owner", `{"state":"draft"}`, `{"state":"hidden"}`, `[{"op":"replace","path":"/state","value":"hidden"}]`, 403},
		{"missing update permission", `{"name":"orders","schema":{"type":"object","properties":{"owner":{"type":"string"},"state":{"type":"string"}}},"defaults":{"owner":"$auth.sub"},"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub","update":"owner = $auth.sub && $auth.roles contains \"writer\""}}`, "changedRole", `{"state":"draft"}`, `{"state":"next"}`, `[{"op":"replace","path":"/state","value":"next"}]`, 403},
		{"read rule hidden", definition, "owner", `{"state":"hidden"}`, `{"state":"draft"}`, `[{"op":"replace","path":"/state","value":"draft"}]`, 404},
		{"other tenant", definition, "otherTenant", `{"state":"draft"}`, `{"state":"hidden"}`, `[{"op":"replace","path":"/state","value":"hidden"}]`, 404},
		{"invalid schema value", definition, "owner", `{"state":"draft"}`, `{"state":42}`, `[{"op":"replace","path":"/state","value":42}]`, 422},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, true)
			f.publish(t, tc.definition, 201)
			path := f.req(t, f.data, "owner", "POST", base, tc.initial, "", 201).Header().Get("Location")
			merge := f.req(t, f.data, tc.user, "PATCH", path, tc.merge, "", tc.want)
			jsonPatch := patchRequest(t, f, tc.user, path, "application/json-patch+json", tc.json)
			if jsonPatch.Code != merge.Code || jsonPatch.Code != tc.want {
				t.Fatalf("merge=%d JSON Patch=%d want=%d", merge.Code, jsonPatch.Code, tc.want)
			}
		})
	}
}

func TestJSONPatchReadOnlyFields(t *testing.T) {
	f := setup(t, true)
	def := `{"name":"locked","schema":{"type":"object","properties":{"owner":{"type":"string","readOnly":true},"spare":{"type":"string","readOnly":true},"profile":{"type":"object","properties":{"name":{"type":"string"},"lock":{"type":"string","readOnly":true}}}}},"defaults":{"owner":"$auth.sub","profile.lock":"x"},"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub","update":"owner = $auth.sub"}}`
	f.publish(t, def, 201)
	path := f.req(t, f.data, "owner", "POST", "/api/v1/entities/locked", `{"profile":{"name":"n"}}`, "", 201).Header().Get("Location")
	for _, tc := range []struct{ body, field string }{
		{`[{"op":"replace","path":"/owner","value":"bob"}]`, "/owner"},
		{`[{"op":"remove","path":"/owner"}]`, "/owner"},
		{`[{"op":"replace","path":"/profile/lock","value":"y"}]`, "/profile/lock"},
		{`[{"op":"replace","path":"/profile","value":{"name":"n"}}]`, "/profile/lock"},
		{`[{"op":"remove","path":"/profile"}]`, "/profile/lock"},
	} {
		w := patchRequest(t, f, "owner", path, "application/json-patch+json", tc.body)
		if w.Code != 422 || !strings.Contains(w.Body.String(), `"path":"`+tc.field+`"`) {
			t.Fatalf("read-only change: got %d %s", w.Code, w.Body.String())
		}
	}
	if w := patchRequest(t, f, "owner", path, "application/json-patch+json", `[{"op":"replace","path":"/owner","value":"alice"}]`); w.Code != 200 {
		t.Fatalf("same read-only value: %d %s", w.Code, w.Body.String())
	}
	newPath := f.req(t, f.data, "owner", "POST", "/api/v1/entities/locked", `{"profile":{"name":"n"}}`, "", 201).Header().Get("Location")
	w := patchRequest(t, f, "owner", newPath, "application/json-patch+json", `[{"op":"add","path":"/spare","value":"x"}]`)
	if w.Code != 422 || !strings.Contains(w.Body.String(), `"path":"/spare"`) {
		t.Fatalf("adding absent read-only field: %d %s", w.Code, w.Body.String())
	}
}

func TestJSONPatchManyRelationAndUniqueValidation(t *testing.T) {
	f, ids := relationFixture(t)
	path := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"code":"array","customers":[%q]}`, ids["owner"]), "", 201).Header().Get("Location")
	for _, id := range []string{ids["other"], ids["missing"]} {
		w := patchRequest(t, f, "owner", path, "application/json-patch+json", fmt.Sprintf(`[{"op":"add","path":"/customers/-","value":%q}]`, id))
		if w.Code != 422 || !strings.Contains(w.Body.String(), `"path":"/customers"`) {
			t.Fatalf("unavailable relation %q: %d %s", id, w.Code, w.Body.String())
		}
	}
	added := patchRequest(t, f, "owner", path, "application/json-patch+json", fmt.Sprintf(`[{"op":"add","path":"/customers/-","value":%q}]`, ids["owner"]))
	if added.Code != 200 || !strings.Contains(added.Body.String(), fmt.Sprintf(`"customers":[%q,%q]`, ids["owner"], ids["owner"])) {
		t.Fatalf("readable relation was not appended: %d %s", added.Code, added.Body.String())
	}
	f.req(t, f.data, "owner", "POST", base, `{"code":"taken"}`, "", 201)
	unique := patchRequest(t, f, "owner", path, "application/json-patch+json", `[{"op":"replace","path":"/code","value":"taken"}]`)
	if unique.Code != 409 {
		t.Fatalf("unique conflict: got %d %s", unique.Code, unique.Body.String())
	}
}

func TestJSONPatchTestGuardsRemove(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"guarded","schema":{"type":"object","properties":{"items":{"type":"array","items":{"type":"integer"}}}},"rules":{"read":"public","create":"public","update":"public"}}`, 201)
	path := f.req(t, f.data, "owner", "POST", "/api/v1/entities/guarded", `{"items":[1,2]}`, "", 201).Header().Get("Location")
	good := patchRequest(t, f, "owner", path, "application/json-patch+json", `[{"op":"test","path":"/items/0","value":1},{"op":"remove","path":"/items/0"}]`)
	if good.Code != 200 || !strings.Contains(good.Body.String(), `"items":[2]`) {
		t.Fatalf("matching guarded remove: %d %s", good.Code, good.Body.String())
	}
	changed := patchRequest(t, f, "owner", path, "application/json-patch+json", `[{"op":"test","path":"/items/0","value":1},{"op":"remove","path":"/items/0"}]`)
	if changed.Code != 409 || !strings.Contains(changed.Body.String(), `"title":"Patch test failed"`) {
		t.Fatalf("stale guarded remove: %d %s", changed.Code, changed.Body.String())
	}
}

func TestJSONPatchAuthDefaultsCannotMoveRecord(t *testing.T) {
	f := setup(t, true)
	def := `{"name":"owned","schema":{"type":"object","properties":{"owner":{"type":"string"},"tenant":{"type":"string"},"state":{"type":"string"}}},"defaults":{"owner":"$auth.sub","tenant":"$auth.tenant"},"rules":{"read":"owner = $auth.sub && tenant = $auth.tenant","create":"owner = $auth.sub","update":"owner = $auth.sub && tenant = $auth.tenant"}}`
	f.publish(t, def, 201)
	path := f.req(t, f.data, "owner", "POST", "/api/v1/entities/owned", `{"state":"draft"}`, "", 201).Header().Get("Location")
	for _, tc := range []struct{ field, value string }{{"owner", "bob"}, {"tenant", "b"}} {
		merge := f.req(t, f.data, "owner", "PATCH", path, fmt.Sprintf(`{%q:%q}`, tc.field, tc.value), "", 403)
		jsonPatch := patchRequest(t, f, "owner", path, "application/json-patch+json", fmt.Sprintf(`[{"op":"replace","path":"/%s","value":%q}]`, tc.field, tc.value))
		if jsonPatch.Code != merge.Code || jsonPatch.Code != 403 {
			t.Fatalf("%s move: merge=%d JSON Patch=%d", tc.field, merge.Code, jsonPatch.Code)
		}
	}
}

func TestJSONPatchNullAndBodyLimitMatchMergePatch(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"limited","schema":{"type":"object","required":["value"],"properties":{"value":{"type":"string"}}},"rules":{"read":"public","create":"public","update":"public"}}`, 201)
	path := f.req(t, f.data, "owner", "POST", "/api/v1/entities/limited", `{"value":"ok"}`, "", 201).Header().Get("Location")
	mergeNull := f.req(t, f.data, "owner", "PATCH", path, `{"value":null}`, "", 422)
	jsonNull := patchRequest(t, f, "owner", path, "application/json-patch+json", `[{"op":"replace","path":"/value","value":null}]`)
	if jsonNull.Code != mergeNull.Code || jsonNull.Code != 422 {
		t.Fatalf("null: merge=%d JSON Patch=%d", mergeNull.Code, jsonNull.Code)
	}
	large := strings.Repeat("x", (1<<20)+128)
	mergeLarge := f.req(t, f.data, "owner", "PATCH", path, `{"value":"`+large+`"}`, "", 413)
	jsonLarge := patchRequest(t, f, "owner", path, "application/json-patch+json", `[{"op":"replace","path":"/value","value":"`+large+`"}]`)
	if jsonLarge.Code != mergeLarge.Code || jsonLarge.Code != 413 {
		t.Fatalf("body limit: merge=%d JSON Patch=%d", mergeLarge.Code, jsonLarge.Code)
	}
}

func TestJSONPatchDocumentDepthLimit(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"deep","schema":{"type":"object","properties":{}},"rules":{"read":"public","create":"public","update":"public"}}`, 201)
	for _, tc := range []struct{ depth, want int }{{1000, 200}, {1001, 422}} {
		path := f.req(t, f.data, "owner", "POST", "/api/v1/entities/deep", `{}`, "", 201).Header().Get("Location")
		value := strings.Repeat(`{"x":`, tc.depth-2) + `{}` + strings.Repeat(`}`, tc.depth-2)
		body := `[{"op":"add","path":"/nested","value":` + value + `}]`
		w := patchRequest(t, f, "owner", path, "application/json-patch+json", body)
		if w.Code != tc.want {
			t.Fatalf("depth %d: got %d %s, want %d", tc.depth, w.Code, w.Body.String(), tc.want)
		}
	}
}
