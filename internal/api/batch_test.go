package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestBatchCreateUpdateDeleteAndRollback(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	body := `{"operations":[{"op":"create","entity":"orders","id":"` + id.String() + `","data":{"state":"draft"}},{"op":"update","entity":"orders","id":"` + id.String() + `","if_match":1,"merge":{"org":"changed"}},{"op":"delete","entity":"orders","id":"` + id.String() + `","if_match":2}]}`
	result := f.req(t, f.data, "owner", "POST", "/api/v1/batch", body, "", 200)
	if !strings.Contains(result.Body.String(), `"status":201`) || !strings.Contains(result.Body.String(), `"status":200`) || !strings.Contains(result.Body.String(), `"status":204`) || strings.Contains(result.Body.String(), `"data"`) {
		t.Fatal(result.Body.String())
	}
	f.req(t, f.data, "owner", "GET", "/api/v1/entities/orders/"+id.String(), "", "", 404)

	other, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	failed := `{"operations":[{"op":"create","entity":"orders","id":"` + other.String() + `","data":{"state":"draft"}},{"op":"update","entity":"orders","id":"` + other.String() + `","if_match":9,"merge":{"org":"changed"}}]}`
	w := f.req(t, f.data, "owner", "POST", "/api/v1/batch", failed, "", 412)
	if !strings.Contains(w.Body.String(), `"index":1`) || !strings.Contains(w.Body.String(), `"entity":"orders"`) {
		t.Fatal(w.Body.String())
	}
	f.req(t, f.data, "owner", "GET", "/api/v1/entities/orders/"+other.String(), "", "", 404)
}

func TestBatchOneMatchesSingleMutationProblems(t *testing.T) {
	tests := []struct {
		name, user, op, state string
		status                int
	}{
		{"create allowed", "owner", "create", "draft", 201},
		{"create denied", "owner", "create", "blocked", 403},
		{"create invalid", "owner", "create", "", 422},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := setup(t, true)
			f.publish(t, definition, 201)
			id, err := uuid.NewV7()
			if err != nil {
				t.Fatal(err)
			}
			data := `{"state":"` + tt.state + `"}`
			if tt.name == "create invalid" {
				data = `{}`
			}
			single := f.req(t, f.data, tt.user, http.MethodPost, base, data, "", tt.status)
			batchStatus := tt.status
			if tt.status < 400 {
				batchStatus = http.StatusOK
			}
			batch := f.req(t, f.data, tt.user, http.MethodPost, "/api/v1/batch", `{"operations":[{"op":"create","entity":"orders","id":"`+id.String()+`","data":`+data+`}]}`, "", batchStatus)
			if tt.status < 400 {
				return
			}
			if !sameProblem(single, batch) {
				t.Fatalf("single problem %s differs from batch problem %s", single.Body.String(), batch.Body.String())
			}
		})
	}
}

func sameProblem(a, b *httptest.ResponseRecorder) bool {
	var left, right map[string]any
	if json.Unmarshal(a.Body.Bytes(), &left) != nil || json.Unmarshal(b.Body.Bytes(), &right) != nil {
		return false
	}
	delete(right, "index")
	delete(right, "entity")
	return reflect.DeepEqual(left, right)
}

func TestBatchOrderAndRevisionVisibility(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	parent, _ := uuid.NewV7()
	child, _ := uuid.NewV7()
	body := `{"operations":[{"op":"create","entity":"orders","id":"` + parent.String() + `","data":{"state":"draft"}},{"op":"create","entity":"orders","id":"` + child.String() + `","data":{"state":"draft"}},{"op":"update","entity":"orders","id":"` + parent.String() + `","if_match":1,"merge":{"org":"changed"}},{"op":"update","entity":"orders","id":"` + parent.String() + `","if_match":2,"json_patch":[{"op":"replace","path":"/org","value":"patched"}]}]}`
	f.req(t, f.data, "owner", http.MethodPost, "/api/v1/batch", body, "", 200)
	rec, err := f.db.GetRecord(t.Context(), "orders", parent.String())
	if err != nil || rec.Revision != 3 || !strings.Contains(string(rec.Data), `"state":"draft"`) {
		t.Fatalf("ordered updates: %+v %v", rec, err)
	}

	// This verifies that a later operation evaluates access against the earlier write.
	w := f.req(t, f.data, "owner", http.MethodPost, "/api/v1/batch", `{"operations":[{"op":"update","entity":"orders","id":"`+parent.String()+`","if_match":3,"merge":{"state":"closed"}},{"op":"update","entity":"orders","id":"`+parent.String()+`","if_match":4,"merge":{"state":"draft"}}]}`, "", 403)
	if !strings.Contains(w.Body.String(), `"index":1`) {
		t.Fatal(w.Body.String())
	}
}

func TestBatchOperationAndCountLimits(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"orders","schema":{"type":"object","properties":{"state":{"type":"string"}}},"rules":{"create":"public"}}`, 201)
	for n, want := range map[int]int{0: 400, 100: 200, 101: 400} {
		ops := make([]string, n)
		for i := range ops {
			ops[i] = `{"op":"create","entity":"orders","data":{"state":"draft"}}`
		}
		f.req(t, f.data, "anonymous", http.MethodPost, "/api/v1/batch", `{"operations":[`+strings.Join(ops, ",")+`]}`, "", want)
	}
}

func TestBatchSequentialDeleteAfterCascade(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"nodes","schema":{"type":"object","properties":{"parent":{"type":"string"}}},"relations":{"parent":{"entity":"nodes","kind":"one","onDelete":"cascade"}},"rules":{"create":"public","read":"public","delete":"public"}}`, 201)
	parent, _ := uuid.NewV7()
	child, _ := uuid.NewV7()
	f.req(t, f.data, "anonymous", http.MethodPost, "/api/v1/batch", `{"operations":[{"op":"create","entity":"nodes","id":"`+parent.String()+`","data":{}},{"op":"create","entity":"nodes","id":"`+child.String()+`","data":{"parent":"`+parent.String()+`"}}]}`, "", 200)
	f.req(t, f.data, "anonymous", http.MethodPost, "/api/v1/batch", `{"operations":[{"op":"delete","entity":"nodes","id":"`+parent.String()+`"},{"op":"delete","entity":"nodes","id":"`+child.String()+`"}]}`, "", 404)
}

func TestBatchStrictDecode(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	for _, body := range []string{
		`{"operations":[]}`,
		`{"operations":[{"op":"create","entity":"orders","entity":"orders","data":{}}]}`,
		`{"operations":[{"op":"delete","entity":"orders","id":"x","merge":{}}]}`,
		`{"operations":[{"op":"update","entity":"orders","id":"x","merge":{},"json_patch":[]}]}`,
	} {
		f.req(t, f.data, "owner", "POST", "/api/v1/batch", body, "", 400)
	}
}

func TestBatchLimitsTheDataOfUpdates(t *testing.T) {
	f := setup(t, true)
	f.publish(t, definition, 201)
	location := f.req(t, f.data, "owner", "POST", "/api/v1/entities/orders", `{"state":"draft","note":"`+strings.Repeat("x", 900_000)+`"}`, "", 201).Header().Get("Location")
	op := `{"op":"update","entity":"orders","id":"` + location[strings.LastIndex(location, "/")+1:] + `","merge":{}}`
	batch := func(n int) string {
		return `{"operations":[` + strings.TrimSuffix(strings.Repeat(op+",", n), ",") + `]}`
	}
	f.req(t, f.data, "owner", "POST", "/api/v1/batch", batch(5), "", 200)
	f.req(t, f.data, "owner", "POST", "/api/v1/batch", batch(100), "", 413)
}
