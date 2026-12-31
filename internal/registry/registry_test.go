package registry

import (
	"encoding/json"
	"os"

	"fmt"
	"reflect"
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
		{"duplicate top level key", `{"name":"items","name":"other","schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"duplicate nested key", `{"name":"items","schema":{"type":"object","properties":{"title":{"type":"string","type":"number"}}}}`, true},
		{"duplicate keys in array object", `{"name":"items","tests":[{"as":null,"record":{"title":"ok","title":"bad"},"expect":{"read":true}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"unknown rule", `{"name":"items","rules":{"nope":"public"},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"non string rule", `{"name":"items","rules":{"read":true},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"unknown relation key", `{"name":"items","relations":{"title":{"entity":"users","kind":"one","extra":true}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"relation field missing", `{"name":"items","relations":{"missing":{"entity":"users","kind":"one"}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"relation one wrong type", `{"name":"items","relations":{"title":{"entity":"users","kind":"one"}},"schema":{"type":"object","properties":{"title":{"type":"number"}}}}`, true},
		{"relation many wrong type", `{"name":"items","relations":{"tags":{"entity":"users","kind":"many"}},"schema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"number"}}}}}`, true},
		{"relation bad kind", `{"name":"items","relations":{"title":{"entity":"users","kind":"other"}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"relation bad delete", `{"name":"items","relations":{"title":{"entity":"users","kind":"one","onDelete":"setNull"}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"many cascade", `{"name":"items","relations":{"tags":{"entity":"users","kind":"many","onDelete":"cascade"}},"schema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string"}}}}}`, true},
		{"nullable relation", `{"name":"items","relations":{"owner":{"entity":"items","kind":"one"}},"schema":{"type":"object","properties":{"owner":{"type":["string","null"]}}}}`, false},
		{"many relation", `{"name":"items","relations":{"owners":{"entity":"items","kind":"many"}},"schema":{"type":"object","properties":{"owners":{"type":"array","items":{"type":"string"}}}}}`, false},
		{"valid tests", `{"name":"items","tests":[{"as":null,"record":{"title":"ok"},"expect":{"read":true}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, false},
		{"related requires one relation", `{"name":"items","relations":{"project_id":{"entity":"projects","kind":"many"}},"tests":[{"as":null,"record":{"project_id":[]},"related":{"project_id":{"members":["anna"]}},"expect":{"read":true}}],"schema":{"type":"object","properties":{"project_id":{"type":"array","items":{"type":"string"}}}}}`, true},
		{"unknown test field", `{"name":"items","tests":[{"as":null,"record":{"title":"ok"},"expect":{"read":true},"nope":true}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"unknown identity field", `{"name":"items","tests":[{"as":{"sub":"a","nope":true},"record":{"title":"ok"},"expect":{"read":true}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"unknown expect operation", `{"name":"items","tests":[{"as":null,"record":{"title":"ok"},"expect":{"nope":true}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"empty expect", `{"name":"items","tests":[{"as":null,"record":{"title":"ok"},"expect":{}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"missing subject", `{"name":"items","tests":[{"as":{"roles":[]},"record":{"title":"ok"},"expect":{"read":true}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"invalid test record", `{"name":"items","tests":[{"as":null,"record":{"title":3},"expect":{"read":true}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"invalid updated record accepted for rule test", `{"name":"items","tests":[{"as":null,"record":{"title":"ok"},"changes":{"title":3},"expect":{"update":true}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, false},
		{"too many tests", `{"name":"items","tests":[` + strings.Repeat(`{"as":null,"record":{"title":"ok"},"expect":{"read":true}},`, 50) + `{"as":null,"record":{"title":"ok"},"expect":{"read":true}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"valid files", `{"name":"items","files":{"attachments":{"multiple":true,"maxSize":"100MB","types":["application/pdf","image/*"]}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, false},
		{"files default size", `{"name":"items","files":{"attachment":{}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, false},
		{"files invalid name", `{"name":"items","files":{"Bad":{}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"files reserved name", `{"name":"items","files":{"id":{}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"files conflicts with property", `{"name":"items","files":{"title":{}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"files conflicts with relation", `{"name":"items","files":{"owner":{}},"relations":{"owner":{"entity":"users","kind":"one"}},"schema":{"type":"object","properties":{"owner":{"type":"string"}}}}`, true},
		{"too many file fields", `{"name":"items","files":{"a":{},"b":{},"c":{},"d":{},"e":{},"f":{},"g":{},"h":{},"i":{},"j":{},"k":{}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"files null", `{"name":"items","files":null,"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"file field null", `{"name":"items","files":{"attachment":null},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"unknown file field option", `{"name":"items","files":{"attachment":{"other":true}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"null file field option", `{"name":"items","files":{"attachment":{"multiple":null}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"invalid file size", `{"name":"items","files":{"attachment":{"maxSize":"1mb"}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"zero file size", `{"name":"items","files":{"attachment":{"maxSize":"0MB"}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"overflow file size", `{"name":"items","files":{"attachment":{"maxSize":"8589934592GB"}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"invalid MIME type", `{"name":"items","files":{"attachment":{"types":["Image/*"]}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"too many MIME types", `{"name":"items","files":{"attachment":{"types":[` + strings.TrimSuffix(strings.Repeat(`"image/png",`, 20), ",") + `,"image/jpeg"]}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"webhooks empty array", `{"name":"items","webhooks":[],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, false},
		{"trailing", `{"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"}}}} {}`, true},
		{"reserved field", `{"name":"items","schema":{"type":"object","properties":{"id":{"type":"string"}}}}`, true},
		{"duplicate index", `{"name":"items","indexes":["title","title"],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"missing index", `{"name":"items","indexes":["missing"],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"invalid default", `{"name":"items","defaults":{"title":2},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"invalid nested default", `{"name":"items","defaults":{"profile.name":2},"schema":{"type":"object","properties":{"profile":{"type":"object","properties":{"name":{"type":"string"}}}}}}`, true},
		{"auth default", `{"name":"items","defaults":{"title":"$auth.sub"},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, false},
		{"bad auth default", `{"name":"items","defaults":{"title":"$auth.roles"},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`, true},
		{"auth default wrong type", `{"name":"items","defaults":{"title":"$auth.sub"},"schema":{"type":"object","properties":{"title":{"type":"number"}}}}`, true},
		{"remote ref", `{"name":"items","schema":{"type":"object","properties":{"title":{"$ref":"https://x"}}}}`, true},
		{"schema type", `{"name":"items","schema":{"type":"string","properties":{"title":{"type":"string"}}}}`, true},
		{"bad field name", `{"name":"items","schema":{"type":"object","properties":{"Bad":{"type":"string"}}}}`, true},
		{"valid enum index", `{"name":"items","indexes":["state"],"schema":{"type":"object","properties":{"state":{"enum":["a","b"]}}}}`, false},
		{"mixed enum index without type", `{"name":"items","indexes":["state"],"schema":{"type":"object","properties":{"state":{"enum":["a",1]}}}}`, true},
		{"mixed enum unique with type", `{"name":"items","unique":[["state"]],"schema":{"type":"object","properties":{"state":{"type":"string","enum":["a",1]}}}}`, true},
		{"mixed enum unique without type", `{"name":"items","unique":[["state"]],"schema":{"type":"object","properties":{"state":{"enum":["a",true]}}}}`, true},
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

func TestDisplayValidation(t *testing.T) {
	base := `"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"},"state":{"type":"string"},"count":{"type":"number"},"owner":{"type":"string"}}},"relations":{"owner":{"entity":"users","kind":"one"}}`
	cases := []struct {
		name, display string
		wantErr       bool
	}{
		{"label omitted", `{"title":"title"}`, false},
		{"empty object", `{}`, true},
		{"null display", `null`, true},
		{"valid", `{"label":"Tasks","title":"title","columns":["title","owner"],"order":["state","title"]}`, false},
		{"empty label", `{"label":""}`, true},
		{"control label", `{"label":"a\nb"}`, true},
		{"long label", `{"label":"` + strings.Repeat("x", 101) + `"}`, true},
		{"unknown member", `{"label":"Tasks","other":true}`, true},
		{"unknown field", `{"label":"Tasks","columns":["missing"]}`, true},
		{"nested field is not top level", `{"label":"Tasks","columns":["profile.name"]}`, true},
		{"non string title", `{"label":"Tasks","title":"count"}`, true},
		{"duplicate column", `{"label":"Tasks","columns":["title","title"]}`, true},
		{"too many columns", `{"label":"Tasks","columns":["` + strings.Repeat("title,", 10) + `title"]}`, true},
		{"secret field", `{"label":"Tasks","columns":["token"]}`, true},
		{"file field", `{"label":"Tasks","columns":["attachment"]}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prefix := base
			if tc.name == "secret field" {
				prefix = `"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"}}},"secrets":{"token":{}}`
			}
			if tc.name == "file field" {
				prefix = `"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"}}},"files":{"attachment":{}}`
			}
			_, err := Parse([]byte("{" + prefix + `,"display":` + tc.display + `}`))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestWebhooks(t *testing.T) {
	base := `"name":"items","indexes":["remind_at"],"schema":{"type":"object","properties":{"remind_at":{"type":"string","format":"date-time"},"sent":{"type":"boolean"},"title":{"type":"string"}}}`
	cases := []struct {
		name, webhook string
		wantErr       bool
	}{
		{"event webhook", `{"name":"audit","events":["create","update","delete"],"url":"https://hooks.example/a","secretEnv":"ORDERS_HOOK_SECRET"}`, false},
		{"schedule webhook", `{"name":"remind","schedule":{"field":"remind_at","filter":"sent = false"},"url":"https://hooks.example/a","secretEnv":"ORDERS_HOOK_SECRET"}`, false},
		{"missing name", `{"events":["create"],"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"invalid name", `{"name":"Bad","events":["create"],"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"duplicate names", `{"name":"audit","events":["create"],"url":"https://hooks.example","secretEnv":"HOOK"},{"name":"audit","events":["delete"],"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"both forms", `{"name":"audit","events":["create"],"schedule":{"field":"remind_at"},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"neither form", `{"name":"audit","url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"empty events", `{"name":"audit","events":[],"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"duplicate event", `{"name":"audit","events":["create","create"],"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"unsupported event", `{"name":"audit","events":["restore"],"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"reserved scheduled name", `{"name":"create","schedule":{"field":"remind_at"},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"relative URL", `{"name":"audit","events":["create"],"url":"/hook","secretEnv":"HOOK"}`, true},
		{"URL userinfo", `{"name":"audit","events":["create"],"url":"https://user@hooks.example","secretEnv":"HOOK"}`, true},
		{"URL fragment", `{"name":"audit","events":["create"],"url":"https://hooks.example/#","secretEnv":"HOOK"}`, true},
		{"URL scheme", `{"name":"audit","events":["create"],"url":"ftp://hooks.example","secretEnv":"HOOK"}`, true},
		{"secret reserved", `{"name":"audit","events":["create"],"url":"https://hooks.example","secretEnv":"ENTITYBASE_SECRET"}`, true},
		{"secret webhook reserved prefix", `{"name":"audit","events":["create"],"url":"https://hooks.example","secretEnv":"ENTITYBASE_WEBHOOK_SECRET"}`, false},
		{"unknown webhook key", `{"name":"audit","events":["create"],"url":"https://hooks.example","secretEnv":"HOOK","extra":true}`, true},
		{"null webhook value", `{"name":"audit","events":null,"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"unknown schedule key", `{"name":"remind","schedule":{"field":"remind_at","other":1},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"filter auth rejected", `{"name":"remind","schedule":{"field":"remind_at","filter":"sent = $auth.sub"},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"filter old rejected", `{"name":"remind","schedule":{"field":"remind_at","filter":"sent = $old.sent"},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"filter relation rejected", `{"name":"remind","schedule":{"field":"remind_at","filter":"sent = owner.name"},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"filter unknown field rejected", `{"name":"remind","schedule":{"field":"remind_at","filter":"missing = true"},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"empty filter rejected", `{"name":"remind","schedule":{"field":"remind_at","filter":""},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"not date-time", `{"name":"remind","schedule":{"field":"title"},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
		{"not indexed", `{"name":"remind","schedule":{"field":"sent"},"url":"https://hooks.example","secretEnv":"HOOK"}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := `{"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"}}},"webhooks":[` + tc.webhook + `]}`
			if tc.name == "duplicate names" {
				input = `{"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"}}},"webhooks":[` + tc.webhook + `]}`
			}
			if strings.Contains(tc.webhook, "remind_at") || tc.name == "not indexed" || tc.name == "not date-time" {
				input = "{" + base + `,"webhooks":[` + tc.webhook + `]}`
			}
			_, err := Parse([]byte(input))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%t", err, tc.wantErr)
			}
		})
	}
	e, err := Parse([]byte("{" + base + `,"webhooks":[{"name":"remind","schedule":{"field":"remind_at","filter":"sent = false"},"url":"https://hooks.example/a","secretEnv":"HOOK"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if e.Webhooks[0].FilterAST == nil || e.Webhooks[0].FilterAST.Left.Name != "sent" {
		t.Fatalf("filter AST not compiled: %#v", e.Webhooks[0].FilterAST)
	}
}

func TestScheduledWebhookFilterRejectsFieldsUnavailableToSQLCompiler(t *testing.T) {
	definition := `{"name":"items","schema":{"type":"object","properties":{"when":{"type":"string","format":"date-time"},"items":{"type":["array","null"],"items":{"type":"object","properties":{"label":{"type":"string"}}}}}},"indexes":["when"],"webhooks":[{"name":"remind","schedule":{"field":"when","filter":"items = null"},"url":"https://example.test/hook","secretEnv":"HOOK"}]}`
	if _, err := Parse([]byte(definition)); err == nil || !strings.Contains(err.Error(), "filter may reference only declared record fields") {
		t.Fatalf("expected unavailable compiler field rejection, got %v", err)
	}
}

func TestUniqueNumbersStayWithinExactIntegerRange(t *testing.T) {
	e, err := Parse([]byte(`{"name":"items","unique":[["n"]],"schema":{"type":"object","properties":{"n":{"type":"number"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value string
		valid bool
	}{{"9007199254740991", true}, {"9007199254740993", false}, {"9007199254740993.0", false}, {"-9007199254740993", false}} {
		var value any
		dec := json.NewDecoder(strings.NewReader(tc.value))
		dec.UseNumber()
		if err := dec.Decode(&value); err != nil {
			t.Fatal(err)
		}
		got := e.Validate(map[string]any{"n": value})
		if (len(got) == 0) != tc.valid {
			t.Errorf("%s: violations=%v", tc.value, got)
		}
	}
}

func TestFileMaxSizeBytes(t *testing.T) {
	e, err := Parse([]byte(`{"name":"items","files":{"attachment":{"maxSize":"100MB"},"other":{}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Files["attachment"].MaxSizeBytes; got != 100<<20 {
		t.Fatalf("MaxSizeBytes = %d, want %d", got, 100<<20)
	}
	if got := e.Files["other"].MaxSizeBytes; got != 0 {
		t.Fatalf("unset MaxSizeBytes = %d, want 0 (global limit)", got)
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
	if _, v := e.PrepareCreate(map[string]any{"locked": "x"}, "", ""); len(v) == 0 {
		t.Fatal("readOnly accepted")
	}
	doc, v := e.PrepareCreate(nil, "", "")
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

func TestArrayContainsFilterIntegration(t *testing.T) {
	for _, unindexed := range []bool{false, true} {
		flag := "false"
		if unindexed {
			flag = "true"
		}
		e, err := Parse([]byte(`{"name":"items","query":{"unindexed":` + flag + `},"schema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string"}},"scores":{"type":"array","items":{"type":"integer"}},"objects":{"type":"array","items":{"type":"object"}},"name":{"type":"string"}}}}`))
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			field, op, value string
			valid            bool
		}{
			{"tags", "contains", `"blue"`, unindexed}, {"scores", "contains", "2", unindexed}, {"tags", "eq", `"blue"`, false}, {"tags", "contains", "2", false}, {"tags", "contains", "null", false}, {"objects", "contains", `"x"`, false}, {"name", "contains", `"x"`, false},
		} {
			f, err := query.ParseFilter([]byte(`{"field":"` + tc.field + `","op":"` + tc.op + `","value":` + tc.value + `}`))
			if err != nil {
				t.Fatal(err)
			}
			if (f.Validate(e) == nil) != tc.valid {
				t.Errorf("unindexed=%v filter=%s", unindexed, tc.field)
			}
		}
	}
}

func TestNestedFieldIntegration(t *testing.T) {
	raw := []byte(`{"name":"items","indexes":["address.city","address.geo.lat"],"unique":[["address.city"]],"rules":{"update":"address.city = $old.address.city"},"schema":{"type":"object","properties":{"address":{"type":"object","properties":{"city":{"type":"string"},"geo":{"type":"object","properties":{"lat":{"type":"number"}}}}}}}}`)
	e, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if k, allowed, declared := e.ResolveField("address.city"); k != "string" || !allowed || !declared {
		t.Fatalf("resolve: %s %v %v", k, allowed, declared)
	}
	if _, _, declared := e.ResolveField("address.nope"); declared {
		t.Fatal("unknown nested field declared")
	}
	for _, bad := range []string{"address..city", "address.city.extra.more.too_much"} {
		input := strings.Replace(string(raw), "address.city", bad, 1)
		if _, err := Parse([]byte(input)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestUnsafeSchemaRejected(t *testing.T) {
	for _, schema := range []string{
		`{"type":"object","properties":{"a":{"$ref":"#/$defs/locked"}},"$defs":{"locked":{"type":"string","readOnly":true}}}`,
		`{"type":"object","properties":{"a":{"allOf":[{"readOnly":true}]}}}`,
		`{"type":"object","properties":{"invalid_since":{"type":"integer"}}}`,
		`{"type":"object","properties":{"tenant_id":{"type":"string"}}}`,
		`{"type":"object","properties":{"a":{"$ref":"#"}}}`,
	} {
		if _, err := Parse([]byte(`{"name":"items","schema":` + schema + `}`)); err == nil {
			t.Errorf("accepted %s", schema)
		}
	}
}

func TestRules(t *testing.T) {
	baseSchema := `"schema":{"type":"object","properties":{"owner":{"type":"string"},"status":{"type":"string"},"members":{"type":"array","items":{"type":"string"}},"meta":{"type":"object"}}}`
	cases := []struct {
		name, rules string
		valid       bool
	}{
		{"public and null", `"rules":{"read":"public","create":null}`, true},
		{"scalar refs", `"rules":{"read":"owner = $auth.sub","update":"$old.status = status"}`, true},
		{"array contains", `"rules":{"read":"members contains $auth.sub"}`, true},
		{"unknown field", `"rules":{"read":"missing = $auth.sub"}`, false},
		{"object field", `"rules":{"read":"meta = null"}`, false},
		{"array comparison", `"rules":{"read":"members = null"}`, false},
		{"contains scalar", `"rules":{"read":"owner contains \"x\""}`, false},
		{"old outside update", `"rules":{"read":"$old.status = \"draft\""}`, false},
		{"invalid syntax", `"rules":{"read":"nonsense"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, err := Parse([]byte(`{"name":"items",` + tc.rules + `,` + baseSchema + `}`))
			if (err == nil) != tc.valid {
				t.Fatalf("err=%v valid=%v", err, tc.valid)
			}
			if !tc.valid {
				return
			}
			if tc.name == "public and null" {
				if r, public, allowed := e.Rule("read"); r != nil || !public || !allowed {
					t.Fatalf("Rule(read)=%v %v %v", r, public, allowed)
				}
			}
			if tc.name == "scalar refs" {
				if r, public, allowed := e.Rule("update"); r == nil || public || !allowed {
					t.Fatalf("Rule(update)=%v %v %v", r, public, allowed)
				}
			}
		})
	}
}

func TestAuthDefaults(t *testing.T) {
	e, err := Parse([]byte(`{"name":"items","defaults":{"owner":"$auth.sub","tenant":"$auth.tenant","fallback":"x"},"schema":{"type":"object","properties":{"owner":{"type":"string"},"tenant":{"type":"string"},"fallback":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	doc, violations := e.PrepareCreate(map[string]any{"fallback": "client"}, "alice", "t1")
	if len(violations) != 0 || doc["owner"] != "alice" || doc["tenant"] != "t1" || doc["fallback"] != "client" {
		t.Fatalf("doc=%v violations=%v", doc, violations)
	}
	if doc, violations = e.PrepareCreate(map[string]any{"owner": "spoof"}, "alice", "t1"); doc != nil || len(violations) == 0 {
		t.Fatalf("client auth value accepted: %v %v", doc, violations)
	}
	doc, violations = e.PrepareCreate(nil, "", "")
	if len(violations) != 0 || doc["owner"] != nil || doc["tenant"] != nil {
		t.Fatalf("empty auth claims set: %v %v", doc, violations)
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

func TestValidateRejectsOutOfRangeNumbersAtAnyDepth(t *testing.T) {
	entity, err := Parse([]byte(`{"name":"items","schema":{"type":"object","properties":{"value":{},"nested":{}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, number := range []json.Number{"9223372036854775808", "-9223372036854775808", "9.223372036854775808e18", "1e1000"} {
		doc := map[string]any{"nested": []any{map[string]any{"value": number}}}
		violations := entity.Validate(doc)
		if len(violations) != 1 || violations[0].Path != "/nested/0/value" {
			t.Fatalf("%s: %+v", number, violations)
		}
	}
	for _, number := range []json.Number{"9223372036854775807", "-9223372036854775807", "1e-1000"} {
		if violations := entity.Validate(map[string]any{"value": number}); len(violations) != 0 {
			t.Fatalf("%s: %+v", number, violations)
		}
	}
}

func TestNestedReadOnlyCreateAndPatch(t *testing.T) {
	e, err := Parse([]byte(`{"name":"items","schema":{"type":"object","properties":{"profile":{"type":"object","properties":{"owner":{"type":"string","readOnly":true}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	_, violations := e.PrepareCreateInput(map[string]any{"profile": map[string]any{"owner": "x"}}, "", "")
	if len(violations) != 1 || violations[0].Path != "/profile/owner" || violations[0].Message != "field is read-only" {
		t.Fatalf("create violations: %+v", violations)
	}
	for _, patch := range []map[string]any{
		{"profile": map[string]any{"owner": "x"}}, {"profile": nil}, {"profile": "x"},
	} {
		v := e.CheckPatch(patch)
		if len(v) != 1 || v[0].Path != "/profile/owner" || v[0].Message != "field is read-only" {
			t.Errorf("patch %#v violations: %+v", patch, v)
		}
	}
}

func TestCheckPatchDocumentReadOnlyNumberSpelling(t *testing.T) {
	e, err := Parse([]byte(`{"name":"lockednumber","schema":{"type":"object","properties":{"value":{"type":"number","readOnly":true}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]any{"value": json.Number("9007199254740993")}
	for _, value := range []string{"9007199254740993", "9007199254740993.0"} {
		got := e.CheckPatchDocument(before, map[string]any{"value": json.Number(value)})
		if value == "9007199254740993" && len(got) != 0 {
			t.Fatalf("identical read-only value rejected: %#v", got)
		}
		if value != "9007199254740993" && len(got) == 0 {
			t.Fatal("different number spelling accepted")
		}
	}
}

func TestNestedDefaultsAndAuthDefaults(t *testing.T) {
	e, err := Parse([]byte(`{"name":"items","defaults":{"profile.name":"default","profile.owner":"$auth.sub","profile.tenant":"$auth.tenant"},"schema":{"type":"object","properties":{"profile":{"type":"object","properties":{"name":{"type":"string"},"owner":{"type":"string"},"tenant":{"type":"string"}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	doc, violations := e.PrepareCreateInput(map[string]any{"profile": map[string]any{"name": "client", "owner": "spoof", "tenant": "spoof"}}, "alice", "t1")
	if len(violations) != 2 {
		t.Fatalf("violations=%+v doc=%#v", violations, doc)
	}
	profile := doc["profile"].(map[string]any)
	if profile["name"] != "client" || profile["owner"] != "alice" || profile["tenant"] != "t1" {
		t.Fatalf("doc=%#v", doc)
	}
	doc, violations = e.PrepareCreateInput(nil, "alice", "t1")
	if len(violations) != 0 || doc["profile"].(map[string]any)["name"] != "default" {
		t.Fatalf("defaults doc=%#v violations=%+v", doc, violations)
	}
	if _, exists := e.Defaults["profile"]; exists {
		t.Fatal("shared defaults mutated")
	}
}

func TestNestedUniqueNumericLimit(t *testing.T) {
	e, err := Parse([]byte(`{"name":"items","unique":[["stats.count"]],"schema":{"type":"object","properties":{"stats":{"type":"object","properties":{"count":{"type":"integer"}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	violations := e.Validate(map[string]any{"stats": map[string]any{"count": json.Number("9007199254740993")}})
	if len(violations) != 1 || violations[0].Path != "/stats/count" {
		t.Fatalf("violations=%+v", violations)
	}
}

func TestNullableObjectRegistersNestedFields(t *testing.T) {
	e, err := Parse([]byte(`{"name":"items","indexes":["profile.name"],"unique":[["profile.name"]],"rules":{"read":"profile.name = \"x\""},"schema":{"type":"object","properties":{"profile":{"type":["object","null"],"properties":{"name":{"type":"string"}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if k, allowed, declared := e.ResolveField("profile.name"); k != "string" || !allowed || !declared {
		t.Fatalf("resolve: %s %v %v", k, allowed, declared)
	}
	if got := e.Validate(map[string]any{"profile": nil}); len(got) != 0 {
		t.Fatalf("null optional parent: %+v", got)
	}
}

func TestReadOnlyRejectedWhereNotEnforced(t *testing.T) {
	for name, schema := range map[string]string{
		"items":         `{"type":"object","properties":{"tags":{"type":"array","items":{"type":"object","properties":{"a":{"type":"string","readOnly":true}}}}}}}`,
		"allOf":         `{"type":"object","allOf":[{"properties":{"a":{"type":"string","readOnly":true}}}]}`,
		"defs":          `{"type":"object","$defs":{"x":{"properties":{"a":{"readOnly":true}}}}}`,
		"untyped owner": `{"type":"object","properties":{"p":{"properties":{"a":{"type":"string","readOnly":true}}}}}`,
	} {
		if _, err := Parse([]byte(`{"name":"notes","schema":` + schema + `}`)); err == nil {
			t.Errorf("%s: readOnly accepted", name)
		}
	}
}

func TestInvalidSchemaErrorHidesWorkingDirectory(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	_, err = Parse([]byte(`{"name":"notes","schema":{"type":"object","properties":{"title":{"type":"string","maxLength":0.5}}}}`))
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "file:") {
		t.Fatalf("error shows a server path: %v", err)
	}
	if !strings.Contains(err.Error(), "maxLength") {
		t.Fatalf("error does not name the problem: %v", err)
	}
}

func TestLocalSchemaReference(t *testing.T) {
	e, err := Parse([]byte(`{"name":"notes","schema":{"type":"object","$defs":{"code":{"type":"string","maxLength":2}},"properties":{"title":{"type":"string"},"code":{"$ref":"#/$defs/code"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if v := e.Validate(map[string]any{"code": "abc"}); len(v) != 1 {
		t.Fatalf("violations = %v", v)
	}
	if v := e.Validate(map[string]any{"code": "ab"}); len(v) != 0 {
		t.Fatalf("violations = %v", v)
	}
}

// A create without the assigned fields must never be refused for them, and a
// create with any one of them must be.
func TestAssignedFieldsMatchCreateChecks(t *testing.T) {
	e, err := Parse([]byte(`{"name":"notes","schema":{"type":"object","properties":{
		"title":{"type":"string"},"owner":{"type":"string"},"tenant":{"type":"string","readOnly":true},
		"code":{"type":"string","readOnly":true},"state":{"type":"string"},
		"meta":{"type":"object","properties":{"source":{"type":"string","readOnly":true},"note":{"type":"string"}}}}},
		"defaults":{"owner":"$auth.sub","tenant":"$auth.tenant","state":"new"},"rules":{"read":"public"}}`))
	if err != nil {
		t.Fatal(err)
	}
	got := e.AssignedFields()
	if want := []string{"code", "meta.source", "owner", "tenant"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("assigned=%v, want %v", got, want)
	}
	if _, violations := e.PrepareCreateInput(map[string]any{"title": "a", "state": "b", "meta": map[string]any{"note": "c"}}, "me", "t"); len(violations) != 0 {
		t.Fatalf("free fields refused: %v", violations)
	}
	for _, path := range got {
		input := map[string]any{}
		setPath(input, path, "x")
		if _, violations := e.PrepareCreateInput(input, "me", "t"); len(violations) != 1 {
			t.Errorf("%s: violations=%v", path, violations)
		}
	}
}
