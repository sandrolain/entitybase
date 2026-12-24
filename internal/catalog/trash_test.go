package catalog_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func trashCatalog(t *testing.T) (*catalog.Catalog, *sqlite.DB) {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "trash.sqlite"), sqlite.Options{})
	trashCheck(t, err, nil)
	t.Cleanup(func() { trashCheck(t, db.Close(), nil) })
	c, err := catalog.New(ctx, db, true)
	trashCheck(t, err, nil)
	return c, db
}

func trashCheck(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func publishTrash(t *testing.T, c *catalog.Catalog, want error, definitions ...string) {
	t.Helper()
	ctx := context.Background()
	var names []string
	var entities []*registry.Entity
	for _, raw := range definitions {
		e, err := registry.Parse([]byte(raw))
		trashCheck(t, err, nil)
		names = append(names, e.Name)
		entities = append(entities, e)
	}
	trashCheck(t, c.Publish(ctx, names, func(tx store.Tx) error {
		for i, e := range entities {
			if _, err := tx.PublishEntity(ctx, c.Schema(e), []byte(definitions[i]), e.Hash(), ""); err != nil {
				return err
			}
		}
		return nil
	}, entities...), want)
}

func TestTrashPublication(t *testing.T) {
	c, db := trashCatalog(t)
	def := func(name, parent, extra string) string {
		relation := ""
		if parent != "" {
			relation = fmt.Sprintf(`,"relations":{"parent":{"entity":%q,"kind":"one","onDelete":"cascade"}}`, parent)
		}
		return fmt.Sprintf(`{"name":%q,"schema":{"type":"object","properties":{"parent":{"type":"string"}}}%s%s}`, name, relation, extra)
	}
	const enabled = `,"trash":{}`
	publishTrash(t, c, store.ErrConflict, def("root", "", ""), def("middle", "root", enabled), def("leaf", "middle", enabled))
	versions, err := db.ListEntities(context.Background())
	trashCheck(t, err, nil)
	if len(versions) != 0 {
		t.Fatalf("rejected publication committed: %+v", versions)
	}
	publishTrash(t, c, nil, def("root", "", enabled), def("middle", "root", enabled), def("leaf", "middle", enabled))
	publishTrash(t, c, store.ErrConflict, def("root", "", ""))
	if entry, _ := c.Get("root"); entry.Version.Version != 1 || entry.Schema.TrashRetention == 0 {
		t.Fatalf("active definition changed: %+v", entry)
	}
}

func TestTrashAuthorizationAndPagination(t *testing.T) {
	ctx := context.Background()
	c, db := trashCatalog(t)
	definition := func(restore string) string {
		return `{"name":"items","schema":{"type":"object","properties":{"owner":{"type":"string"}}},"trash":{},"rules":{"delete":"owner = $auth.sub"` + restore + `}}`
	}
	publishTrash(t, c, nil, definition(""))
	entry, _ := c.Get("items")
	trashCheck(t, db.WithTx(ctx, func(tx store.Tx) error {
		for _, user := range []struct{ id, tenant, owner string }{{"one", "a", "alice"}, {"two", "a", "bob"}, {"three", "a", "alice"}, {"four", "b", "alice"}} {
			r := store.Record{ID: user.id, TenantID: user.tenant, Data: fmt.Appendf(nil, `{"owner":%q}`, user.owner), SchemaVersion: 1}
			if err := tx.InsertRecord(ctx, "items", r); err != nil {
				return err
			}
			if err := tx.DeleteRecord(ctx, entry.Schema, user.id, 1); err != nil {
				return err
			}
		}
		return nil
	}), nil)
	alice := policy.Identity{Present: true, Subject: "alice", Tenant: "a"}
	bob := policy.Identity{Present: true, Subject: "bob", Tenant: "a"}
	otherTenant := policy.Identity{Present: true, Subject: "alice", Tenant: "b"}
	page, err := c.ListTrash(ctx, "items", alice, "", 1)
	trashCheck(t, err, nil)
	if len(page.Roots) != 1 || page.Roots[0].ID != "one" || page.Next == "" {
		t.Fatalf("first page: %+v", page)
	}
	group := page.Roots[0].GroupID
	page, err = c.ListTrash(ctx, "items", alice, page.Next, 1)
	trashCheck(t, err, nil)
	if len(page.Roots) != 1 || page.Roots[0].ID != "three" || page.Next != "" {
		t.Fatalf("second page: %+v", page)
	}
	for _, identity := range []policy.Identity{bob, otherTenant, {}} {
		trashCheck(t, c.RestoreTrash(ctx, "items", identity, group), store.ErrNotFound)
		trashCheck(t, c.PurgeTrash(ctx, "items", identity, group), store.ErrNotFound)
	}
	publishTrash(t, c, nil, definition(`,"restore":"$auth.sub = \"bob\""`))
	trashCheck(t, c.RestoreTrash(ctx, "items", alice, group), store.ErrNotFound)
	trashCheck(t, c.RestoreTrash(ctx, "items", bob, group), nil)
}
