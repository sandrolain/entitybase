package api_test

import (
	"encoding/json"
	"net/url"
	"testing"
)

func TestExplain(t *testing.T) {
	for _, tenant := range []bool{false, true} {
		f := setup(t, tenant)
		f.publish(t, `{"name":"notes","query":{"unindexed":true},"schema":{"type":"object","properties":{"title":{"type":"string"},"body":{"type":"string"},"tags":{"type":"array","items":{"type":"string"}}}},"indexes":["title","tags"],"rules":{"read":"$auth.sub != \"\""}}`, 201)
		for filter, fullScan := range map[string]bool{
			`{"field":"title","op":"eq","value":"a"}`:      false,
			`{"field":"tags","op":"contains","value":"a"}`: false,
			`{"field":"body","op":"eq","value":"a"}`:       true,
		} {
			w := f.req(t, f.admin, "admin", "GET", adminBase+"/notes/explain?filter="+url.QueryEscape(filter), "", "", 200)
			var out struct {
				FullScan bool     `json:"full_scan"`
				Indexes  []string `json:"indexes"`
				Steps    []string `json:"steps"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			// Without a usable index SQLite may still walk one, to filter by tenant.
			if len(out.Steps) == 0 || !fullScan && (out.FullScan || len(out.Indexes) == 0) || fullScan && !tenant && !out.FullScan {
				t.Errorf("tenant=%v %s: %s", tenant, filter, w.Body)
			}
		}
		f.req(t, f.admin, "admin", "GET", adminBase+"/notes/explain?filter=%7B", "", "", 400)
		f.req(t, f.admin, "admin", "GET", adminBase+"/missing/explain", "", "", 404)
		f.req(t, f.admin, "owner", "GET", adminBase+"/notes/explain", "", "", 403)
	}
}
