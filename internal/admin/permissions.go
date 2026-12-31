package admin

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

func (s service) permissions(w http.ResponseWriter, r *http.Request) error {
	release := s.c.Read()
	defer release()
	e, ok := s.c.Get(r.PathValue("name"))
	if !ok {
		return store.ErrNotFound
	}
	entities := s.c.Entries()
	all := make([]*registry.Entity, 0, len(entities))
	for _, entry := range entities {
		all = append(all, entry.Entity)
	}
	operations, roles := policy.Describe(e.Entity, all)
	httpx.JSON(w, http.StatusOK, map[string]any{"version": e.Version.Version, "operations": operations, "known_roles": roles})
	return nil
}

type permissionsTestBody struct {
	Roles []string `json:"roles"`
}
type permissionsTestOperation struct {
	Operation string   `json:"operation"`
	Result    string   `json:"result"`
	DependsOn []string `json:"depends_on,omitempty"`
}

func (s service) testPermissions(w http.ResponseWriter, r *http.Request) error {
	release := s.c.Read()
	defer release()
	e, ok := s.c.Get(r.PathValue("name"))
	if !ok {
		return store.ErrNotFound
	}
	var body *permissionsTestBody
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil || body == nil {
		return httpx.Fail(400, "Invalid JSON")
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return httpx.Fail(400, "Invalid JSON")
	}
	if len(body.Roles) > 50 {
		return httpx.Fail(400, "At most 50 roles are allowed")
	}
	if body.Roles == nil {
		return httpx.Fail(400, "Roles must be an array")
	}
	seen := map[string]bool{}
	for _, role := range body.Roles {
		if role == "" || len(role) > 200 || seen[role] {
			return httpx.Fail(400, "Roles must be distinct non-empty strings of at most 200 bytes")
		}
		seen[role] = true
	}
	operations := []permissionsTestOperation{}
	read, readDeps := policy.Evaluate(e.Entity, "read", body.Roles, e.Schema.TenantScoped)
	for _, operation := range registry.Operations() {
		if operation == "restore" && e.Entity.Trash == nil || operation == "reveal" && len(e.Entity.Secrets) == 0 {
			continue
		}
		evaluatedOperation := operation
		if operation == "restore" && !e.Entity.HasRestoreRule() {
			evaluatedOperation = "delete"
		}
		result, deps := policy.Evaluate(e.Entity, evaluatedOperation, body.Roles, e.Schema.TenantScoped)
		if operation == "update" || operation == "delete" || operation == "reveal" || operation == "restore" {
			result, deps = requireRead(read, readDeps, result, deps)
		}
		operations = append(operations, permissionsTestOperation{Operation: operation, Result: result, DependsOn: deps})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"operations": operations})
	return nil
}

func requireRead(read string, readDeps []string, result string, deps []string) (string, []string) {
	if read == "no" || result == "no" {
		return "no", nil
	}
	if read == "yes" && result == "yes" {
		return "yes", nil
	}
	seen := map[string]bool{}
	for _, dep := range readDeps {
		seen[dep] = true
	}
	for _, dep := range deps {
		seen[dep] = true
	}
	out := make([]string, 0, len(seen))
	for _, dep := range []string{"record", "subject", "tenant"} {
		if seen[dep] {
			out = append(out, dep)
		}
	}
	return "depends", out
}
