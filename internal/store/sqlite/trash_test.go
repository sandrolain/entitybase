package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

func TestTrashAndSyncRetention(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	schema := store.EntitySchema{Name: "items", TenantScoped: true, TrashRetention: time.Hour}
	q := store.TrashQuery{Schema: schema, Tenant: "a"}
	must(db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte(`{"name":"items","trash":{"retention":"1h"},"schema":{"type":"object","properties":{}}}`), "v1", ""); err != nil {
			return err
		}
		for _, id := range []string{"sync_expired", "trash_expired", "both_expired", "purged"} {
			if err := tx.InsertRecord(ctx, schema.Name, store.Record{ID: id, TenantID: "a", Data: []byte(`{"saved":true}`), SchemaVersion: 1}); err != nil {
				return err
			}
			if err := tx.DeleteRecord(ctx, schema, id, 1); err != nil {
				return err
			}
		}
		return nil
	}))
	_, err := db.writer.ExecContext(ctx, `UPDATE tombstones SET deleted_at=? WHERE record_id IN ('sync_expired','both_expired','purged');
		UPDATE tombstones SET trash_expires_at=? WHERE record_id IN ('trash_expired','both_expired')`, stamp(now.Add(-2*time.Hour)), stamp(now.Add(-time.Hour)))
	must(err)
	var expiredGroup string
	must(db.writer.QueryRowContext(ctx, `SELECT group_id FROM trash_records JOIN tombstones USING (seq)
		WHERE record_id='trash_expired'`).Scan(&expiredGroup))
	var purgedGroup string
	must(db.writer.QueryRowContext(ctx, `SELECT group_id FROM trash_records JOIN tombstones USING (seq)
		WHERE record_id='purged'`).Scan(&purgedGroup))
	must(db.WithTx(ctx, func(tx store.Tx) error { return tx.PurgeTrash(ctx, q, purgedGroup) }))
	var syncOnly bool
	must(db.reader.QueryRowContext(ctx, `SELECT trash_expires_at IS NULL AND data='{}'
		FROM tombstones WHERE record_id='purged'`).Scan(&syncOnly))
	if !syncOnly {
		t.Fatal("purged group still has trash retention or data")
	}
	must(db.PurgeTombstones(ctx, now.Add(-time.Hour)))
	must(db.WithTx(ctx, func(tx store.Tx) error {
		page, err := tx.ListTrash(ctx, q)
		if err != nil {
			return err
		}
		if len(page.Roots) != 1 || page.Roots[0].ID != "sync_expired" {
			t.Fatalf("active trash: %+v", page)
		}
		tombstones, err := tx.ListTombstones(ctx, schema.Name, 0)
		if err != nil {
			return err
		}
		if len(tombstones) != 2 || tombstones[0].RecordID != "sync_expired" || string(tombstones[0].Data) != `{"saved":true}` ||
			tombstones[1].RecordID != "trash_expired" || string(tombstones[1].Data) != "{}" {
			t.Fatalf("retained tombstones: %+v", tombstones)
		}
		if err := tx.RestoreTrash(ctx, q, expiredGroup); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("expired group restore: %v", err)
		}
		return nil
	}))
}

func TestTrashGroupUUIDSurvivesChangeSequenceReuse(t *testing.T) {
	ctx := t.Context()
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	schema := store.EntitySchema{Name: "items", TrashRetention: time.Hour}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte(`{"name":"items","schema":{"type":"object","properties":{}}}`), "v1", ""); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, schema.Name, store.Record{ID: "item", Data: []byte("{}"), SchemaVersion: 1})
	}); err != nil {
		t.Fatal(err)
	}
	// Rolling back restores the pre-delete state and rewinds the sequence, as restoring a backup would.
	rewind := errors.New("rewind deletion")
	var roots []store.TrashRoot
	for _, want := range []error{rewind, nil} {
		err := db.WithTx(ctx, func(tx store.Tx) error {
			if err := tx.DeleteRecord(ctx, schema, "item", 1); err != nil {
				return err
			}
			page, err := tx.ListTrash(ctx, store.TrashQuery{Schema: schema})
			if err != nil {
				return err
			}
			if len(page.Roots) != 1 {
				t.Fatalf("expected one root, got %+v", page)
			}
			roots = append(roots, page.Roots[0])
			return want
		})
		if !errors.Is(err, want) {
			t.Fatalf("delete: got %v, want %v", err, want)
		}
	}
	for _, root := range roots {
		id, err := uuid.Parse(root.GroupID)
		if err != nil || id.Version() != 4 {
			t.Fatalf("expected UUID v4, got %q", root.GroupID)
		}
	}
	if roots[0].Seq != roots[1].Seq || roots[0].GroupID == roots[1].GroupID {
		t.Fatalf("expected the same sequence and different groups, got %+v", roots)
	}
}

func TestTrashListIndexAndBoundedProgress(t *testing.T) {
	ctx := t.Context()
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	const hiddenRoots = 400
	schema := store.EntitySchema{Name: "items", TenantScoped: true, TrashRetention: time.Hour,
		Fields: []store.Field{{Name: "owner", Kind: "string"}}}
	err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte(`{"name":"items"}`), "v1", ""); err != nil {
			return err
		}
		for i := range hiddenRoots + 2 {
			id := fmt.Sprint(i)
			owner, tenant := "bob", "a"
			switch i {
			case 0:
				owner, tenant = "alice", "b"
			case hiddenRoots + 1:
				owner = "alice"
			}
			record := store.Record{ID: id, TenantID: tenant, Data: fmt.Appendf(nil, `{"owner":%q}`, owner), SchemaVersion: 1}
			if err := tx.InsertRecord(ctx, schema.Name, record); err != nil {
				return err
			}
			if err := tx.DeleteRecord(ctx, schema, id, 1); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	rule, err := query.ParseRule("owner = $auth.sub")
	if err != nil {
		t.Fatal(err)
	}
	q := store.TrashQuery{Schema: schema, Tenant: "a", Access: &store.Access{Rule: rule, Subject: "alice"}, Limit: 1}
	for range 2 {
		page, err := db.ListTrash(ctx, q)
		if err != nil || len(page.Roots) != 0 || page.Next == "" || page.Next == q.After {
			t.Fatalf("expected an empty page with a progressing cursor, got %+v (%v)", page, err)
		}
		q.After = page.Next
	}
	page, err := db.ListTrash(ctx, q)
	if err != nil || len(page.Roots) != 1 || page.Roots[0].ID != fmt.Sprint(hiddenRoots+1) || page.Next != "" {
		t.Fatalf("expected the visible root on the last page, got %+v (%v)", page, err)
	}

	for _, tc := range []struct {
		name, index, prefix string
		tenantScoped        bool
	}{
		{"tenant", "idx_trash_roots_tenant", "entity=? AND tenant_id=?", true},
		{"global", "idx_trash_roots_entity", "entity=?", false},
	} {
		for _, after := range []string{"", q.After} {
			scope := q
			scope.Schema.TenantScoped = tc.tenantScoped
			scope.After = after
			name, suffix := tc.name+"/first", ""
			if after != "" {
				name = tc.name + "/continuation"
				suffix = " AND (deleted_at,trash_root_group)>(?,?))"
			}
			t.Run(name, func(t *testing.T) {
				stmt, args, err := trashListSQL(scope, time.Now())
				if err != nil {
					t.Fatal(err)
				}
				rows, err := db.reader.QueryContext(ctx, "EXPLAIN QUERY PLAN "+stmt, args...)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = rows.Close() }()
				var plan strings.Builder
				for rows.Next() {
					var id, parent, unused int
					var detail string
					if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
						t.Fatal(err)
					}
					plan.WriteString(detail + "\n")
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				want := tc.index + " (" + tc.prefix + suffix
				if !strings.Contains(plan.String(), want) || strings.Count(plan.String(), "USE TEMP B-TREE") > 1 {
					t.Fatalf("expected ordered index seek %q in plan:\n%s", want, plan.String())
				}
			})
		}
	}
}
