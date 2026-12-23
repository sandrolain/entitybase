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
