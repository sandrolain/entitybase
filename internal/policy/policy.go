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
// The store evaluates the rule, including related operands, against the record
// visible to the operation.
func Decide(entity *registry.Entity, operation string, identity Identity, tenantRequired, disabled bool) (*store.Access, bool) {
	rule, public, defined := entity.Rule(operation)
	if operation == "restore" && entity.HasRestoreRule() && !defined {
		return &store.Access{Deny: true}, false
	}
	if disabled {
		return nil, true
	}
	allowed := defined && (identity.Present || public)
	if tenantRequired {
		allowed = defined && !public && identity.Present && identity.Tenant != ""
	}
	return &store.Access{Rule: rule, Subject: identity.Subject, Roles: identity.Roles, Tenant: identity.Tenant, Deny: !allowed}, allowed
}

// RestoreOperation selects the rule shared by listing, restoring and purging.
func RestoreOperation(entity *registry.Entity) string {
	if entity.HasRestoreRule() {
		return "restore"
	}
	return "delete"
}
