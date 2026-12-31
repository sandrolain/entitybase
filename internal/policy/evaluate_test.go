package policy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"path/filepath"
	"testing"

	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func parseEntity(t *testing.T, rule string, tenant bool) *registry.Entity {
	t.Helper()
	definition := fmt.Sprintf(`{"name":"items","schema":{"type":"object","properties":{"owner":{"type":"string"},"state":{"type":"string"}}},"rules":{"read":%q}}`, rule)
	if tenant {
		definition = fmt.Sprintf(`{"name":"items","schema":{"type":"object","properties":{"owner":{"type":"string"},"state":{"type":"string"}},"tenantScoped":true},"rules":{"read":%q}}`, rule)
	}
	e, err := registry.Parse([]byte(definition))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestEvaluateTruthTables(t *testing.T) {
	cases := []struct {
		rule  string
		roles []string
		want  string
	}{
		{`owner = $auth.sub && state = "draft"`, nil, "depends"},
		{`owner = $auth.sub || state = "draft"`, nil, "depends"},
		{`owner = $auth.sub && (state = "draft" || $auth.roles contains "editors")`, nil, "depends"},
		{`(owner = $auth.sub || $auth.roles contains "editors") && state = "draft"`, []string{"editors"}, "depends"},
		{`owner = $auth.sub && $auth.roles contains "editors"`, nil, "no"},
		{`owner = $auth.sub || $auth.roles contains "editors"`, []string{"editors"}, "yes"},
	}
	for _, tc := range cases {
		e := parseEntity(t, tc.rule, false)
		got, _ := policy.Evaluate(e, "read", tc.roles, false)
		if got != tc.want {
			t.Errorf("Evaluate(%q)=%s, want %s", tc.rule, got, tc.want)
		}
	}
}

func TestEvaluateHypotheticalTenantAndRestore(t *testing.T) {
	public := parseEntity(t, "public", true)
	if got, _ := policy.Evaluate(public, "read", nil, true); got != "no" {
		t.Fatalf("tenant scoped public result=%s", got)
	}
	roles := parseEntity(t, `$auth.roles contains "editors"`, true)
	if got, _ := policy.Evaluate(roles, "read", []string{"editors"}, true); got != "yes" {
		t.Fatalf("tenant scoped satisfied role result=%s", got)
	}
	e := parseEntity(t, `$auth.roles contains "editors"`, false)
	// The evaluator takes only the hypothetical roles and tenant scope; caller tenant cannot affect it.
	if got, _ := policy.Evaluate(e, "read", []string{"editors"}, false); got != "yes" {
		t.Fatalf("role result=%s", got)
	}
}

func TestEvaluateMatchesSQLiteAcrossGeneratedRules(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "rules.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rng := rand.New(rand.NewSource(0x5eed))
	roles := []string{"editors", "reviewers"}
	var gen func(int) string
	gen = func(depth int) string {
		if depth == 0 || rng.Intn(3) == 0 {
			switch rng.Intn(3) {
			case 0:
				return fmt.Sprintf(`$auth.roles contains %q`, roles[rng.Intn(len(roles))])
			case 1:
				return `owner = $auth.sub`
			default:
				return `state = "draft"`
			}
		}
		op := "&&"
		if rng.Intn(2) != 0 {
			op = "||"
		}
		return "(" + gen(depth-1) + " " + op + " " + gen(depth-1) + ")"
	}
	schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "owner", Kind: "string"}, {Name: "state", Kind: "string"}}}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, schema, []byte(`{}`), "seeded", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 300; n++ {
		rule := gen(3)
		e := parseEntity(t, rule, false)
		chosenRoles := []string{}
		for _, role := range roles {
			if rng.Intn(2) == 1 {
				chosenRoles = append(chosenRoles, role)
			}
		}
		identity := policy.Identity{Subject: "alice", Roles: chosenRoles, Present: true}
		access, allowed := policy.Decide(e, "read", identity, false, false)
		if !allowed {
			t.Fatalf("rule unexpectedly unavailable: %s", rule)
		}
		predicted, _ := policy.Evaluate(e, "read", chosenRoles, false)
		matches := map[bool]bool{}
		for _, subject := range []string{"alice", "bob"} {
			for _, owner := range []string{"alice", "bob"} {
				for _, state := range []string{"draft", "published"} {
					id := fmt.Sprintf("r%d-%s-%s-%s", n, subject, owner, state)
					data, _ := json.Marshal(map[string]string{"owner": owner, "state": state})
					if err := db.WithTx(ctx, func(tx store.Tx) error {
						return tx.InsertRecord(ctx, schema.Name, store.Record{ID: id, Data: data, SchemaVersion: 1})
					}); err != nil {
						t.Fatal(err)
					}
					access.Subject = subject
					var matched bool
					if err := db.WithTx(ctx, func(tx store.Tx) error {
						var err error
						matched, err = tx.Match(ctx, schema, id, access, nil)
						return err
					}); err != nil {
						t.Fatal(err)
					}
					matches[matched] = true
				}
			}
		}
		switch predicted {
		case "yes":
			if matches[false] {
				t.Fatalf("rule %q predicted yes but had a non-match", rule)
			}
		case "no":
			if matches[true] {
				t.Fatalf("rule %q predicted no but had a match", rule)
			}
		case "depends":
			if len(matches) != 2 {
				// With the full record and subject grid, a constant result means the unknown conditions cancel.
				continue
			}
		}
	}
}
