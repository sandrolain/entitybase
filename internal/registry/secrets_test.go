package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestSecretsDefinition(t *testing.T) {
	base := `"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"}}}`
	for _, tc := range []struct {
		name string
		body string
		bad  bool
	}{
		{"valid", `"secrets":{"password":{},"token":{"maxSize":"32KB"}},"rules":{"reveal":"title = $auth.sub"}`, false},
		{"null", `"secrets":null`, true},
		{"invalid field", `"secrets":{"Bad":{}}`, true},
		{"reserved field", `"secrets":{"id":{}}`, true},
		{"property conflict", `"secrets":{"title":{}}`, true},
		{"relation conflict", `"secrets":{"owner":{}},"relations":{"owner":{"entity":"users","kind":"one"}}`, true},
		{"file conflict", `"secrets":{"attachment":{}},"files":{"attachment":{}}`, true},
		{"too large", `"secrets":{"password":{"maxSize":"65KB"}}`, true},
		{"unknown option", `"secrets":{"password":{"other":true}}`, true},
		{"null option", `"secrets":{"password":{"maxSize":null}}`, true},
		{"client", `"secrets":{"password":{"mode":"client","recovery":"hpke:0000000000000000000000000000000a"}}`, false},
		{"client without recovery", `"secrets":{"password":{"mode":"client"}}`, true},
		{"server with recovery", `"secrets":{"password":{"recovery":"hpke:0000000000000000000000000000000a"}}`, true},
		{"unknown mode", `"secrets":{"password":{"mode":"both"}}`, true},
		{"wrong recovery", `"secrets":{"password":{"mode":"client","recovery":"hpke:12"}}`, true},
		{"reveal without secrets", `"rules":{"reveal":"true"}`, true},
		{"reveal with empty secrets", `"secrets":{},"rules":{"reveal":"title = $auth.sub"}`, true},
		{"public reveal", `"secrets":{"password":{}},"rules":{"reveal":"public"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte("{" + base + "," + tc.body + "}"))
			if (err != nil) != tc.bad {
				t.Fatalf("err=%v want error=%v", err, tc.bad)
			}
		})
	}
	e, err := Parse([]byte("{" + base + `,"secrets":{"password":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if e.Secrets["password"].MaxSizeBytes != 64<<10 || e.Secrets["password"].MaxSize != "64KB" {
		t.Fatalf("unexpected default size: %+v", e.Secrets["password"])
	}
}

func TestSecretDataRejected(t *testing.T) {
	e, err := Parse([]byte(`{"name":"items","secrets":{"password":{}},"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	violations := e.Validate(map[string]any{"password": "never expose this", "title": 2})
	if len(violations) != 1 || violations[0].Path != "/password" || violations[0].Message != "secret field is not allowed in data" || strings.Contains(violations[0].Message, "never expose") {
		t.Fatalf("unexpected violations: %#v", violations)
	}
	if got := e.CheckPatch(map[string]any{"password": "secret"}); len(got) != 1 || got[0].Path != "/password" {
		t.Fatalf("unexpected patch violations: %#v", got)
	}
	if _, violations := e.PrepareCreate(map[string]any{"password": "secret"}, "", ""); len(violations) != 1 || violations[0].Path != "/password" {
		t.Fatalf("unexpected create violations: %#v", violations)
	}
	for _, testField := range []string{`"record":{"password":"secret"}`, `"record":{},"changes":{"password":"secret"}`} {
		definition := `{"name":"items","secrets":{"password":{}},"tests":[{"as":{"sub":"a"},` + testField + `,"expect":{"read":true}}],"schema":{"type":"object","properties":{"title":{"type":"string"}}}}`
		if _, err := Parse([]byte(definition)); err == nil {
			t.Fatalf("expected test %s to be rejected", testField)
		}
	}
}

func TestSecretDefinitionHashUnchanged(t *testing.T) {
	definition := `{"name":"items","schema":{"type":"object","properties":{"title":{"type":"string"}}}}`
	e, err := Parse([]byte(definition))
	if err != nil {
		t.Fatal(err)
	}
	var canonicalValue any
	if err := json.Unmarshal([]byte(definition), &canonicalValue); err != nil {
		t.Fatal(err)
	}
	canonical, err := json.Marshal(canonicalValue)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(canonical)
	if e.Hash() != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash changed: %q", e.Hash())
	}
}

func TestRevealRuleValidatesRelatedTarget(t *testing.T) {
	source, err := Parse([]byte(`{"name":"orders","secrets":{"credential":{}},"relations":{"project_id":{"entity":"projects","kind":"one"}},"rules":{"reveal":"project_id.owner = $auth.sub"},"schema":{"type":"object","properties":{"project_id":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	target, err := Parse([]byte(`{"name":"projects","schema":{"type":"object","properties":{"owner":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := source.ValidateRuleTargets(func(name string) *Entity {
		if name == target.Name {
			return target
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
