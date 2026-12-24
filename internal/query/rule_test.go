package query

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseRule(t *testing.T) {
	tests := []struct {
		name string
		in   string
		ok   bool
	}{
		{"related field", `order_id.owner_id = $auth.sub`, true},
		{"related contains", `project_id.members contains $auth.sub`, true},
		{"related right", `name = order_id.owner_id`, true},
		{"nested field path", `order_id.project.owner_id = $auth.sub`, true},
		{"old nested field", `$old.order_id.owner_id = $auth.sub`, true},
		{"old and related comparison parsed for schema validation", `$old.owner = order_id.owner_id`, true},
		{"old and hop group", `$old.owner = owner && order_id.owner_id = owner`, true},
		{"empty path segment", `order_id..owner_id = $auth.sub`, false},
		{"field string", `name = "Ada"`, true},
		{"old value", `$old.status != "closed"`, true},
		{"auth subject", `owner = $auth.sub`, true},
		{"auth tenant", `$auth.tenant = tenant_id`, true},
		{"auth roles", `$auth.roles contains "admin"`, true},
		{"contains number", `scores contains 1.25e2`, true},
		{"positive boundary", `score = 9223372036854775808`, false},
		{"negative boundary", `score = -9223372036854775808`, false},
		{"exponent outside range", `scores contains 1e1000`, false},
		{"decimal boundary", `score = -9.223372036854775808e18`, false},
		{"maximum allowed integer", `score = 9223372036854775807`, true},
		{"minimum allowed integer", `score = -9223372036854775807`, true},
		{"number exponent plus", `score = 1e+2`, true},
		{"contains boolean", `flags contains true`, true},
		{"number", `age >= -12.5`, true},
		{"null", `deleted_at = null`, true},
		{"escaped string", `name = "A\\\" B\\n"`, true},
		{"all comparisons", `a = 1 && b != 2 && c < 3 && d <= 4 && e > 5 && f >= 6`, true},
		{"and precedence", `a = 1 || b = 2 && c = 3`, true},
		{"parentheses", `(a = 1 || b = 2) && c = 3`, true},
		{"nested parentheses", `((a = 1))`, true},
		{"maximum field length", strings.Repeat("a", 63) + ` = "x"`, true},
		{"old to field", `$old.name = name`, true},
		{"auth literal", `name = $auth.tenant`, true},
		{"service subject", `$auth.sub = "reminders"`, true},
		{"service subject reversed", `"reminders" != $auth.sub`, true},
		{"identity ordering", `$auth.sub > "a"`, false},
		{"identity number", `$auth.sub = 1`, false},
		{"empty", ``, false},
		{"missing operand", `name =`, false},
		{"missing operator", `name "x"`, false},
		{"single ampersand", `a = 1 & b = 2`, false},
		{"single pipe", `a = 1 | b = 2`, false},
		{"not operator", `!a = 1`, false},
		{"function", `contains(name, "x")`, false},
		{"uppercase field", `Name = "x"`, false},
		{"digit first", `a1x = 1`, true},
		{"field too long", strings.Repeat("a", 64) + ` = 1`, false},
		{"underscore first", `_name = 1`, false},
		{"old invalid field", `$old.Bad = 1`, false},
		{"unknown auth", `$auth.email = "x"`, false},
		{"auth alone", `$auth.sub = $auth.tenant`, false},
		{"roles equality", `$auth.roles = "admin"`, false},
		{"roles right side", `name = $auth.roles`, false},
		{"roles contains left required", `name contains $auth.sub`, true},
		{"old contains", `$old.tags contains "x"`, false},
		{"contains null", `tags contains null`, false},
		{"literal comparison", `1 = "1"`, false},
		{"bad number", `age = 01`, false},
		{"trailing token", `a = 1 b = 2`, false},
		{"unclosed group", `(a = 1`, false},
		{"unmatched group", `a = 1)`, false},
		{"deep group", strings.Repeat("(", 11) + `a = 1` + strings.Repeat(")", 11), false},
		{"input limit", strings.Repeat(" ", 2049), false},
		{"too many conditions", strings.TrimSuffix(strings.Repeat(`a = 1 || `, 30), ` || `) + ` || a = 1`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rule, err := ParseRule(tt.in)
			if (err == nil) != tt.ok {
				t.Fatalf("ParseRule(%q) = (%#v, %v), want success %t", tt.in, rule, err, tt.ok)
			}
			if err != nil && !strings.Contains(err.Error(), "byte ") {
				t.Errorf("error does not include byte position: %v", err)
			}
		})
	}
}

func TestParseRulePrecedenceAndWalk(t *testing.T) {
	rule, err := ParseRule(`a = 1 || b = 2 && c = 3`)
	if err != nil {
		t.Fatal(err)
	}
	if len(rule.Or) != 2 || len(rule.Or[1].And) != 2 {
		t.Fatalf("&& must bind more tightly than ||: %#v", rule)
	}
	var names []string
	rule.Walk(func(o Operand) {
		if o.Kind == RuleField {
			names = append(names, o.Name)
		}
	})
	if strings.Join(names, ",") != "a,b,c" {
		t.Fatalf("Walk fields = %v", names)
	}
}

func TestParseRuleOperandValues(t *testing.T) {
	rule, err := ParseRule(`count = 12.50`)
	if err != nil {
		t.Fatal(err)
	}
	if rule.Right.Kind != RuleNumber || rule.Right.Value != json.Number("12.50") {
		t.Fatalf("number operand = %#v", rule.Right)
	}
}

func FuzzParseRule(f *testing.F) {
	for _, seed := range []string{`name = "Ada"`, `$auth.roles contains "admin"`, `(a = 1 || b = 2) && c = true`, ``, `!`, `a = 01`, strings.Repeat("(", 12)} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			t.Skip()
		}
		_, _ = ParseRule(input)
	})
}

func TestRelatedRuleOperand(t *testing.T) {
	rule, err := ParseRule(`$auth.sub = order_id.owner_id`)
	if err != nil {
		t.Fatal(err)
	}
	var related Operand
	rule.Walk(func(ref Operand) {
		if ref.Kind == RuleRelated {
			related = ref
		}
	})
	if related.Relation != "order_id" || related.Name != "owner_id" || related.Position != 12 {
		t.Fatalf("related operand: %+v", related)
	}
	filter, err := ParseFilter([]byte(`{"field":"order_id.owner_id","op":"eq","value":"alice"}`))
	if err != nil {
		t.Fatal(err)
	}
	// A relation path is not a declared field, so filters cannot follow it.
	if err := filter.Validate(undeclared{}); err == nil {
		t.Fatal("filter accepted a related field")
	}
}

type undeclared struct{}

func (undeclared) ResolveField(string) (Kind, bool, bool) { return "", false, false }
