package storetest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

func trashTests(t *testing.T, f Factory) {
	ctx := context.Background()
	db := f(t)
	check := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	t.Cleanup(func() { check(db.Close(), nil) })
	cascade := store.Relation{Entity: "roots", Kind: "one", OnDelete: "cascade"}
	root := store.EntitySchema{Name: "roots", TenantScoped: true, TrashRetention: 72 * time.Hour}
	child := store.EntitySchema{Name: "children", TenantScoped: true, Fields: []store.Field{{Name: "root", Kind: "string"}, {Name: "code", Kind: "string"}}, Indexes: [][]string{{"root"}}, Unique: [][]string{{"code"}}, Relations: map[string]store.Relation{"root": cascade}}
	target := store.EntitySchema{Name: "targets", TenantScoped: true}
	childDefinition := `{"name":"children","unique":[["code"]],"schema":{"type":"object","properties":{"root":{"type":"string"},"code":{"type":"string"},"targets":{"type":"array","items":{"type":"string"}}}},"relations":{"root":{"entity":"roots","kind":"one","onDelete":"cascade"},"targets":{"entity":"targets","kind":"many"}}}`
	const rootDefinition = `{"name":"roots","trash":{"retention":"3d"},"schema":{"type":"object","properties":{"name":{"type":"string"}}}}`
	createdAt := time.Now().Add(-time.Hour).UTC()
	rec := func(id, tenant, data string) store.Record {
		return store.Record{ID: id, TenantID: tenant, Data: []byte(data), Revision: 7, SchemaVersion: 1, CreatedAt: createdAt}
	}
	a := rec("root", "a", `{"name":"saved"}`)
	b := rec("member", "a", `{"root":"root","code":"unique","targets":["ref"]}`)
	other := rec("other", "b", `{"root":"root","code":"unique"}`)
	const plainDefinition = `{"name":"targets","schema":{"type":"object","properties":{}}}`
	check(db.WithTx(ctx, func(tx store.Tx) error {
		for _, def := range []struct {
			schema store.EntitySchema
			raw    string
		}{{root, rootDefinition}, {child, childDefinition}, {target, plainDefinition}} {
			if _, err := tx.PublishEntity(ctx, def.schema, []byte(def.raw), "v1", ""); err != nil {
				return err
			}
		}
		for _, item := range []struct {
			entity string
			record store.Record
		}{{root.Name, a}, {child.Name, b}, {child.Name, other}} {
			if err := tx.InsertRecord(ctx, item.entity, item.record); err != nil {
				return err
			}
		}
		if err := tx.DeleteRecord(ctx, root, a.ID, 7); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, child.Name, rec("reuse", "a", `{"code":"unique"}`))
	}), nil)
	q := store.TrashQuery{Schema: root, Tenant: "a"}
	var group string
	var deletedSeq int64
	check(db.WithTx(ctx, func(tx store.Tx) error {
		p, err := tx.ListTrash(ctx, q)
		if err != nil {
			return err
		}
		if len(p.Roots) != 1 {
			return fmt.Errorf("expected one root, got %+v", p)
		}
		r := p.Roots[0]
		group, deletedSeq = r.GroupID, r.Seq
		if group == "" || !r.CreatedAt.Equal(a.CreatedAt) || r.Revision != a.Revision ||
			r.SchemaVersion != a.SchemaVersion || string(r.Data) != string(a.Data) || r.TenantID != a.TenantID ||
			r.ExpiresAt.Sub(r.DeletedAt) != root.TrashRetention {
			return fmt.Errorf("incorrect root metadata: %+v", r)
		}
		for _, query := range []store.TrashQuery{{Schema: child, Tenant: "a"}, {Schema: root, Tenant: "b"}} {
			page, err := tx.ListTrash(ctx, query)
			if err != nil || len(page.Roots) != 0 {
				return fmt.Errorf("unexpected roots %+v: %v", page, err)
			}
		}
		// Commit the caller's transaction despite the conflict, checking operation-level atomicity.
		if err := tx.RestoreTrash(ctx, q, group); !errors.Is(err, store.ErrConflict) || !errors.Is(err, store.ErrUniqueViolation) {
			return fmt.Errorf("expected unique conflict, got %v", err)
		}
		if _, err := tx.GetRecord(ctx, root.Name, a.ID); !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("partial restore: %v", err)
		}
		return tx.DeleteRecord(ctx, child, "reuse", 7)
	}), nil)
	check(db.WithTx(ctx, func(tx store.Tx) error {
		return tx.RestoreTrash(ctx, q, group)
	}), store.ErrConflict)
	check(db.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.InsertRecord(ctx, target.Name, rec("ref", "b", "{}")); err != nil {
			return err
		}
		return tx.RestoreTrash(ctx, q, group)
	}), store.ErrConflict)
	check(db.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.InsertRecord(ctx, target.Name, rec("ref", "a", "{}")); err != nil {
			return err
		}
		return tx.RestoreTrash(ctx, q, group)
	}), nil)
	for _, item := range []struct {
		schema store.EntitySchema
		before store.Record
	}{{root, a}, {child, b}} {
		r, err := db.GetRecord(ctx, item.schema.Name, item.before.ID)
		check(err, nil)
		if r.Revision != 8 || r.Seq <= deletedSeq || r.InvalidSince != 0 ||
			r.SchemaVersion != item.before.SchemaVersion || string(r.Data) != string(item.before.Data) ||
			r.TenantID != item.before.TenantID || !r.CreatedAt.Equal(createdAt) {
			t.Fatalf("restored record: %+v", r)
		}
		changes, err := db.ListChanges(ctx, store.ChangesQuery{Schema: item.schema, Tenant: "a", Since: deletedSeq - 1})
		check(err, nil)
		var own []store.Change
		for _, change := range changes.Changes {
			if change.ID == r.ID {
				own = append(own, change)
			}
		}
		if len(own) != 2 || own[0].Record != nil || own[1].Record == nil || own[1].Seq != r.Seq {
			t.Fatalf("expected remove then restore upsert: %+v", own)
		}
	}
	check(db.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.RestoreTrash(ctx, q, group); !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("restored group still present: %v", err)
		}
		if err := tx.DeleteRecord(ctx, root, a.ID, 8); err != nil {
			return err
		}
		page, err := tx.ListTrash(ctx, q)
		if err != nil || len(page.Roots) != 1 {
			return fmt.Errorf("expected second deletion: %+v %v", page, err)
		}
		return tx.PurgeTrash(ctx, q, page.Roots[0].GroupID)
	}), nil)
	check(db.WithTx(ctx, func(tx store.Tx) error {
		for _, item := range []struct{ entity, id string }{{root.Name, a.ID}, {child.Name, b.ID}} {
			tombstones, err := tx.ListTombstones(ctx, item.entity, 0)
			if err != nil {
				return err
			}
			deletions := 0
			for _, ts := range tombstones {
				if ts.RecordID == item.id {
					deletions++
					if string(ts.Data) != "{}" || ts.TenantID != "a" {
						return fmt.Errorf("purged tombstone: %+v", ts)
					}
				}
			}
			if deletions != 2 {
				return fmt.Errorf("expected both deletions of %s, got %d", item.id, deletions)
			}
		}
		page, err := tx.ListTrash(ctx, q)
		if err != nil || len(page.Roots) != 0 {
			return fmt.Errorf("purged root still listed: %+v %v", page, err)
		}
		_, err = tx.GetRecord(ctx, child.Name, other.ID)
		return err
	}), nil)
}
