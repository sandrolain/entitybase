package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/storetest"
)

func TestChangesPlan(t *testing.T) {
	for _, scoped := range []bool{false, true} {
		name, tenant := "unscoped", ""
		if scoped {
			name, tenant = "scoped", "t"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			db := factory(t)
			defer func() { _ = db.Close() }()
			parent := store.EntitySchema{Name: "parents", TenantScoped: scoped}
			child := store.EntitySchema{
				Name: "children", TenantScoped: scoped,
				Fields: []store.Field{{Name: "parent", Kind: "string"}}, Indexes: [][]string{{"parent"}},
				Relations: map[string]store.Relation{"parent": {Entity: parent.Name, Kind: "one"}},
			}
			if err := db.WithTx(ctx, func(tx store.Tx) error {
				for _, schema := range []store.EntitySchema{parent, child} {
					if _, err := tx.PublishEntity(ctx, schema, []byte(`{}`), "hash", ""); err != nil {
						return err
					}
				}
				if err := tx.InsertRecord(ctx, parent.Name, store.Record{ID: "p", TenantID: tenant, Data: []byte(`{"owner":"alice"}`)}); err != nil {
					return err
				}
				return tx.InsertRecord(ctx, child.Name, store.Record{ID: "c", TenantID: tenant, Data: []byte(`{"parent":"p"}`)})
			}); err != nil {
				t.Fatal(err)
			}
			rule, err := query.ParseRule("parent.owner = $auth.sub")
			if err != nil {
				t.Fatal(err)
			}
			q := store.ChangesQuery{Schema: child, Tenant: tenant, Access: &store.Access{Rule: rule, Subject: "alice"}, Since: 1, W: 2, Limit: 10}
			stmt, args, err := (compiler{}).changesSQL(q)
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
			prefix := ""
			if scoped {
				prefix = "tenant_id=? AND "
			}
			for _, want := range []string{
				"idx_change_children (" + prefix + "change_seq>? AND change_seq<?)",
				"idx_change_parents (" + prefix + "change_seq>? AND change_seq<?)",
				indexName("children", "parent") + " (" + prefix + "<expr>=?)",
				"idx_tombstones_entity_seq (entity=? AND seq>? AND seq<?)",
			} {
				if !strings.Contains(plan.String(), want) {
					t.Errorf("missing %s:\n%s", want, plan.String())
				}
			}
			err = db.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
				counted := &countedQueries{querier: view.(readSnapshot).tx}
				page, err := listChanges(ctx, counted, q)
				if err == nil && (counted.count != 4 || len(page.Changes) != 1 || page.Changes[0].Record == nil) {
					t.Errorf("got %d statements and page %+v", counted.count, page)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSyncStateMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sync.sqlite")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	open := func() *DB {
		t.Helper()
		db, err := Open(ctx, path, Options{})
		must(err)
		return db
	}
	db := open()
	previous := storetest.CheckSyncState(t, db)
	_, err := db.writer.ExecContext(ctx, `DROP TABLE trash_records;
		DROP INDEX idx_trash_roots_entity;
		DROP INDEX idx_trash_roots_tenant;
		ALTER TABLE tombstones DROP COLUMN trash_root_group;
		DROP INDEX idx_tombstones_trash_expiry;
		ALTER TABLE tombstones DROP COLUMN trash_expires_at;
		DROP TABLE retired_record_ids;
		DROP INDEX idx_tombstones_deleted_at;
		DROP TABLE sync_state;
		DROP TABLE purged_tombstone_watermarks;
		DROP TABLE outbox;
		DELETE FROM schema_migrations WHERE version>=4`)
	must(err)
	must(db.Close())
	db = open()
	secret := storetest.CheckSyncState(t, db)
	if secret == previous {
		t.Fatal("migration reused the previous secret")
	}
	must(db.Close())
	db = open()
	defer func() { must(db.Close()) }()
	if storetest.CheckSyncState(t, db) != secret {
		t.Fatal("reopen changed the secret")
	}
}

func TestTombstoneRetentionPreservesCreateConflicts(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	schema := store.EntitySchema{Name: "items"}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var purgedSeq int64
	must(db.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, schema, []byte(`{}`), "hash", "")
		must(err)
		for _, id := range []string{"old", "new", "plain"} {
			must(tx.InsertRecord(ctx, schema.Name, store.Record{ID: id, Data: []byte(`{"private":true}`)}))
			if id == "old" {
				must(tx.InsertCreateFingerprint(ctx, schema.Name, id, [32]byte{1}))
			}
			must(tx.DeleteRecord(ctx, schema, id, 1))
		}
		tombstones, err := tx.ListTombstones(ctx, schema.Name, 0)
		must(err)
		purgedSeq = tombstones[0].Seq
		return nil
	}))
	cutoff := time.Now().Add(-time.Hour)
	_, err := db.writer.ExecContext(ctx, "UPDATE tombstones SET deleted_at=? WHERE seq=?", stamp(cutoff.Add(-time.Hour)), purgedSeq)
	must(err)
	must(db.PurgeTombstones(ctx, cutoff))
	must(db.PurgeTombstones(ctx, cutoff))
	_, purged, err := changeWatermarks(ctx, db.reader, store.ChangesQuery{Schema: schema, Incremental: true})
	must(err)
	if purged != purgedSeq {
		t.Fatalf("watermark=%d, want %d", purged, purgedSeq)
	}
	must(db.WithTx(ctx, func(tx store.Tx) error {
		tombstones, err := tx.ListTombstones(ctx, schema.Name, 0)
		must(err)
		if len(tombstones) != 2 || tombstones[0].RecordID != "new" || tombstones[1].RecordID != "plain" {
			t.Fatalf("retained tombstones: %+v", tombstones)
		}
		if _, err := tx.CheckCreate(ctx, schema.Name, "old", [32]byte{1}); !errors.Is(err, store.ErrGone) {
			t.Fatalf("purge changed fingerprint retry behavior: %v", err)
		}
		if _, err := tx.CheckCreate(ctx, schema.Name, "old", [32]byte{}); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("purge allowed re-use of a deleted ID: %v", err)
		}
		if _, err := tx.CheckCreate(ctx, schema.Name, "plain", [32]byte{}); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("purge allowed re-use of an ID without fingerprint: %v", err)
		}
		return nil
	}))
}

func TestTombstonePurgeUsesBoundedBatchesAndMonotonicWatermark(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	defer func() { _ = db.Close() }()
	_, err := db.writer.ExecContext(ctx, `INSERT INTO entities(name,status,active_version,created_at,updated_at)
		VALUES('items','active',1,'now','now');
		INSERT INTO tombstones(seq,entity,record_id,data,deleted_at)
		WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<1001)
		SELECT x,'items','id-'||x,'{}','2000-01-01T00:00:00.000000000Z' FROM n;
		UPDATE change_counter SET seq=1001 WHERE id=1`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeTombstones(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	q := store.ChangesQuery{Schema: store.EntitySchema{Name: "items"}, Incremental: true}
	_, purged, err := changeWatermarks(ctx, db.reader, q)
	if err != nil || purged != 1001 {
		t.Fatalf("watermark=%d, err=%v", purged, err)
	}
	var remaining int
	if err := db.reader.QueryRowContext(ctx, "SELECT count(*) FROM tombstones").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("remaining tombstones=%d, err=%v", remaining, err)
	}
	if err := db.PurgeTombstones(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, purged, err = changeWatermarks(ctx, db.reader, q)
	if err != nil || purged != 1001 {
		t.Fatalf("watermark decreased or changed: %d, err=%v", purged, err)
	}
	var retired int
	if err := db.reader.QueryRowContext(ctx, "SELECT count(*) FROM retired_record_ids").Scan(&retired); err != nil || retired != 1001 {
		t.Fatalf("retired IDs=%d, err=%v", retired, err)
	}
}

func TestChangesRejectsCursorAheadOfRestoredCounter(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	defer func() { _ = db.Close() }()
	schema := store.EntitySchema{Name: "items"}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte(`{}`), "hash", ""); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, schema.Name, store.Record{ID: "existing", Data: []byte(`{}`)})
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		since, w int64
	}{
		{name: "since", since: 2},
		{name: "incremental window", since: 1, w: 2},
		{name: "full window", w: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := store.ChangesQuery{Schema: schema, Since: tc.since, W: tc.w, Incremental: tc.since != 0}
			if _, err := db.ListChanges(ctx, q); !errors.Is(err, store.ErrGone) {
				t.Fatalf("expected ErrGone for Since=%d W=%d, got %v", tc.since, tc.w, err)
			}
		})
	}
	page, err := db.ListChanges(ctx, store.ChangesQuery{Schema: schema, Since: 1, W: 1, Incremental: true})
	if err != nil || page.W != 1 || page.More || len(page.Changes) != 0 {
		t.Fatalf("cursor at current counter: %+v, %v", page, err)
	}
}
