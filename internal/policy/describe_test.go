package policy

import (
	"reflect"
	"testing"

	"github.com/sandrolain/entitybase/internal/registry"
)

func TestDescribePermissionKindsRolesAndRestoreInheritance(t *testing.T) {
	e, err := registry.Parse([]byte(`{"name":"items","schema":{"type":"object","properties":{"owner":{"type":"string"}}},"trash":{"retention":"1h"},"secrets":{"token":{}},"rules":{"read":"public","create":"$auth.roles contains \"editors\" || ($auth.roles contains \"writers\")","update":"$auth.roles contains \"editors\" && owner = \"x\"","delete":"$auth.roles contains \"deleters\""}}`))
	if err != nil {
		t.Fatal(err)
	}
	other, err := registry.Parse([]byte(`{"name":"other","schema":{"type":"object","properties":{}},"rules":{"read":"$auth.roles contains \"admins\""}}`))
	if err != nil {
		t.Fatal(err)
	}
	got, known := Describe(e, []*registry.Entity{e, other})
	if !reflect.DeepEqual(known, []string{"admins", "deleters", "editors", "writers"}) {
		t.Fatalf("known roles: %#v", known)
	}
	kinds := map[string]string{}
	for _, item := range got {
		kinds[item.Operation] = item.Kind
	}
	for operation, want := range map[string]string{"read": "public", "create": "roles", "update": "complex", "delete": "roles", "restore": "roles", "reveal": "none"} {
		if kinds[operation] != want {
			t.Errorf("%s kind=%s want %s", operation, kinds[operation], want)
		}
	}
	for _, item := range got {
		if item.Operation == "restore" && item.InheritedFrom != "delete" {
			t.Fatalf("restore: %+v", item)
		}
		if item.Operation == "create" && item.Rule != "$auth.roles contains \"editors\" || ($auth.roles contains \"writers\")" {
			t.Fatalf("rule source lost: %+v", item)
		}
	}
}
