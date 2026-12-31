package admin_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPermissionsDescribeAndTest(t *testing.T) {
	h, _ := handlers(t)
	const base = "/_admin/v1/entities"
	body := `{"name":"permtest","schema":{"type":"object","properties":{"owner":{"type":"string"}}},"trash":{"retention":"1h"},"rules":{"read":"public","create":"$auth.roles contains \"editors\" || owner = \"x\"","update":"($auth.roles contains \"editors\" && owner = \"x\") || ($auth.roles contains \"editors\" || $auth.sub = \"alice\")","delete":"$auth.roles contains \"editors\""}}`
	expect(t, request(h, "POST", base, body, "application/json", ""), 201)
	described := request(h, "GET", base+"/permtest/permissions", "", "application/json", "")
	expect(t, described, 200)
	if !strings.Contains(described.Body.String(), `"version":1`) {
		t.Fatalf("permissions version is not the entity version: %s", described.Body.String())
	}
	if !strings.Contains(described.Body.String(), `"kind":"complex"`) || !strings.Contains(described.Body.String(), `"inherited_from":"delete"`) || !strings.Contains(described.Body.String(), `"known_roles":["editors"]`) {
		t.Fatalf("unexpected permissions: %s", described.Body.String())
	}
	var response struct {
		Operations []struct {
			Operation string   `json:"operation"`
			Result    string   `json:"result"`
			DependsOn []string `json:"depends_on"`
		} `json:"operations"`
	}
	for _, tc := range []struct {
		roles          string
		update, create string
		deps           []string
	}{
		{`[]`, "depends", "depends", []string{"subject"}},
		{`["editors"]`, "yes", "yes", nil},
	} {
		w := request(h, "POST", base+"/permtest/permissions/test", `{"roles":`+tc.roles+`}`, "application/json", "")
		expect(t, w, 200)
		response = struct {
			Operations []struct {
				Operation string   `json:"operation"`
				Result    string   `json:"result"`
				DependsOn []string `json:"depends_on"`
			} `json:"operations"`
		}{}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		deps := map[string][]string{}
		for _, op := range response.Operations {
			got[op.Operation], deps[op.Operation] = op.Result, op.DependsOn
		}
		if got["update"] != tc.update || got["create"] != tc.create || strings.Join(deps["update"], ",") != strings.Join(tc.deps, ",") {
			t.Fatalf("roles=%s results=%v deps=%v", tc.roles, got, deps)
		}
	}
	for _, invalid := range []string{`{"roles":[""]}`, `{"roles":["x","x"]}`, `{"roles":["` + strings.Repeat("x", 201) + `"]}`, `{"roles":[],"extra":true}`, `{"roles":[]} {}`} {
		expect(t, request(h, "POST", base+"/permtest/permissions/test", invalid, "application/json", ""), 400)
	}
	tooMany := `{"roles":[` + strings.TrimSuffix(strings.Repeat(`"r",`, 51), ",") + `]}`
	expect(t, request(h, "POST", base+"/permtest/permissions/test", tooMany, "application/json", ""), 400)
	expect(t, request(h, "POST", base+"/permtest/permissions/test", `{"roles":null}`, "application/json", ""), 400)
	expect(t, request(h, "POST", base+"/missing/permissions/test", `{"roles":[]}`, "application/json", ""), 404)
	expect(t, request(h, "GET", base+"/missing/permissions", "", "application/json", ""), 404)
}

func TestPermissionsOpenAPI(t *testing.T) {
	h, _ := handlers(t)
	w := request(h, "GET", "/openapi.json", "", "application/json", "")
	expect(t, w, 200)
	for _, path := range []string{"/_admin/v1/entities/{name}/permissions", "/_admin/v1/entities/{name}/permissions/test"} {
		if !strings.Contains(w.Body.String(), path) {
			t.Errorf("OpenAPI missing %s", path)
		}
	}
	if !strings.Contains(w.Body.String(), "include the read rule") || !strings.Contains(w.Body.String(), "depends_on lists the unresolved conditions") {
		t.Fatal("permissions test OpenAPI description does not explain record access")
	}
}

func TestPermissionsTestIncludesReadableRecordRequirement(t *testing.T) {
	h, _ := handlers(t)
	const base = "/_admin/v1/entities"
	body := `{"name":"readgate","schema":{"type":"object","properties":{"owner":{"type":"string"},"state":{"type":"string"}}},"trash":{},"rules":{"read":"owner = $auth.sub","update":"state = \"draft\"","delete":"public","restore":"public","create":"public"}}`
	expect(t, request(h, "POST", base, body, "application/json", ""), 201)
	w := request(h, "POST", base+"/readgate/permissions/test", `{"roles":[]}`, "application/json", "")
	expect(t, w, 200)
	var got struct {
		Operations []struct {
			Operation, Result string
			DependsOn         []string `json:"depends_on"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	results := map[string]string{}
	deps := map[string]string{}
	for _, op := range got.Operations {
		results[op.Operation] = op.Result
		deps[op.Operation] = strings.Join(op.DependsOn, ",")
	}
	for _, op := range []string{"update", "delete", "restore"} {
		if results[op] != "depends" || deps[op] != "record,subject" {
			t.Errorf("%s result=%s deps=%s", op, results[op], deps[op])
		}
	}
	if results["create"] != "yes" {
		t.Errorf("create result=%s, want yes", results["create"])
	}

	body = strings.Replace(body, `"read":"owner = $auth.sub"`, `"read":"public"`, 1)
	body = strings.Replace(body, `"name":"readgate"`, `"name":"publicgate"`, 1)
	expect(t, request(h, "POST", base, body, "application/json", ""), 201)
	w = request(h, "POST", base+"/publicgate/permissions/test", `{"roles":[]}`, "application/json", "")
	expect(t, w, 200)
	got = struct {
		Operations []struct {
			Operation, Result string
			DependsOn         []string `json:"depends_on"`
		} `json:"operations"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, op := range got.Operations {
		if op.Operation == "update" || op.Operation == "delete" || op.Operation == "restore" {
			want := "yes"
			if op.Operation == "update" {
				want = "depends"
			}
			if op.Result != want {
				t.Errorf("public read %s result=%s", op.Operation, op.Result)
			}
		}
	}
}
