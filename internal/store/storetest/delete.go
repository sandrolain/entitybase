package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/sandrolain/entitybase/internal/store"
)

func deleteRelationTests(t *testing.T, f Factory) {
	ctx := context.Background()
	s := f(t)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	run := func(want error, fn func(store.Tx) error) {
		t.Helper()
		if err := s.WithTx(ctx, fn); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	type row struct{ entity, id, tenant, data string }
	all := []row{
		{"nodes", "root", "a", `{"parent":"leaf"}`},
		{"nodes", "child", "a", `{"parent":"root","pick":"root"}`},
		{"nodes", "leaf", "a", `{"parent":"child","picks":["root","child"]}`},
		{"nodes", "self", "a", `{"parent":"root","other_parent":"self"}`},
		{"disabled_nodes", "child", "a", `{"parent":"root"}`},
		{"nodes", "cross", "b", `{"parent":"root","pick":"leaf","picks":["root"]}`},
		{"nodes", "one", "a", `{"pick":"leaf"}`},
		{"nodes", "many", "a", `{"picks":["leaf","leaf"]}`},
	}
	run(nil, func(tx store.Tx) error {
		cascade := store.Relation{Entity: "nodes", Kind: "one", OnDelete: "cascade"}
		for _, schema := range []store.EntitySchema{
			{Name: "nodes", TenantScoped: true,
				Fields:    []store.Field{{Name: "parent", Kind: "string"}, {Name: "other_parent", Kind: "string"}, {Name: "pick", Kind: "string"}, {Name: "picks", Kind: "array"}},
				Indexes:   [][]string{{"parent"}, {"other_parent"}, {"pick"}},
				Relations: map[string]store.Relation{"parent": cascade, "other_parent": cascade, "pick": {Entity: "nodes", Kind: "one"}, "picks": {Entity: "nodes", Kind: "many", OnDelete: "restrict"}}},
			{Name: "disabled_nodes", TenantScoped: true, Fields: []store.Field{{Name: "parent", Kind: "string"}}, Indexes: [][]string{{"parent"}}, Relations: map[string]store.Relation{"parent": cascade}},
		} {
			raw, err := json.Marshal(map[string]any{"relations": schema.Relations})
			if err != nil {
				return err
			}
			if _, err := tx.PublishEntity(ctx, schema, raw, "v1", ""); err != nil {
				return err
			}
		}
		if err := tx.SetEntityStatus(ctx, "disabled_nodes", "disabled"); err != nil {
			return err
		}
		for _, r := range all {
			if err := tx.InsertRecord(ctx, r.entity, store.Record{ID: r.id, TenantID: r.tenant, Data: []byte(r.data), SchemaVersion: 1}); err != nil {
				return err
			}
		}
		return nil
	})
	remove := func(r row, want error) {
		t.Helper()
		run(want, func(tx store.Tx) error {
			return tx.DeleteRecord(ctx, store.EntitySchema{Name: r.entity, TenantScoped: true}, r.id, 1)
		})
	}
	for i, blocker := range all[6:] {
		remove(all[0], store.ErrReferenced)
		run(nil, func(tx store.Tx) error {
			for _, r := range all {
				if i == 1 && r.id == "one" {
					continue
				}
				if _, err := tx.GetRecord(ctx, r.entity, r.id); err != nil {
					return err
				}
			}
			for _, entity := range []string{"nodes", "disabled_nodes"} {
				got, err := tx.ListTombstones(ctx, entity, int64(len(all)+i))
				if err != nil {
					return err
				}
				if len(got) != 0 {
					t.Fatalf("unexpected tombstones: %+v", got)
				}
			}
			return nil
		})
		remove(blocker, nil)
	}
	remove(all[0], nil)
	run(nil, func(tx store.Tx) error {
		seen := map[int64]bool{}
		for _, group := range [][]row{all[:4], all[4:5]} {
			page, err := tx.ListTrash(ctx, store.TrashQuery{Schema: store.EntitySchema{Name: group[0].entity}, Tenant: "a"})
			if err != nil || len(page.Roots) != 0 {
				t.Fatalf("deletion without trash is listed: %+v, %v", page, err)
			}
			got, err := tx.ListTombstones(ctx, group[0].entity, int64(len(all)+2))
			if err != nil {
				return err
			}
			if len(got) != len(group) {
				t.Fatalf("unexpected tombstones: %+v", got)
			}
			want := map[string]string{}
			for _, r := range group {
				want[r.id] = r.data
				if _, err := tx.GetRecord(ctx, r.entity, r.id); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("%s/%s: %v", r.entity, r.id, err)
				}
			}
			for _, ts := range got {
				query := store.TrashQuery{Schema: store.EntitySchema{Name: ts.Entity}, Tenant: ts.TenantID}
				if err := tx.RestoreTrash(ctx, query, strconv.FormatInt(ts.Seq, 10)); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("deletion without trash can be restored: %v", err)
				}
				if seen[ts.Seq] || ts.TenantID != "a" || want[ts.RecordID] != string(ts.Data) {
					t.Fatalf("invalid tombstone: %+v", ts)
				}
				seen[ts.Seq] = true
				delete(want, ts.RecordID)
			}
		}
		_, err := tx.GetRecord(ctx, "nodes", "cross")
		return err
	})
}
