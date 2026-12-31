package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/store"
)

func TestBatchOneMatchesSingleMutation(t *testing.T) {
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	idString := id.String()
	const orders = `{"name":"orders","schema":{"type":"object","required":["owner","state"],"properties":{"owner":{"type":"string"},"state":{"type":"string"},"code":{"type":"string"},"locked":{"type":"string","readOnly":true}}},"defaults":{"owner":"$auth.sub"},"unique":[["code"]],"rules":{"read":"owner = $auth.sub && state != \"hidden\"","create":"owner = $auth.sub && state != \"blocked\" && $auth.roles contains \"writer\"","update":"owner = $auth.sub && $old.state = \"draft\"","delete":"owner = $auth.sub && state = \"draft\""}}`
	const publicOrders = `{"name":"orders","schema":{"type":"object","properties":{"state":{"type":"string"},"items":{"type":"array","items":{"type":"integer"}}}},"rules":{"read":"public","create":"public","update":"public","delete":"public"}}`
	type testCase struct {
		name, definition, user, method, path, body, match, operation string
		want                                                         int
		allowed, deleted, anonymous                                  bool
		prepare                                                      func(*testing.T, fixture) string
	}
	seed := func(t *testing.T, f fixture, state, extra string) string {
		t.Helper()
		path := f.req(t, f.data, "owner", http.MethodPost, base, `{"state":"`+state+`"`+extra+`}`, "", 201).Header().Get("Location")
		return strings.TrimPrefix(path, base+"/")
	}
	cases := []testCase{
		{name: "create with id", definition: orders, user: "owner", method: http.MethodPut, path: base + "/" + idString, body: `{"state":"draft"}`, want: 201, allowed: true, operation: `{"op":"create","entity":"orders","id":"` + idString + `","data":{"state":"draft"}}`, prepare: func(*testing.T, fixture) string { return idString }},
		{name: "create without id", definition: orders, user: "owner", method: "POST", path: base, body: `{"state":"draft"}`, want: 201, allowed: true, operation: `{"op":"create","entity":"orders","data":{"state":"draft"}}`},
		{name: "merge patch", definition: orders, user: "owner", method: "PATCH", path: base + "/" + idString, body: `{"state":"ready"}`, want: 200, allowed: true, prepare: func(t *testing.T, f fixture) string { return seed(t, f, "draft", "") }, operation: `{"op":"update","entity":"orders","id":"` + idString + `","merge":{"state":"ready"}}`},
		{name: "JSON Patch", definition: orders, user: "owner", method: "PATCH", path: base + "/" + idString, body: `[{"op":"replace","path":"/state","value":"ready"}]`, want: 200, allowed: true, prepare: func(t *testing.T, f fixture) string { return seed(t, f, "draft", "") }, operation: `{"op":"update","entity":"orders","id":"` + idString + `","json_patch":[{"op":"replace","path":"/state","value":"ready"}]}`},
		{name: "delete", definition: orders, user: "owner", method: "DELETE", path: base + "/" + idString, want: 204, allowed: true, deleted: true, prepare: func(t *testing.T, f fixture) string { return seed(t, f, "draft", "") }, operation: `{"op":"delete","entity":"orders","id":"` + idString + `"}`},
		{name: "permission denied", definition: orders, user: "owner", method: "POST", path: base, body: `{"state":"blocked"}`, want: 403, operation: `{"op":"create","entity":"orders","id":"` + idString + `","data":{"state":"blocked"}}`},
		{name: "authentication required", definition: orders, user: "", method: "POST", path: base, body: `{"state":"draft"}`, want: 401, anonymous: true, operation: `{"op":"create","entity":"orders","id":"` + idString + `","data":{"state":"draft"}}`},
		{name: "hidden record", definition: orders, user: "owner", method: "PATCH", path: base + "/" + idString, body: `{"state":"ready"}`, want: 404, prepare: func(t *testing.T, f fixture) string { return seed(t, f, "hidden", "") }, operation: `{"op":"update","entity":"orders","id":"` + idString + `","merge":{"state":"ready"}}`},
		{name: "unknown record", definition: orders, user: "owner", method: "DELETE", path: base + "/" + idString, want: 404, operation: `{"op":"delete","entity":"orders","id":"` + idString + `"}`},
		{name: "unknown entity", definition: "", user: "owner", method: "POST", path: "/api/v1/entities/missing", body: `{}`, want: 404, operation: `{"op":"create","entity":"missing","data":{}}`},
		{name: "disabled entity", definition: orders, user: "owner", method: "POST", path: base, body: `{"state":"draft"}`, want: 409, operation: `{"op":"create","entity":"orders","id":"` + idString + `","data":{"state":"draft"}}`, prepare: func(t *testing.T, f fixture) string {
			if err := f.db.WithTx(t.Context(), func(tx store.Tx) error { return tx.SetEntityStatus(t.Context(), "orders", "disabled") }); err != nil {
				t.Fatal(err)
			}
			return idString
		}},
		{name: "invalid data", definition: orders, user: "owner", method: "POST", path: base, body: `{}`, want: 422, operation: `{"op":"create","entity":"orders","id":"` + idString + `","data":{}}`},
		{name: "read-only field", definition: orders, user: "owner", method: "PATCH", path: base + "/" + idString, body: `{"locked":"changed"}`, want: 422, prepare: func(t *testing.T, f fixture) string { return seed(t, f, "draft", "") }, operation: `{"op":"update","entity":"orders","id":"` + idString + `","merge":{"locked":"changed"}}`},
		{name: "missing reference", definition: `{"name":"orders","schema":{"type":"object","properties":{"state":{"type":"string"},"customer":{"type":"string"}}},"relations":{"customer":{"entity":"customers","kind":"one"}},"rules":{"read":"public","create":"public"}}`, user: "owner", method: "POST", path: base, body: `{"state":"draft","customer":"01941f5e-7b00-7000-8000-000000000099"}`, want: 422, operation: `{"op":"create","entity":"orders","id":"` + idString + `","data":{"state":"draft","customer":"01941f5e-7b00-7000-8000-000000000099"}}`},
		{name: "unique violation", definition: orders, user: "owner", method: "POST", path: base, body: `{"state":"draft","code":"taken"}`, want: 409, prepare: func(t *testing.T, f fixture) string { seed(t, f, "draft", `,"code":"taken"`); return idString }, operation: `{"op":"create","entity":"orders","id":"` + idString + `","data":{"state":"draft","code":"taken"}}`},
		{name: "wrong revision", definition: orders, user: "owner", method: "PATCH", path: base + "/" + idString, body: `{"state":"ready"}`, match: `"9"`, want: 412, prepare: func(t *testing.T, f fixture) string { return seed(t, f, "draft", "") }, operation: `{"op":"update","entity":"orders","id":"` + idString + `","if_match":9,"merge":{"state":"ready"}}`},
		{name: "delete referenced record", definition: `{"name":"orders","schema":{"type":"object","properties":{"state":{"type":"string"},"parent":{"type":"string"}}},"relations":{"parent":{"entity":"orders","kind":"one","onDelete":"restrict"}},"rules":{"read":"public","create":"public","delete":"public"}}`, user: "owner", method: "DELETE", path: base + "/" + idString, want: 409, prepare: func(t *testing.T, f fixture) string {
			pid := f.req(t, f.data, "owner", "POST", base, `{"state":"draft"}`, "", 201).Header().Get("Location")
			f.req(t, f.data, "owner", "POST", base, `{"state":"draft","parent":"`+strings.TrimPrefix(pid, base+"/")+`"}`, "", 201)
			return strings.TrimPrefix(pid, base+"/")
		}, operation: `{"op":"delete","entity":"orders","id":"` + idString + `"}`},
		{name: "failed JSON Patch test", definition: publicOrders, user: "owner", method: "PATCH", path: "/api/v1/entities/orders/" + idString, body: `[{"op":"test","path":"/items/0","value":2}]`, want: 409, prepare: func(t *testing.T, f fixture) string {
			return f.req(t, f.data, "owner", "POST", "/api/v1/entities/orders", `{"items":[1]}`, "", 201).Header().Get("Location")[len("/api/v1/entities/orders/"):]
		}, operation: `{"op":"update","entity":"orders","id":"` + idString + `","json_patch":[{"op":"test","path":"/items/0","value":2}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			singleFixture, batchFixture := setup(t, false), setup(t, false)
			if tc.name == "missing reference" {
				customersDef := `{"name":"customers","schema":{"type":"object","properties":{}},"rules":{"read":"public","create":"public"}}`
				singleFixture.publish(t, customersDef, 201)
				batchFixture.publish(t, customersDef, 201)
			}
			if tc.definition != "" {
				singleFixture.publish(t, tc.definition, 201)
				batchFixture.publish(t, tc.definition, 201)
			}
			target := idString
			batchTarget := idString
			if tc.prepare != nil {
				target = tc.prepare(t, singleFixture)
				batchTarget = tc.prepare(t, batchFixture)
			}
			path := strings.ReplaceAll(tc.path, "/"+idString, "/"+target)
			if target == "" {
				path = tc.path
			}
			operation := strings.ReplaceAll(tc.operation, idString, batchTarget)
			var single *httptest.ResponseRecorder
			if tc.name == "JSON Patch" || tc.name == "failed JSON Patch test" {
				single = patchRequest(t, singleFixture, tc.user, path, "application/json-patch+json", tc.body)
				if single.Code != tc.want {
					t.Fatalf("single request: got %d want %d: %s", single.Code, tc.want, single.Body)
				}
			} else {
				single = singleFixture.req(t, singleFixture.data, tc.user, tc.method, path, tc.body, tc.match, tc.want)
			}
			batch := batchFixture.req(t, batchFixture.data, tc.user, http.MethodPost, "/api/v1/batch", `{"operations":[`+operation+`]}`, "", func() int {
				if tc.want < 400 {
					return 200
				}
				return tc.want
			}())
			if tc.want >= 400 {
				var left, right map[string]any
				if json.Unmarshal(single.Body.Bytes(), &left) != nil || json.Unmarshal(batch.Body.Bytes(), &right) != nil {
					t.Fatalf("invalid problem: single=%s batch=%s", single.Body, batch.Body)
				}
				if got, ok := right["index"]; !ok || got != float64(0) {
					t.Fatalf("batch index = %v", got)
				}
				var operationDetails struct {
					Entity string `json:"entity"`
				}
				if err := json.Unmarshal([]byte(operation), &operationDetails); err != nil {
					t.Fatal(err)
				}
				if got, ok := right["entity"]; !ok || got != operationDetails.Entity {
					t.Fatalf("batch entity = %v, want %q", got, operationDetails.Entity)
				}
				delete(right, "index")
				delete(right, "entity")
				if !reflect.DeepEqual(left, right) {
					t.Fatalf("single problem %s differs from batch problem %s", single.Body, batch.Body)
				}
				if tc.anonymous && (single.Header().Get("WWW-Authenticate") != "Bearer" || batch.Header().Get("WWW-Authenticate") != "Bearer") {
					t.Fatalf("WWW-Authenticate headers: single=%q batch=%q", single.Header().Get("WWW-Authenticate"), batch.Header().Get("WWW-Authenticate"))
				}
				return
			}
			if tc.allowed {
				compareBatchRecord(t, singleFixture, batchFixture, tc, single, batch, target, batchTarget)
			}
		})
	}
}

func compareBatchRecord(t *testing.T, singleFixture, batchFixture fixture, tc struct {
	name, definition, user, method, path, body, match, operation string
	want                                                         int
	allowed, deleted, anonymous                                  bool
	prepare                                                      func(*testing.T, fixture) string
}, single, batch *httptest.ResponseRecorder, target, batchTarget string) {
	t.Helper()
	if tc.deleted {
		if _, err := singleFixture.db.GetRecord(t.Context(), "orders", target); err == nil {
			t.Fatal("single delete retained record")
		}
		if _, err := batchFixture.db.GetRecord(t.Context(), "orders", batchTarget); err == nil {
			t.Fatal("batch delete retained record")
		}
		return
	}
	leftID, rightID := target, batchTarget
	if tc.name == "create with id" {
		leftID = target
	}
	if tc.name == "create without id" {
		var response struct {
			Results []struct {
				ID string `json:"id"`
			}
		}
		if err := json.Unmarshal(batch.Body.Bytes(), &response); err != nil || len(response.Results) != 1 {
			t.Fatalf("batch result: %s", batch.Body)
		}
		rightID = response.Results[0].ID
		leftID = strings.TrimPrefix(single.Header().Get("Location"), base+"/")
	}
	left, err := singleFixture.db.GetRecord(context.Background(), "orders", leftID)
	if err != nil {
		t.Fatal(err)
	}
	right, err := batchFixture.db.GetRecord(context.Background(), "orders", rightID)
	if err != nil {
		t.Fatal(err)
	}
	if left.Revision != right.Revision || !reflect.DeepEqual(left.Data, right.Data) {
		t.Fatalf("stored records differ: single=%+v batch=%+v", left, right)
	}
}
