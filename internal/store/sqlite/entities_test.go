package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

func TestEntityIndexes(t *testing.T) {
	d := factory(t)
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "first", Kind: "string"}, {Name: "second", Kind: "number"}}, Indexes: [][]string{{"first"}}}
	publish := func() {
		t.Helper()
		if err := d.WithTx(ctx, func(tx store.Tx) error {
			_, err := tx.PublishEntity(ctx, schema, []byte("{}"), "hash", "author")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	index := func(name string, want int) {
		t.Helper()
		var n int
		if err := d.reader.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='index' AND name=?", name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("index %s: got %d want %d", name, n, want)
		}
	}
	publish()
	index("idx_time_items", 1)
	index(indexName("items", "first"), 1)
	index(indexName("items", "second"), 0)
	schema.Indexes = [][]string{{"second"}}
	rollback := errors.New("rollback")
	err := d.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte("{}"), "hash", "author"); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	index(indexName("items", "first"), 1)
	index(indexName("items", "second"), 0)
	publish()
	index("idx_time_items", 1)
	index(indexName("items", "first"), 0)
	index(indexName("items", "second"), 1)
}

func TestRelationChangesValidateResultingSetAndProtectUsedFields(t *testing.T) {
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	orders := store.EntitySchema{Name: "orders", Fields: []store.Field{{Name: "customer_id", Kind: "string"}}, Relations: map[string]store.Relation{"customer_id": {Entity: "customers", Kind: "one", OnDelete: "restrict"}}}
	customers := store.EntitySchema{Name: "customers", Fields: []store.Field{{Name: "name", Kind: "string"}}}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, orders, []byte(`{"relations":{"customer_id":{"entity":"customers","kind":"one"}}}`), "o1", ""); err != nil {
			return err
		}
		if _, err := tx.PublishEntity(ctx, customers, []byte(`{"name":"customers"}`), "c1", ""); err != nil {
			return err
		}
		return tx.ValidateEntityChanges(ctx, []store.EntitySchema{orders, customers})
	}); err != nil {
		t.Fatalf("mutual batch resolution: %v", err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.SetEntityStatus(ctx, "customers", "disabled"); err != nil {
			return err
		}
		return tx.ValidateEntityChanges(ctx, []store.EntitySchema{customers})
	}); !errors.Is(err, store.ErrReferenced) {
		t.Fatalf("disable referenced entity: %v", err)
	}
	changed := store.EntitySchema{Name: "orders", Fields: []store.Field{{Name: "customer_id", Kind: "number"}}}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, changed, []byte(`{"schema":"changed"}`), "o2", ""); err != nil {
			return err
		}
		return tx.ValidateEntityChanges(ctx, []store.EntitySchema{changed})
	}); err == nil {
		t.Fatal("accepted changed relation field type")
	}
}

func TestUniqueDuplicateCheckIncludesWrongTypeLegacyValues(t *testing.T) {
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	base := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "key", Kind: "number"}}}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, base, []byte(`{"name":"items"}`), "v1", ""); err != nil {
			return err
		}
		for _, id := range []string{"a", "b"} {
			if err := tx.InsertRecord(ctx, "items", store.Record{ID: id, SchemaVersion: 1, Data: []byte(`{"key":"legacy"}`)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	unique := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "key", Kind: "string"}}, Unique: [][]string{{"key"}}}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		groups, err := tx.FindUniqueDuplicates(ctx, unique, 20, nil)
		if err != nil {
			return err
		}
		if len(groups) != 1 || len(groups[0].IDs) != 2 {
			t.Fatalf("wrong type duplicates ignored: %+v", groups)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidPageDuringWrite(t *testing.T) {
	db := factory(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx := context.Background()
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, store.EntitySchema{Name: "items"}, []byte("{}"), "hash", ""); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, "items", store.Record{ID: "a", Data: []byte("{}"), SchemaVersion: 1, InvalidSince: 1})
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.SetRecordInvalid(ctx, "items", "a", 0); err != nil {
			return err
		}
		readCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		page, err := db.FindInvalid(readCtx, "items", 1, "", nil)
		if err != nil {
			return err
		}
		if len(page.Records) != 1 || page.Records[0].ID != "a" {
			t.Fatal("read did not use committed snapshot")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
