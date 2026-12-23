// Package policy contains the shared operation availability decision.
package policy

import (
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

// Identity is the authenticated caller information relevant to rules.
type Identity struct {
	Subject string
	Roles   []string
	Tenant  string
	Present bool
}

// Decide returns the record restriction and whether the operation is available.
// Record level predicates are evaluated by store.Match using the returned access.
func Decide(entity *registry.Entity, operation string, identity Identity, tenantRequired, disabled bool) (*store.Access, bool) {
	if disabled {
		return nil, true
	}
	rule, public, defined := entity.Rule(operation)
	allowed := defined && (identity.Present || public)
	if tenantRequired {
		allowed = defined && !public && identity.Present && identity.Tenant != ""
	}
	return &store.Access{Rule: rule, Subject: identity.Subject, Roles: identity.Roles, Tenant: identity.Tenant, Deny: !allowed}, allowed
}
