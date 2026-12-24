package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

func TestRoleChecksAreFolded(t *testing.T) {
	s := store.EntitySchema{Name: "task", Fields: []store.Field{{Name: "owner", Kind: "string"}}}
	rule, err := query.ParseRule(`owner = $auth.sub || $auth.roles contains "manager"`)
	if err != nil {
		t.Fatal(err)
	}
	where, args, err := (compiler{}).compileRule(s, &store.Access{Subject: "ann", Roles: []string{"manager"}}, rule, nil, false, false)
	if err != nil || where != "1" || len(args) != 0 {
		t.Fatalf("manager: %q %v %v", where, args, err)
	}
	where, args, err = (compiler{}).compileRule(s, &store.Access{Subject: "ann"}, rule, nil, false, false)
	if err != nil || where == "1" || where == "0" || len(args) != 1 {
		t.Fatalf("owner only: %q %v %v", where, args, err)
	}
}

func TestMatchProposedUsesStoredRuleSemantics(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	schema := store.EntitySchema{Name: "tasks", Fields: []store.Field{{Name: "score", Kind: "integer"}}}
	rule, err := query.ParseRule(`$old.score = 1 && (score >= 2 || score = null)`)
	if err != nil {
		t.Fatal(err)
	}
	access := &store.Access{Tenant: "a", Rule: rule}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte("{}"), "hash", ""); err != nil {
			return err
		}
		for _, tc := range []struct {
			id, tenant, doc, old string
			want                 bool
		}{
			{"integer", "a", `{"score":2}`, `{"score":1}`, true},
			{"fraction", "a", `{"score":2.5}`, `{"score":1}`, true},
			{"missing", "a", `{}`, `{"score":1}`, true},
			{"string", "a", `{"score":"2"}`, `{"score":1}`, false},
			{"old-value", "a", `{"score":2}`, `{"score":2}`, false},
			{"other-tenant", "b", `{"score":2}`, `{"score":1}`, false},
		} {
			rec := store.Record{ID: tc.id, TenantID: tc.tenant, Data: []byte(tc.doc), SchemaVersion: 1}
			old := []byte(tc.old)
			got, err := tx.MatchProposed(ctx, schema, rec.TenantID, rec.Data, access, old)
			if err != nil || got != tc.want {
				t.Fatalf("%s proposed: got %t, want %t (%v)", tc.id, got, tc.want, err)
			}
			if _, err := tx.GetRecord(ctx, schema.Name, rec.ID); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("%s after proposed match: %v", tc.id, err)
			}
			if err := tx.InsertRecord(ctx, schema.Name, rec); err != nil {
				return err
			}
			got, err = tx.Match(ctx, schema, rec.ID, access, old)
			if err != nil || got != tc.want {
				t.Fatalf("%s stored: got %t, want %t (%v)", tc.id, got, tc.want, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
