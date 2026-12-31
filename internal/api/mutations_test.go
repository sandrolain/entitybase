package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func TestMutationsShareTransactionAndRollback(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "mutations.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	definition := []byte(`{"name":"items","schema":{"type":"object","properties":{"parent":{"type":"string"},"value":{"type":"string"}}},"relations":{"parent":{"entity":"items","kind":"one"}},"rules":{"read":"public","create":"public","update":"public","delete":"public"}}`)
	initial, err := catalog.Compile(store.EntityVersion{Name: "items", Version: 1, Status: "active", Definition: definition})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, initial.Schema, definition, "test", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := cat.Get("items")
	if !ok {
		t.Fatal("missing published entry")
	}
	r := httptest.NewRequest("POST", "/", nil)
	firstID, secondID := "first", "second"
	firstInput := map[string]any{"value": "before"}
	patch := &recordPatch{merge: map[string]any{"value": "after"}}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		first, _, created, err := createMutation(r, tx, e, firstInput, firstID, false, timeNow())
		if err != nil || !created {
			return errors.New("first create failed")
		}
		second, _, created, err := createMutation(r, tx, e, map[string]any{"parent": first.ID}, secondID, false, timeNow())
		if err != nil || !created {
			return errors.New("related create failed")
		}
		updated, _, err := updateMutation(r, tx, e, first.ID, nil, patch, false)
		if err != nil || updated.Revision != 2 {
			return errors.New("update failed")
		}
		secondUpdated, _, err := updateMutation(r, tx, e, second.ID, nil, patch, false)
		if err != nil || secondUpdated.Revision != 2 {
			return errors.New("second update failed")
		}
		err = deleteMutation(r, tx, e, second.ID, func(current store.Record) error {
			if current.Revision != secondUpdated.Revision {
				t.Errorf("revision=%d, want %d", current.Revision, secondUpdated.Revision)
			}
			return nil
		})
		if err != nil {
			return errors.New("delete failed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetRecord(ctx, "items", secondID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted record remains: %v", err)
	}
	first, err := db.GetRecord(ctx, "items", firstID)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(first.Data, &got); err != nil || got["value"] != "after" {
		t.Fatalf("updated document: %v, %v", got, err)
	}
	rollback := errors.New("rollback")
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		_, _, _, err := createMutation(r, tx, e, map[string]any{"value": "discard"}, "rolled-back", false, timeNow())
		if err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("got %v, want rollback", err)
	}
	if _, err := db.GetRecord(ctx, "items", "rolled-back"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rollback left a record: %v", err)
	}
}

func timeNow() time.Time { return time.Now().UTC() }
