package policy

import (
	"slices"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/registry"
)

type truth uint8

const (
	truthFalse truth = iota
	truthTrue
	truthUnknown
)

// Evaluate checks rule conditions using known caller data without a record.
func Evaluate(entity *registry.Entity, operation string, roles []string, tenantScoped bool, known ...Identity) (string, []string) {
	if operation == "restore" && !entity.HasRestoreRule() {
		operation = "delete"
	}
	rule, public, defined := entity.Rule(operation)
	if !defined {
		return "no", nil
	}
	if public {
		if tenantScoped {
			return "no", nil
		}
		return "yes", nil
	}
	var identity *Identity
	if len(known) != 0 {
		identity = &known[0]
	}
	value, deps := evaluateRule(rule, roles, identity)
	switch value {
	case truthTrue:
		return "yes", nil
	case truthUnknown:
		return "depends", deps
	default:
		return "no", nil
	}
}

func evaluateRule(rule *query.Rule, roles []string, identity *Identity) (truth, []string) {
	if rule == nil {
		return truthFalse, nil
	}
	if len(rule.And) != 0 {
		return evaluateGroup(rule.And, true, roles, identity)
	}
	if len(rule.Or) != 0 {
		return evaluateGroup(rule.Or, false, roles, identity)
	}
	if rule.Op == "contains" && rule.Left.Kind == query.RuleAuth && rule.Left.Name == "roles" && rule.Right.Kind == query.RuleString {
		if slices.Contains(roles, rule.Right.Value.(string)) {
			return truthTrue, nil
		}
		return truthFalse, nil
	}
	left, right := rule.Left, rule.Right
	if left.Kind == query.RuleString {
		left, right = right, left
	}
	if identity != nil && left.Kind == query.RuleAuth && (left.Name == "sub" || left.Name == "tenant") && right.Kind == query.RuleString {
		if !identity.Present {
			return truthUnknown, depsList(map[string]bool{operandDependency(left, nil): true})
		}
		value := identity.Subject
		if left.Name == "tenant" {
			value = identity.Tenant
		}
		matches := value == right.Value.(string)
		if rule.Op == "!=" {
			matches = !matches
		}
		if matches {
			return truthTrue, nil
		}
		return truthFalse, nil
	}
	deps := map[string]bool{}
	for _, operand := range []query.Operand{rule.Left, rule.Right} {
		if dep := operandDependency(operand, identity); dep != "" {
			deps[dep] = true
		}
	}
	return truthUnknown, depsList(deps)
}

func evaluateGroup(children []*query.Rule, and bool, roles []string, identity *Identity) (truth, []string) {
	unknown := false
	deps := map[string]bool{}
	for _, child := range children {
		value, childDeps := evaluateRule(child, roles, identity)
		if and && value == truthFalse || !and && value == truthTrue {
			return value, nil
		}
		if value == truthUnknown {
			unknown = true
			for _, dep := range childDeps {
				deps[dep] = true
			}
		}
	}
	if unknown {
		return truthUnknown, depsList(deps)
	}
	if and {
		return truthTrue, nil
	}
	return truthFalse, nil
}

func operandDependency(o query.Operand, identity *Identity) string {
	switch o.Kind {
	case query.RuleField, query.RuleOld, query.RuleRelated:
		return "record"
	case query.RuleAuth:
		if o.Name == "sub" {
			if identity != nil && identity.Present {
				return ""
			}
			return "subject"
		}
		if o.Name == "tenant" {
			if identity != nil && identity.Present {
				return ""
			}
			return "tenant"
		}
	}
	return ""
}

func depsList(deps map[string]bool) []string {
	out := make([]string, 0, len(deps))
	for _, name := range []string{"record", "subject", "tenant"} {
		if deps[name] {
			out = append(out, name)
		}
	}
	return out
}
