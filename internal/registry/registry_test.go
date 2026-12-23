package registry

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/query"
)

func TestParseCases(t *testing.T) {
	cases := []struct {
		name, input string
		wantErr     bool
	}{
		{"valid", `{"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, false},
		{"bad entity", `{"name":"Items","schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"reserved entity", `{"name":"admin","schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"unknown key", `{"name":"items","nope":true,"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"rules unsupported", `{"name":"items","rules":{},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"relations unsupported", `{"name":"items","relations":{},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"tests unsupported", `{"name":"items","tests":[],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"files unsupported", `{"name":"items","files":{},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"webhooks unsupported", `{"name":"items","webhooks":[],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"trailing", `{"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"}}}} {}`, true},
		{"reserved field", `{"name":"items","schema":{"type":"object","properties":{"id":{"type":"string"}}}}`, true},
		{"duplicate index", `{"name":"items","indexes":["title","title"],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"missing index", `{"name":"items","indexes":["missing"],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"invalid default", `{"name":"items","defaults":{"title":2},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"auth default", `{"name":"items","defaults":{"title":"$auth.sub"},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"remote ref", `{"name":"items","schema":{"type":"object","properties":{"title":{"$ref":"https://x"}}}}`, true},
		{"schema type", `{"name":"items","schema":{"type":"string","properties":{"title":{"type":"string"}}}}`, true},
		{"bad field name", `{"name":"items","schema":{"type":"object","properties":{"Bad":{"type":"string"}}}}`, true},
		{"valid enum index", `{"name":"items","indexes":["state"],"schema":{"type":"object","properties":{"state":{"enum":["a","b"]}}}}`, false},
		{"non scalar index", `{"name":"items","indexes":["obj"],"schema":{"type":"object","properties":{"obj":{"type":"object"}}}}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.input))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestValidationAndHash(t *testing.T) {
	a := `{"name":"items","schema":{"type":"object","properties":{"obj":{"type":"object","properties":{"a/b":{"type":"string"}},"required":["a/b"],"additionalProperties":false}},"required":["obj"]}}`
	b := ` { "schema": { "required": ["obj"], "properties": {"obj": {"additionalProperties":false,"required":["a/b"],"properties":{"a/b":{"type":"string"}},"type":"object"}}, "type":"object" }, "name":"items" } `
	e, err := Parse([]byte(a))
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse([]byte(b))
	if err != nil {
		t.Fatal(err)
	}
	if e.Hash() != f.Hash() {
		t.Fatal("hash differs")
	}
	g, err := Parse([]byte(strings.Replace(a, `"a/b"`, `"other"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	if e.Hash() == g.Hash() {
		t.Fatal("hash unchanged")
	}
	for _, tc := range []struct {
		doc   map[string]any
		paths []string
	}{
		{map[string]any{}, []string{"/obj"}},
		{map[string]any{"obj": map[string]any{"extra": true}}, []string{"/obj/a~1b", "/obj/extra"}},
		{map[string]any{"obj": map[string]any{"a/b": 2}}, []string{"/obj/a~1b"}},
	} {
		got := e.Validate(tc.doc)
		if len(got) != len(tc.paths) {
			t.Fatalf("violations: %#v", got)
		}
		for i, p := range tc.paths {
			if got[i].Path != p {
				t.Fatalf("violations: %#v", got)
			}
		}
	}
}

func TestAdditionalRegistryCases(t *testing.T) {
	for _, ref := range []string{"$dynamicRef", "$recursiveRef"} {
		_, err := Parse([]byte(`{"name":"items","schema":{"type":"object","properties":{"x":{"` + ref + `":"https://example.com/schema"}}}}`))
		if err == nil {
			t.Fatal(ref)
		}
	}
	e, err := Parse([]byte(`{"name":"items","defaults":{"title":"default"},"indexes":["num","nullable"],"schema":{"type":"object","properties":{"title":{"type":"string"},"locked":{"type":"string","readOnly":true},"num":{"enum":[1,2]},"nullable":{"type":["string","null"]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, v := e.PrepareCreate(map[string]any{"locked": "x"}); len(v) == 0 {
		t.Fatal("readOnly accepted")
	}
	doc, v := e.PrepareCreate(nil)
	if len(v) != 0 || doc["title"] != "default" {
		t.Fatalf("default: %v %v", doc, v)
	}
	if len(e.CheckPatch(map[string]any{"locked": nil})) == 0 {
		t.Fatal("null patch accepted")
	}
	if _, err := Parse([]byte(strings.Repeat(" ", 256<<10+1))); err == nil {
		t.Fatal("size accepted")
	}
	if _, err := Parse([]byte(`{"name":"items","schema":{"type":"object","properties":{"x":` + strings.Repeat(`{"x":`, 33) + `{}` + strings.Repeat(`}`, 33) + `}}}`)); err == nil {
		t.Fatal("depth accepted")
	}
}

func TestFilterIntegration(t *testing.T) {
	for _, unindexed := range []bool{false, true} {
		flag := "false"
		if unindexed {
			flag = "true"
		}
		e, err := Parse([]byte(`{"name":"items","query":{"unindexed":` + flag + `},"indexes":["indexed"],"schema":{"type":"object","properties":{"indexed":{"type":"string"},"plain":{"type":"string"}}}}`))
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			field string
			valid bool
		}{{"indexed", true}, {"plain", unindexed}, {"unknown", false}} {
			f, err := query.ParseFilter([]byte(`{"field":"` + tc.field + `","op":"eq","value":"x"}`))
			if err != nil {
				t.Fatal(err)
			}
			if (f.Validate(e) == nil) != tc.valid {
				t.Fatalf("field %s unindexed %v", tc.field, unindexed)
			}
		}
	}
}

func TestUnsafeSchemaRejected(t *testing.T) {
	for _, schema := range []string{
		`{"type":"object","properties":{"a":{"$ref":"#/$defs/locked"}},"$defs":{"locked":{"type":"string","readOnly":true}}}`,
		`{"type":"object","properties":{"a":{"allOf":[{"readOnly":true}]}}}`,
		`{"type":"object","properties":{"a":{"type":"object","properties":{"x":{"readOnly":true}}}}}`,
		`{"type":"object","properties":{"invalid_since":{"type":"integer"}}}`,
		`{"type":"object","properties":{"tenant_id":{"type":"string"}}}`,
		`{"type":"object","properties":{"a":{"$ref":"#"}}}`,
	} {
		if _, err := Parse([]byte(`{"name":"items","schema":` + schema + `}`)); err == nil {
			t.Errorf("accepted %s", schema)
		}
	}
}
func TestExpandedSchemaLimit(t *testing.T) {
	defs := []string{`"a0":{"type":"string"}`}
	for i := 1; i < 20; i++ {
		ref := fmt.Sprintf(`{"$ref":"#/$defs/a%d"}`, i-1)
		defs = append(defs, fmt.Sprintf(`"a%d":{"allOf":[%s,%s]}`, i, ref, ref))
	}
	raw := `{"name":"items","schema":{"type":"object","properties":{"a":{"$ref":"#/$defs/a19"}},"$defs":{` + strings.Join(defs, ",") + `}}}`
	if _, err := Parse([]byte(raw)); err == nil || !strings.Contains(err.Error(), "complexity") {
		t.Fatalf("expected complexity rejection: %v", err)
	}
}
