package storetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

type Factory func(*testing.T) store.Store

func Run(t *testing.T, f Factory) {
	t.Helper()
	entityTests(t, f)
	t.Run("files", func(t *testing.T) { fileTests(t, f) })
	t.Run("secrets", func(t *testing.T) { secretTests(t, f) })
	t.Run("trash", func(t *testing.T) { trashTests(t, f) })
	t.Run("create fingerprints", func(t *testing.T) { fingerprintTests(t, f) })
	t.Run("record changes", func(t *testing.T) { changeTests(t, f) })
	t.Run("webhook outbox", func(t *testing.T) { webhookTests(t, f) })
	t.Run("sync changes", func(t *testing.T) { syncTests(t, f) })
	t.Run("access rules", func(t *testing.T) { accessTests(t, f) })
	t.Run("related access rules", func(t *testing.T) { relatedAccessTests(t, f) })
	t.Run("ping and audit", func(t *testing.T) {
		s := f(t)
		defer func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}()
		ctx := context.Background()
		if err := s.Ping(ctx); err != nil {
			t.Fatal(err)
		}
		entry := store.AuditEntry{ID: "one", Action: "create", Entity: "items", EntityID: "1", Actor: "tester", OccurredAt: time.Now().UTC(), Details: "{}"}
		if err := s.WithTx(ctx, func(tx store.Tx) error { return tx.AppendAudit(ctx, entry) }); err != nil {
			t.Fatal(err)
		}
		got, err := s.ListAudit(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].ID != entry.ID {
			t.Fatalf("unexpected audit entries: %#v", got)
		}
	})
	t.Run("rollback", func(t *testing.T) {
		s := f(t)
		defer func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}()
		ctx := context.Background()
		want := fmt.Errorf("failure")
		if err := s.WithTx(ctx, func(tx store.Tx) error {
			if e := tx.AppendAudit(ctx, store.AuditEntry{ID: "rollback", Action: "x"}); e != nil {
				return e
			}
			return want
		}); err != want {
			t.Fatalf("got %v, want %v", err, want)
		}
		got, err := s.ListAudit(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("rollback persisted: %#v", got)
		}
	})
}
