package catalog_test

import (
	"context"
	"errors"
	"os"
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

func TestWebhookSecretCheckedOnlyOnPublication(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	definition := []byte(`{"name":"hooked","schema":{"type":"object","properties":{}},"webhooks":[{"name":"push","events":["create"],"url":"https://example.test/hook","secretEnv":"TEST_HOOK_SECRET"}]}`)
	e, err := registry.Parse(definition)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("TEST_HOOK_SECRET", "present"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Unsetenv("TEST_HOOK_SECRET") })
	c, err := catalog.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Publish(ctx, []string{e.Name}, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, catalog.Schema(e), definition, e.Hash(), "")
		return err
	}, e); err != nil {
		t.Fatal(err)
	}
	_ = os.Unsetenv("TEST_HOOK_SECRET")
	if _, err := catalog.New(ctx, db); err != nil {
		t.Fatalf("catalog startup should not require webhook secrets: %v", err)
	}
	err = c.Publish(ctx, []string{e.Name}, func(tx store.Tx) error {
		return tx.SetEntityStatus(ctx, e.Name, "disabled")
	})
	if err != nil {
		t.Fatalf("status-only publish should not require webhook secret: %v", err)
	}
	updated := []byte(`{"name":"hooked","schema":{"type":"object","properties":{"value":{"type":"string"}}},"webhooks":[{"name":"push","events":["create"],"url":"https://example.test/hook","secretEnv":"TEST_HOOK_SECRET"}]}`)
	updatedEntity, err := registry.Parse(updated)
	if err != nil {
		t.Fatal(err)
	}
	err = c.Publish(ctx, []string{e.Name}, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, catalog.Schema(updatedEntity), updated, updatedEntity.Hash(), "")
		return err
	}, updatedEntity)
	if !errors.Is(err, catalog.ErrWebhookSecret) {
		t.Fatalf("definition publish error=%v", err)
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

func TestRelationFieldIsIndexedAutomatically(t *testing.T) {
	e, err := registry.Parse([]byte(`{"name":"orders","relations":{"customer_id":{"entity":"customers","kind":"one"},"tag_ids":{"entity":"tags","kind":"many"}},"schema":{"type":"object","properties":{"customer_id":{"type":["string","null"]},"tag_ids":{"type":"array","items":{"type":"string"}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	s := catalog.Schema(e)
	got := map[string]bool{}
	for _, index := range s.Indexes {
		if len(index) == 1 {
			got[index[0]] = true
		}
	}
	if !got["customer_id"] || !got["tag_ids"] {
		t.Fatalf("relation indexes missing: %v", s.Indexes)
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

func TestRelatedRulesUseTransactionalDefinitions(t *testing.T) {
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
	first, err := catalog.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	second, err := catalog.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(c *catalog.Catalog, raw string) error {
		e, err := registry.Parse([]byte(raw))
		if err != nil {
			return err
		}
		return c.Publish(ctx, []string{e.Name}, func(tx store.Tx) error {
			_, err := tx.PublishEntity(ctx, c.Schema(e), []byte(raw), e.Hash(), "")
			return err
		}, e)
	}
	const target = `{"name":"projects","schema":{"type":"object","properties":{"scores":{"type":"array","items":{"type":"integer"}}}}}`
	const source = `{"name":"tasks","schema":{"type":"object","properties":{"project":{"type":"string"}}},"relations":{"project":{"entity":"projects","kind":"one"}},"rules":{"read":"project.scores contains 1"}}`
	if err := publish(first, target); err != nil {
		t.Fatal(err)
	}
	if err := publish(first, source); err != nil {
		t.Fatal(err)
	}
	// The second catalog's cached snapshot predates the source publication.
	const widened = `{"name":"projects","schema":{"type":"object","properties":{"scores":{"type":"array","items":{"type":"number"}}}}}`
	if err := publish(second, widened); !errors.Is(err, catalog.ErrRuleTarget) {
		t.Fatalf("changed array item type with active dependency: %v", err)
	}
	version, err := db.GetEntity(ctx, "projects")
	if err != nil || version.Version != 1 {
		t.Fatalf("rolled-back target version: %d, %v", version.Version, err)
	}
}

func TestCheckAlwaysRollsBackAndPropagatesErrors(t *testing.T) {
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
	c, err := catalog.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	initial := []byte(`{"name":"checked","schema":{"type":"object","properties":{"value":{"type":"string"}}}}`)
	e, err := registry.Parse(initial)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Publish(ctx, []string{e.Name}, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, catalog.Schema(e), initial, e.Hash(), "")
		return err
	}, e); err != nil {
		t.Fatal(err)
	}
	before, err := db.ListEntities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	entryBefore, ok := c.Get("checked")
	if !ok {
		t.Fatal("missing initial snapshot")
	}
	changed := []byte(`{"name":"checked","schema":{"type":"object","properties":{"value":{"type":"integer"}}}}`)
	updated, err := registry.Parse(changed)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Check(ctx, []string{"checked"}, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, catalog.Schema(updated), changed, updated.Hash(), "")
		return err
	}, updated); err != nil {
		t.Fatal(err)
	}
	after, err := db.ListEntities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	entryAfter, ok := c.Get("checked")
	if !ok {
		t.Fatal("missing snapshot after Check")
	}
	if len(before) != len(after) || before[0].Version != after[0].Version || entryBefore.Version.Version != entryAfter.Version.Version || entryBefore.Version.Hash != entryAfter.Version.Hash {
		t.Fatalf("Check changed catalog/store: before=%+v after=%+v", before, after)
	}
	want := errors.New("check callback failure")
	if err := c.Check(ctx, []string{"checked"}, func(store.Tx) error { return want }); !errors.Is(err, want) {
		t.Fatalf("Check error=%v", err)
	}
}
