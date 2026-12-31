package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/store"
)

func publishDeleteNodes(ctx context.Context, tx store.Tx, scoped bool, policy string) error {
	schema := store.EntitySchema{
		Name: "nodes", TenantScoped: scoped,
		Fields: []store.Field{{Name: "parent", Kind: "string"}}, Indexes: [][]string{{"parent"}},
		Relations: map[string]store.Relation{"parent": {Entity: "nodes", Kind: "one", OnDelete: policy}},
	}
	raw := fmt.Appendf(nil, `{"relations":{"parent":{"entity":"nodes","kind":"one","onDelete":%q}}}`, policy)
	_, err := tx.PublishEntity(ctx, schema, raw, policy, "")
	return err
}

func TestDeleteReferentIndexPlan(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	t.Cleanup(func() { _ = db.Close() })
	for _, scoped := range []bool{false, true} {
		t.Run(fmt.Sprint(scoped), func(t *testing.T) {
			err := db.WithTx(ctx, func(tx store.Tx) error {
				if err := publishDeleteNodes(ctx, tx, scoped, "cascade"); err != nil {
					return err
				}
				rel := incomingRelation{source: "nodes", field: "parent"}
				args := []any{`["root","other"]`}
				if scoped {
					args = append(args, "tenant")
				}
				rows, err := tx.(*transaction).conn.QueryContext(ctx, "EXPLAIN QUERY PLAN "+rel.lookupSQL(scoped), args...)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				var plan []string
				for rows.Next() {
					var id, parent, unused int
					var detail string
					if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
						return err
					}
					plan = append(plan, detail)
				}
				for _, detail := range plan {
					if strings.Contains(detail, "SEARCH ent_nodes USING ") &&
						strings.Contains(detail, "INDEX idx_field_5_nodes_parent") && strings.Contains(detail, "<expr>=?") &&
						(!scoped || strings.Contains(detail, "tenant_id=?")) {
						return rows.Err()
					}
				}
				return fmt.Errorf("expected a field-index seek, got %v", plan)
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDeleteCascadeLimit(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if err := publishDeleteNodes(ctx, tx, false, "cascade"); err != nil {
			return err
		}
		for i := range deleteRecordLimit + 1 {
			if err := tx.InsertRecord(ctx, "nodes", store.Record{ID: fmt.Sprint(i), Data: []byte(`{"parent":"0"}`)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		return tx.DeleteRecord(ctx, store.EntitySchema{Name: "nodes"}, "0", 1)
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected limit conflict, got %v", err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		ts, err := tx.ListTombstones(ctx, "nodes", 0)
		if err != nil || len(ts) != 0 {
			return fmt.Errorf("after rejection got %d tombstones: %v", len(ts), err)
		}
		if err := tx.DeleteRecord(ctx, store.EntitySchema{Name: "nodes"}, fmt.Sprint(deleteRecordLimit), 1); err != nil {
			return err
		}
		if err := tx.DeleteRecord(ctx, store.EntitySchema{Name: "nodes"}, "0", 1); err != nil {
			return err
		}
		ts, err = tx.ListTombstones(ctx, "nodes", deleteRecordLimit+2)
		if err != nil || len(ts) != deleteRecordLimit {
			return fmt.Errorf("at limit got %d tombstones: %v", len(ts), err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteBudgetIsSharedAcrossBatchOperations(t *testing.T) {
	ctx := store.WithDeleteBudget(context.Background())
	budget := store.DeleteBudget(ctx)
	*budget = store.DeleteRecordLimit
	db := factory(t)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if err := publishDeleteNodes(ctx, tx, false, "cascade"); err != nil {
			return err
		}
		for i := range store.DeleteRecordLimit + 1 {
			if err := tx.InsertRecord(ctx, "nodes", store.Record{ID: fmt.Sprint(i), Data: []byte(`{}`)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		for i := range store.DeleteRecordLimit + 1 {
			if err := tx.DeleteRecord(ctx, store.EntitySchema{Name: "nodes"}, fmt.Sprint(i), 1); err != nil {
				return err
			}
		}
		return nil
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected shared budget conflict, got %v", err)
	}
	if err := db.WithTx(context.Background(), func(tx store.Tx) error {
		for _, id := range []string{"0", fmt.Sprint(store.DeleteRecordLimit)} {
			if _, err := tx.GetRecord(context.Background(), "nodes", id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("failed batch was not rolled back: %v", err)
	}
}

func TestDeleteCascadeRollback(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if err := publishDeleteNodes(ctx, tx, false, "restrict"); err != nil {
			return err
		}
		for _, id := range []string{"root", "child"} {
			if err := tx.InsertRecord(ctx, "nodes", store.Record{ID: id, Data: []byte(`{"parent":"root"}`)}); err != nil {
				return err
			}
		}
		_, err := tx.(*transaction).conn.ExecContext(ctx, `CREATE TRIGGER fail_child BEFORE DELETE ON ent_nodes
			WHEN OLD.id='child' AND NOT EXISTS(SELECT 1 FROM ent_nodes WHERE id='root')
			BEGIN SELECT RAISE(ABORT, 'forced child failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err := db.WithTx(ctx, func(tx store.Tx) error {
		// The deletion must see this uncommitted policy and reach the child.
		if err := publishDeleteNodes(ctx, tx, false, "cascade"); err != nil {
			return err
		}
		return tx.DeleteRecord(ctx, store.EntitySchema{Name: "nodes"}, "root", 1)
	})
	if err == nil || !strings.Contains(err.Error(), "forced child failure") {
		t.Fatalf("expected failure after deleting the root: %v", err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		for _, id := range []string{"root", "child"} {
			if _, err := tx.GetRecord(ctx, "nodes", id); err != nil {
				return err
			}
		}
		ts, err := tx.ListTombstones(ctx, "nodes", 0)
		if err != nil || len(ts) != 0 {
			return fmt.Errorf("expected no tombstones, got %v: %v", ts, err)
		}
		if err := tx.DeleteRecord(ctx, store.EntitySchema{Name: "nodes"}, "root", 1); !errors.Is(err, store.ErrReferenced) {
			return fmt.Errorf("expected the restored restrict policy, got %v", err)
		}
		if err := tx.InsertRecord(ctx, "nodes", store.Record{ID: "next", Data: []byte(`{}`)}); err != nil {
			return err
		}
		next, err := tx.GetRecord(ctx, "nodes", "next")
		if err != nil || next.Seq != 3 {
			return fmt.Errorf("expected sequence 3, got %d: %v", next.Seq, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteTenantScopeIndependentOfTimeIndex(t *testing.T) {
	for _, tc := range []struct {
		name, tenant string
		scoped       bool
	}{
		{name: "configured scope with empty tenant", scoped: true},
		{name: "persisted tenant without configured scope", tenant: "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := factory(t)
			t.Cleanup(func() { _ = db.Close() })
			if err := db.WithTx(ctx, func(tx store.Tx) error {
				if err := publishDeleteNodes(ctx, tx, false, "cascade"); err != nil {
					return err
				}
				for id, tenant := range map[string]string{"root": tc.tenant, "same": tc.tenant, "cross": "b"} {
					if err := tx.InsertRecord(ctx, "nodes", store.Record{ID: id, TenantID: tenant, Data: []byte(`{"parent":"root"}`)}); err != nil {
						return err
					}
				}
				return tx.DeleteRecord(ctx, store.EntitySchema{Name: "nodes", TenantScoped: tc.scoped}, "root", 1)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.GetRecord(ctx, "nodes", "cross"); err != nil {
				t.Fatalf("cross-tenant referent: %v", err)
			}
			for _, id := range []string{"root", "same"} {
				if _, err := db.GetRecord(ctx, "nodes", id); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("%s should be deleted: %v", id, err)
				}
			}
		})
	}
}
