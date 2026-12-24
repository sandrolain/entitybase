package storetest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"github.com/sandrolain/entitybase/internal/store"
)

func fingerprintTests(t *testing.T, f Factory) {
	s := f(t)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	fingerprint := sha256.Sum256([]byte("one"))
	other := sha256.Sum256([]byte("two"))
	record := store.Record{ID: "id", TenantID: "a", Data: []byte(`{"value":1}`)}
	check := func(tx store.Tx, entity string, fp [32]byte, want error) {
		t.Helper()
		got, err := tx.CheckCreate(ctx, entity, record.ID, fp)
		if !errors.Is(err, want) {
			t.Fatalf("got %v want %v", err, want)
		}
		if want == nil && (got.ID != record.ID || got.TenantID != record.TenantID || string(got.Data) != string(record.Data)) {
			t.Fatalf("unexpected record: %+v", got)
		}
	}
	must(s.WithTx(ctx, func(tx store.Tx) error {
		for _, entity := range []string{"items", "others"} {
			_, err := tx.PublishEntity(ctx, store.EntitySchema{Name: entity}, []byte(`{}`), "h", "")
			must(err)
		}
		return nil
	}))
	rollback := errors.New("rollback")
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		check(tx, "items", fingerprint, store.ErrNotFound)
		must(tx.InsertRecord(ctx, "items", record))
		must(tx.InsertCreateFingerprint(ctx, "items", record.ID, fingerprint))
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	must(s.WithTx(ctx, func(tx store.Tx) error {
		check(tx, "items", fingerprint, store.ErrNotFound)
		must(tx.InsertRecord(ctx, "items", record))
		must(tx.InsertCreateFingerprint(ctx, "items", record.ID, fingerprint))
		check(tx, "items", fingerprint, nil)
		check(tx, "items", other, store.ErrConflict)
		check(tx, "others", fingerprint, store.ErrNotFound)
		must(tx.InsertRecord(ctx, "others", record))
		check(tx, "others", fingerprint, store.ErrConflict)
		return nil
	}))
	must(s.WithTx(ctx, func(tx store.Tx) error {
		check(tx, "items", fingerprint, nil)
		must(tx.DeleteRecord(ctx, store.EntitySchema{Name: "items"}, record.ID, 1))
		must(tx.DeleteRecord(ctx, store.EntitySchema{Name: "others"}, record.ID, 1))
		check(tx, "items", fingerprint, store.ErrGone)
		check(tx, "items", other, store.ErrConflict)
		check(tx, "others", fingerprint, store.ErrConflict)
		return nil
	}))
	must(s.WithTx(ctx, func(tx store.Tx) error {
		// A plain POST-created record has no create fingerprint. Its tombstone
		// still reserves the ID for a later idempotent PUT.
		plain := store.Record{ID: "plain", Data: []byte(`{"value":2}`)}
		must(tx.InsertRecord(ctx, "items", plain))
		must(tx.DeleteRecord(ctx, store.EntitySchema{Name: "items"}, plain.ID, 1))
		if _, err := tx.CheckCreate(ctx, "items", plain.ID, fingerprint); !errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("deleted ID without fingerprint was reusable: %v", err)
		}
		return nil
	}))
}
