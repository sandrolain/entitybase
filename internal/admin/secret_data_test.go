package admin

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func TestSecretDataCoversTenantsAndTrash(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	next, err := registry.Parse([]byte(`{"name":"vault","schema":{"type":"object","properties":{}},"secrets":{"token":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	previous, err := registry.Parse([]byte(`{"name":"vault","schema":{"type":"object","properties":{}},"secrets":{"old":{},"token":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	kept := store.EntitySchema{Name: "vault"}
	trashed := store.EntitySchema{Name: "vault", TrashRetention: time.Hour}
	run := func(fn func(store.Tx) error) {
		t.Helper()
		if err := db.WithTx(ctx, fn); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(id, tenant string) {
		t.Helper()
		run(func(tx store.Tx) error {
			return tx.InsertRecord(ctx, "vault", store.Record{ID: id, TenantID: tenant, Data: []byte(`{"token":"plain-value"}`)})
		})
	}
	check := func(step string, count int, examples ...string) {
		t.Helper()
		own := "own"
		run(func(tx store.Tx) error {
			got, err := secretData(ctx, tx, next, &own)
			if err != nil {
				return err
			}
			text, err := json.Marshal(got)
			if err != nil {
				return err
			}
			if got.Count != count || len(got.Examples) != len(examples) || strings.Contains(string(text), "plain-value") {
				t.Fatalf("%s: %s", step, text)
			}
			for i, id := range examples {
				if got.Examples[i].ID != id {
					t.Fatalf("%s: %s", step, text)
				}
			}
			return nil
		})
	}
	run(func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, kept, []byte(`{"name":"vault","schema":{"type":"object","properties":{}}}`), "v1", "")
		return err
	})
	insert("a", "own")
	insert("b", "other")
	check("records of two tenants", 2, "a")

	// A deletion without trash cannot be restored, so it does not block.
	run(func(tx store.Tx) error { return tx.DeleteRecord(ctx, kept, "a", 0) })
	check("deleted without trash", 1)
	run(func(tx store.Tx) error { return tx.DeleteRecord(ctx, kept, "b", 0) })

	insert("c", "own")
	run(func(tx store.Tx) error { return tx.DeleteRecord(ctx, trashed, "c", 0) })
	check("in the trash", 1, "c")
	run(func(tx store.Tx) error {
		page, err := tx.ListTrash(ctx, store.TrashQuery{Schema: trashed})
		if err != nil {
			return err
		}
		return tx.PurgeTrash(ctx, store.TrashQuery{Schema: trashed}, page.Roots[0].GroupID)
	})
	check("purged", 0)

	run(func(tx store.Tx) error {
		for id, tenant := range map[string]string{"x": "own", "y": "other"} {
			if err := tx.SetSecret(ctx, store.Secret{Entity: "vault", RecordID: id, TenantID: tenant, Field: "old", Mode: "server", Version: 1, Ciphertext: []byte("x")}); err != nil {
				return err
			}
		}
		removed, err := removedSecrets(ctx, tx, "vault", previous, next)
		if err == nil && (len(removed) != 1 || removed[0] != (secretCount{"old", 2})) {
			t.Fatalf("removed = %+v", removed)
		}
		return err
	})
}
