package admin

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func TestRelationScanRejectsMissingReferencesAndForceMarksRecords(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, store.EntitySchema{Name: "customers", Fields: []store.Field{{Name: "name", Kind: "string"}}}, []byte(`{}`), "c", ""); err != nil {
			return err
		}
		if _, err := tx.PublishEntity(ctx, store.EntitySchema{Name: "orders", Fields: []store.Field{{Name: "customer_id", Kind: "string"}}, Relations: map[string]store.Relation{"customer_id": {Entity: "customers", Kind: "one", OnDelete: "restrict"}}}, []byte(`{}`), "o", ""); err != nil {
			return err
		}
		for _, target := range []store.Record{
			{ID: "same", TenantID: "a", Data: []byte(`{}`), SchemaVersion: 1},
			{ID: "cross", TenantID: "b", Data: []byte(`{}`), SchemaVersion: 1},
		} {
			if err := tx.InsertRecord(ctx, "customers", target); err != nil {
				return err
			}
		}
		for _, source := range []store.Record{
			{ID: "order-1", TenantID: "a", Data: []byte(`{"customer_id":"missing"}`), SchemaVersion: 1},
			{ID: "order-2", TenantID: "a", Data: []byte(`{"customer_id":"cross"}`), SchemaVersion: 1},
			{ID: "order-3", TenantID: "a", Data: []byte(`{"customer_id":"same"}`), SchemaVersion: 1},
		} {
			if err := tx.InsertRecord(ctx, "orders", source); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e, err := registry.Parse([]byte(`{"name":"orders","relations":{"customer_id":{"entity":"customers","kind":"one"}},"schema":{"type":"object","properties":{"customer_id":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	err = db.WithTx(ctx, func(tx store.Tx) error {
		out, err := scanRelations(ctx, tx, e, 2, false, nil)
		if err != nil {
			return err
		}
		if out.Count != 2 || len(out.Examples) != 2 || out.Examples[0].ID != "order-1" || out.Examples[1].ID != "order-2" {
			t.Fatalf("scan result: %+v", out)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error { _, err := scanRelations(ctx, tx, e, 2, true, nil); return err }); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"order-1": 2, "order-2": 2, "order-3": 0} {
		record, err := db.GetRecord(ctx, "orders", id)
		if err != nil || record.InvalidSince != want {
			t.Fatalf("%s marker=%d want=%d err=%v", id, record.InvalidSince, want, err)
		}
	}
}
