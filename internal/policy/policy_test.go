package policy

import (
	"testing"

	"github.com/sandrolain/entitybase/internal/registry"
)

func TestDecide(t *testing.T) {
	entity, err := registry.Parse([]byte(`{"name":"items","schema":{"type":"object","properties":{"owner":{"type":"string"}}},"rules":{"read":"owner = $auth.sub","create":"public"}}`))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, operation                           string
		identity                                  Identity
		tenantRequired, disabled, allowed, denied bool
	}{
		{"authenticated operation", "read", Identity{Present: true, Subject: "alice"}, false, false, true, false},
		{"anonymous protected", "read", Identity{}, false, false, false, true},
		{"public anonymous", "create", Identity{}, false, false, true, false},
		{"public tenant required", "create", Identity{}, true, false, false, true},
		{"public authenticated tenant required", "create", Identity{Present: true, Tenant: "a"}, true, false, false, true},
		{"protected without tenant", "read", Identity{Present: true, Subject: "alice"}, true, false, false, true},
		{"protected with tenant", "read", Identity{Present: true, Subject: "alice", Tenant: "a"}, true, false, true, false},
		{"disabled", "missing", Identity{}, true, true, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			access, allowed := Decide(entity, tc.operation, tc.identity, tc.tenantRequired, tc.disabled)
			if allowed != tc.allowed {
				t.Fatalf("allowed=%v", allowed)
			}
			if access != nil && access.Deny != tc.denied {
				t.Fatalf("Deny=%v", access.Deny)
			}
		})
	}
}
