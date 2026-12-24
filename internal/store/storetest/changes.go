package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/sandrolain/entitybase/internal/store"
)

func changeTests(t *testing.T, f Factory) {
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
	const entity = "items"
	const other = "others"
	must(s.WithTx(ctx, func(tx store.Tx) error {
		for _, name := range []string{entity, other} {
			if _, err := tx.PublishEntity(ctx, store.EntitySchema{Name: name, TenantScoped: true}, []byte(`{}`), "h", ""); err != nil {
				return err
			}
		}
		return nil
	}))
	var last int64
	// The transaction callbacks run in writer lock order. Each successful
	// transaction must allocate a sequence greater than its predecessor's.
	var mu sync.Mutex
	var wg sync.WaitGroup
	const writers = 32
	errs := make(chan error, writers)
	for i := range writers {
		wg.Go(func() {
			name := entity
			if i%2 == 1 {
				name = other
			}
			id := fmt.Sprint(i)
			errs <- s.WithTx(ctx, func(tx store.Tx) error {
				if err := tx.InsertRecord(ctx, name, store.Record{ID: id, TenantID: "tenant", Data: []byte(`{"owner":"alice"}`)}); err != nil {
					return err
				}
				r, err := tx.GetRecord(ctx, name, id)
				if err != nil {
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				if r.Seq <= last {
					return fmt.Errorf("sequence %d after %d", r.Seq, last)
				}
				last = r.Seq
				return nil
			})
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		must(err)
	}
	must(s.WithTx(ctx, func(tx store.Tx) error {
		r, err := tx.GetRecord(ctx, entity, "0")
		must(err)
		r.Data = []byte(`{"owner":"bob","nested":{"n":1}}`)
		must(tx.UpdateRecord(ctx, entity, r, r.Revision))
		r, err = tx.GetRecord(ctx, entity, r.ID)
		must(err)
		if r.Seq <= last {
			t.Fatalf("update sequence %d after %d", r.Seq, last)
		}
		last = r.Seq
		must(tx.SetRecordInvalid(ctx, entity, r.ID, 2))
		r, err = tx.GetRecord(ctx, entity, r.ID)
		must(err)
		if r.Seq <= last || r.InvalidSince != 2 {
			t.Fatalf("invalid mark: %+v", r)
		}
		last = r.Seq
		must(tx.SetRecordInvalid(ctx, entity, r.ID, 2))
		r, err = tx.GetRecord(ctx, entity, r.ID)
		must(err)
		if r.Seq != last {
			t.Fatalf("unchanged record received sequence %d", r.Seq)
		}
		return nil
	}))
	before, err := s.GetRecord(ctx, entity, "0")
	must(err)
	encoded, err := json.Marshal(before)
	must(err)
	if strings.Contains(strings.ToLower(string(encoded)), `"seq"`) {
		t.Fatalf("sequence leaked in JSON: %s", encoded)
	}
	rollback := errors.New("rollback changes")
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		must(tx.DeleteRecord(ctx, store.EntitySchema{Name: entity}, before.ID, before.Revision))
		must(tx.InsertRecord(ctx, entity, store.Record{ID: "rolled_back", Data: []byte(`{}`)}))
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	got, err := s.GetRecord(ctx, entity, before.ID)
	must(err)
	if got.Seq != before.Seq || string(got.Data) != string(before.Data) {
		t.Fatalf("rollback changed record: %+v", got)
	}
	if _, err := s.GetRecord(ctx, entity, "rolled_back"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rolled back insert: %v", err)
	}
	must(s.WithTx(ctx, func(tx store.Tx) error {
		tombs, err := tx.ListTombstones(ctx, entity, 0)
		must(err)
		if len(tombs) != 0 {
			t.Fatalf("rolled back tombstones: %+v", tombs)
		}
		must(tx.DeleteRecord(ctx, store.EntitySchema{Name: entity}, before.ID, before.Revision))
		must(tx.DeleteRecord(ctx, store.EntitySchema{Name: other}, "1", 0))
		must(tx.DeleteRecord(ctx, store.EntitySchema{Name: entity}, "2", 0))
		tombs, err = tx.ListTombstones(ctx, entity, last)
		must(err)
		if len(tombs) != 2 || tombs[0].Seq <= last || tombs[1].Seq <= tombs[0].Seq {
			t.Fatalf("unexpected tombstones: %+v", tombs)
		}
		first := tombs[0]
		if first.Entity != entity || first.RecordID != before.ID || first.TenantID != before.TenantID || string(first.Data) != string(before.Data) || first.DeletedAt.IsZero() {
			t.Fatalf("incorrect tombstone: %+v", first)
		}
		remaining, err := tx.ListTombstones(ctx, entity, first.Seq)
		must(err)
		if len(remaining) != 1 || remaining[0].Seq != tombs[1].Seq {
			t.Fatalf("incorrect sequence boundary: %+v", remaining)
		}
		otherTombs, err := tx.ListTombstones(ctx, other, last)
		must(err)
		if len(otherTombs) != 1 || otherTombs[0].Seq <= first.Seq || otherTombs[0].Seq >= remaining[0].Seq {
			t.Fatalf("incorrect global deletion order: %+v", otherTombs)
		}
		return nil
	}))
	if _, err := s.GetRecord(ctx, entity, before.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted record: %v", err)
	}
}

// CheckChangeMigration verifies the v1 fixture's global backfill and continued
// allocation through a reopened store. The backend creates the fixture.
func CheckChangeMigration(t *testing.T, s store.Store) {
	t.Helper()
	ctx := context.Background()
	for i, key := range []struct{ entity, id string }{{"others", "z"}, {"items", "a"}, {"others", "a"}, {"items", "b"}} {
		r, err := s.GetRecord(ctx, key.entity, key.id)
		if err != nil || r.Seq != int64(i+1) || string(r.Data) != `{"owner":"alice"}` {
			t.Fatalf("migrated %s/%s: %+v (%v)", key.entity, key.id, r, err)
		}
	}
}

// CheckChangeReopen verifies that deletion history and its sequence survive a reopen.
func CheckChangeReopen(t *testing.T, s store.Store, deletedSeq int64) {
	t.Helper()
	ctx := context.Background()
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		tombs, err := tx.ListTombstones(ctx, "items", 0)
		if err != nil {
			return err
		}
		if len(tombs) != 1 || tombs[0].Seq != deletedSeq || tombs[0].RecordID != "b" {
			return fmt.Errorf("reopened tombstones: %+v", tombs)
		}
		if err := tx.InsertRecord(ctx, "items", store.Record{ID: "b", Data: []byte(`{}`)}); err != nil {
			return err
		}
		r, err := tx.GetRecord(ctx, "items", "b")
		if err != nil {
			return err
		}
		if r.Seq <= deletedSeq {
			return fmt.Errorf("reused deletion sequence: %d <= %d", r.Seq, deletedSeq)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
