package catalog_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func TestSnapshotAfterCommit(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	c, err := catalog.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"name":"items","schema":{"type":"object","properties":{"name":{"type":"string"}}}}`)
	e, err := registry.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("rollback")
	publish := func(result error) error {
		return c.Publish(ctx, []string{"items"}, func(tx store.Tx) error {
			if _, err := tx.PublishEntity(ctx, catalog.Schema(e), raw, e.Hash(), ""); err != nil {
				return err
			}
			if _, ok := c.Get("items"); ok {
				t.Fatal("uncommitted entity visible")
			}
			return result
		})
	}
	if err := publish(rollback); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if _, ok := c.Get("items"); ok {
		t.Fatal("rolled back entity visible")
	}
	if err := publish(nil); err != nil {
		t.Fatal(err)
	}
	if entry, ok := c.Get("items"); !ok || entry.Version.Version != 1 {
		t.Fatal(entry, ok)
	}
}

func TestSchemaIncludesScalarArrays(t *testing.T) {
	e, err := registry.Parse([]byte(`{"name":"items","schema":{"type":"object","properties":{"members":{"type":"array","items":{"type":"string"}},"counts":{"type":"array","items":{"type":"integer"}},"objects":{"type":"array","items":{"type":"object"}},"name":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	s := catalog.Schema(e)
	want := map[string]string{"members": "array", "counts": "array", "name": "string"}
	if len(s.Fields) != len(want) {
		t.Fatalf("fields=%+v", s.Fields)
	}
	for _, f := range s.Fields {
		if want[f.Name] != f.Kind {
			t.Errorf("field=%+v", f)
		}
	}
	if _, allowed, declared := e.ResolveField("members"); allowed || !declared {
		t.Fatal("array should be declared but disabled for filters without query.unindexed")
	}
}

func TestEntityDefinitionsCanBeReadFromSyncTransaction(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	raw := []byte(`{"name":"items","schema":{"type":"object","properties":{"name":{"type":"string"}}}}`)
	e, err := registry.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("rollback")
	err = db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, catalog.Schema(e), raw, e.Hash(), ""); err != nil {
			return err
		}
		versions, err := tx.ListEntities(ctx)
		if err != nil {
			return err
		}
		if len(versions) != 1 || versions[0].Name != "items" {
			t.Fatalf("transactional definitions: %+v", versions)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	versions, err := db.ListEntities(ctx)
	if err != nil || len(versions) != 0 {
		t.Fatalf("rolled back definitions: %+v err=%v", versions, err)
	}
}
