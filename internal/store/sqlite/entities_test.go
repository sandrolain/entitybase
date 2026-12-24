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
		groups, err := tx.FindUniqueDuplicates(ctx, unique, 20)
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
		page, err := db.FindInvalid(readCtx, "items", 1, "")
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
