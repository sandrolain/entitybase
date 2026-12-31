package policy

import (
	"encoding/json"
	"slices"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/registry"
)

type Permission struct {
	Operation     string   `json:"operation"`
	Kind          string   `json:"kind"`
	Roles         []string `json:"roles,omitempty"`
	Rule          string   `json:"rule,omitempty"`
	InheritedFrom string   `json:"inherited_from,omitempty"`
}

func Describe(entity *registry.Entity, all []*registry.Entity) ([]Permission, []string) {
	permissions := []Permission{}
	for _, operation := range registry.Operations() {
		if operation == "restore" && entity.Trash == nil || operation == "reveal" && len(entity.Secrets) == 0 {
			continue
		}
		p := Permission{Operation: operation, Kind: "none"}
		rule, public, defined := entity.Rule(operation)
		source := ruleSource(entity, operation)
		if operation == "restore" && !defined && !entity.HasRestoreRule() {
			p.InheritedFrom = "delete"
			rule, public, defined = entity.Rule("delete")
			source = ruleSource(entity, "delete")
		}
		if public {
			p.Kind = "public"
			p.Rule = source
		} else if defined {
			p.Kind = "complex"
			p.Rule = source
			if roles, ok := roleList(rule); ok {
				p.Kind, p.Roles = "roles", roles
			}
		}
		permissions = append(permissions, p)
	}
	known := map[string]bool{}
	for _, e := range all {
		for _, operation := range registry.Operations() {
			for _, role := range sourceRoles(ruleSource(e, operation)) {
				known[role] = true
			}
		}
	}
	roles := make([]string, 0, len(known))
	for role := range known {
		roles = append(roles, role)
	}
	slices.Sort(roles)
	return permissions, roles
}

func ruleSource(e *registry.Entity, operation string) string {
	var source *string
	switch operation {
	case "read":
		source = e.Rules.Read
	case "create":
		source = e.Rules.Create
	case "update":
		source = e.Rules.Update
	case "delete":
		source = e.Rules.Delete
	case "restore":
		if e.Rules.Restore != nil {
			var value *string
			if err := json.Unmarshal(e.Rules.Restore, &value); err == nil {
				source = value
			}
		}
	case "reveal":
		source = e.Rules.Reveal
	}
	if source == nil {
		return ""
	}
	return *source
}

func roleList(rule *query.Rule) ([]string, bool) {
	if rule == nil {
		return nil, false
	}
	if len(rule.And) != 0 {
		return nil, false
	}
	if len(rule.Or) != 0 {
		roles := []string{}
		for _, child := range rule.Or {
			role, ok := roleList(child)
			if !ok || len(role) != 1 {
				return nil, false
			}
			roles = append(roles, role[0])
		}
		slices.Sort(roles)
		return slices.Compact(roles), true
	}
	if rule.Op == "contains" && rule.Left.Kind == query.RuleAuth && rule.Left.Name == "roles" && rule.Right.Kind == query.RuleString {
		return []string{rule.Right.Value.(string)}, true
	}
	return nil, false
}

func sourceRoles(source string) []string {
	if source == "" || source == "public" {
		return nil
	}
	rule, err := query.ParseRule(source)
	if err != nil {
		return nil
	}
	roles := []string{}
	var walk func(*query.Rule)
	walk = func(r *query.Rule) {
		if r == nil {
			return
		}
		for _, child := range r.And {
			walk(child)
		}
		for _, child := range r.Or {
			walk(child)
		}
		if r.Op == "contains" && r.Left.Kind == query.RuleAuth && r.Left.Name == "roles" && r.Right.Kind == query.RuleString {
			roles = append(roles, r.Right.Value.(string))
		}
	}
	walk(rule)
	return roles
}
