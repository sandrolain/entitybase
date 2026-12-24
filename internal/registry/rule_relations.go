package registry

import (
	"fmt"

	"github.com/sandrolain/entitybase/internal/query"
)

// RuleTarget identifies a document field used across a relation.
type RuleTarget struct {
	Entity string
	Field  string
}

func (e *Entity) RuleTargets() map[RuleTarget]struct{} {
	targets := make(map[RuleTarget]struct{})
	for _, rule := range e.rules {
		rule.Walk(func(ref query.Operand) {
			if ref.Kind == query.RuleRelated {
				targets[RuleTarget{Entity: e.Relations[ref.Relation].Entity, Field: ref.Name}] = struct{}{}
			}
		})
	}
	return targets
}

// ValidateRuleTargets validates related operands against the resulting definitions.
func (e *Entity) ValidateRuleTargets(resolve func(string) *Entity) error {
	for _, op := range Operations() {
		if err := e.validateRuleTargets(e.rules[op], resolve); err != nil {
			return fmt.Errorf("entity %s %s rule: %w", e.Name, op, err)
		}
	}
	return nil
}

func relatedRuleError(ref query.Operand, reason string) error {
	return fmt.Errorf("rule at byte %d: %s.%s %s", ref.Position, ref.Relation, ref.Name, reason)
}

func (e *Entity) validateRuleTargets(r *query.Rule, resolve func(string) *Entity) error {
	if r == nil {
		return nil
	}
	for _, children := range [][]*query.Rule{r.And, r.Or} {
		for _, child := range children {
			if err := e.validateRuleTargets(child, resolve); err != nil {
				return err
			}
		}
	}
	if r.Left.Kind != query.RuleRelated && r.Right.Kind != query.RuleRelated {
		return nil
	}
	left, err := e.ruleOperandKind(r.Left, r.Op, resolve)
	if err != nil {
		return err
	}
	right, err := e.ruleOperandKind(r.Right, r.Op, resolve)
	if err != nil {
		return err
	}
	if left == "null" || right == "null" {
		if r.Op == "=" || r.Op == "!=" {
			return nil
		}
	} else if left == right || numericRuleKind(left) && numericRuleKind(right) {
		if left != "boolean" || r.Op == "=" || r.Op == "!=" || r.Op == "contains" {
			return nil
		}
	}
	ref := r.Left
	if ref.Kind != query.RuleRelated {
		ref = r.Right
	}
	return relatedRuleError(ref, fmt.Sprintf("has incompatible operand types %s and %s for %s", left, right, r.Op))
}

func numericRuleKind(kind string) bool { return kind == "number" || kind == "integer" }

func (e *Entity) ruleOperandKind(ref query.Operand, op string, resolve func(string) *Entity) (string, error) {
	switch ref.Kind {
	case query.RuleRelated:
		target := resolve(e.Relations[ref.Relation].Entity)
		if target == nil {
			return "", relatedRuleError(ref, "references a missing entity")
		}
		field, ok := target.Field(ref.Name)
		if !ok {
			return "", relatedRuleError(ref, "references an unknown field")
		}
		if op == "contains" && field.Kind == "array" && scalarRuleKind(field.ItemsKind) {
			return field.ItemsKind, nil
		}
		if op != "contains" && scalarRuleKind(field.Kind) {
			return field.Kind, nil
		}
		return "", relatedRuleError(ref, "requires a scalar field for comparison or an array of scalars for contains")
	case query.RuleField, query.RuleOld:
		return e.fields[ref.Name].Kind, nil
	case query.RuleAuth:
		return "string", nil
	case query.RuleBool:
		return "boolean", nil
	default:
		return ref.Kind, nil
	}
}

func scalarRuleKind(kind string) bool {
	return kind == "string" || kind == "boolean" || numericRuleKind(kind)
}
