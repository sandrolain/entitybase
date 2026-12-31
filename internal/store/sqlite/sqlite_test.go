package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/storetest"
)

func factory(t testing.TB) *DB {
	t.Helper()
	d, e := Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"), Options{ReadPoolSize: 4})
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func TestConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return factory(t) })
}

func TestWebhookOutboxPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "outbox.sqlite")
	db, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	schema := store.EntitySchema{Name: "persistent_hooks"}
	definition := []byte(`{"name":"persistent_hooks","schema":{"type":"object","properties":{"value":{"type":"string"}}},"webhooks":[{"name":"hook","events":["create"],"url":"https://example.test/hook","secretEnv":"HOOK_SECRET"}]}`)
	err = db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, definition, "v1", "test"); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, schema.Name, store.Record{ID: "record", Data: []byte(`{}`), SchemaVersion: 1})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	got, err := db.ListDeliveries(ctx, "pending", 10)
	if err != nil || len(got) != 1 || got[0].Event != "create" || got[0].RecordID != "record" {
		t.Fatalf("persisted delivery: %#v, %v", got, err)
	}
}

func TestPanicRollback(t *testing.T) {
	d := factory(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		_ = d.WithTx(context.Background(), func(tx store.Tx) error {
			_ = tx.AppendAudit(context.Background(), store.AuditEntry{ID: "panic", Action: "x"})
			panic("stop")
		})
	}()
	got, e := d.ListAudit(context.Background(), 10)
	if e != nil || len(got) != 0 {
		t.Fatalf("rollback after panic failed: %v %#v", e, got)
	}
}
func TestConcurrentWrites(t *testing.T) {
	d := factory(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	var wg sync.WaitGroup
	errs := make(chan error, 30)
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- d.WithTx(context.Background(), func(tx store.Tx) error {
				return tx.AppendAudit(context.Background(), store.AuditEntry{ID: fmt.Sprint(i), Action: "x"})
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
}

func TestReadOnlyAndPragmasAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db.sqlite")
	d, e := Open(context.Background(), path, Options{Synchronous: "FULL", ReadPoolSize: 3})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = d.reader.Exec("CREATE TABLE forbidden(x)"); e == nil {
		t.Fatal("read pool accepted write")
	}
	connections := []*sql.Conn{}
	for i := 0; i < 3; i++ {
		c, ce := d.reader.Conn(context.Background())
		if ce != nil {
			t.Fatal(ce)
		}
		connections = append(connections, c)
	}
	defer func() {
		for _, c := range connections {
			if ce := c.Close(); ce != nil {
				t.Error(ce)
			}
		}
	}()
	for _, db := range []*sql.DB{d.writer} {
		var fk int
		if e = db.QueryRow("PRAGMA foreign_keys").Scan(&fk); e != nil {
			t.Fatal(e)
		}
		if fk != 1 {
			t.Fatalf("foreign_keys=%d", fk)
		}
		var syncMode string
		if e = db.QueryRow("PRAGMA synchronous").Scan(&syncMode); e != nil {
			t.Fatal(e)
		}
		if syncMode != "2" {
			t.Fatalf("synchronous=%s", syncMode)
		}
	}
	for _, c := range connections {
		var fk, busy int
		var journal string
		var syncMode int
		if e = c.QueryRowContext(context.Background(), "PRAGMA foreign_keys").Scan(&fk); e != nil {
			t.Fatal(e)
		}
		if e = c.QueryRowContext(context.Background(), "PRAGMA busy_timeout").Scan(&busy); e != nil {
			t.Fatal(e)
		}
		if e = c.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&journal); e != nil {
			t.Fatal(e)
		}
		if e = c.QueryRowContext(context.Background(), "PRAGMA synchronous").Scan(&syncMode); e != nil {
			t.Fatal(e)
		}
		if fk != 1 || busy != 5000 || journal != "wal" || syncMode != 2 {
			t.Fatalf("reader pragma mismatch: fk=%d busy=%d journal=%s sync=%d", fk, busy, journal, syncMode)
		}
	}
	if e = d.Close(); e != nil {
		t.Fatal(e)
	}
	d, e = Open(context.Background(), path, Options{Synchronous: "FULL", ReadPoolSize: 3})
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	var n int
	if e = d.reader.QueryRow("SELECT count(*) FROM schema_migrations").Scan(&n); e != nil {
		t.Fatal(e)
	}
	if n != len(migrations) {
		t.Fatalf("migration count=%d", n)
	}
}

func TestRelativeAndEscapedPaths(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, path := range []string{"relative/db.sqlite", filepath.Join(t.TempDir(), "a b?c#d.sqlite")} {
		d, e := Open(context.Background(), path, Options{})
		if e != nil {
			t.Fatalf("Open(%q): %v", path, e)
		}
		if e = d.Ping(context.Background()); e != nil {
			t.Fatal(e)
		}
		if e = d.Close(); e != nil {
			t.Fatal(e)
		}
	}
}

func TestErrorMappings(t *testing.T) {
	d := factory(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx := context.Background()
	if _, e := d.writer.ExecContext(ctx, "CREATE TABLE parent(id INTEGER PRIMARY KEY); CREATE TABLE child(id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parent(id)); CREATE TABLE unique_values(value TEXT UNIQUE); INSERT INTO unique_values VALUES('x')"); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name, query string
		args        []any
		want        error
	}{{"unique", "INSERT INTO unique_values VALUES(?)", []any{"x"}, store.ErrConflict}, {"foreign key", "INSERT INTO child(parent_id) VALUES(?)", []any{8}, store.ErrReferenced}} {
		_, e := d.writer.ExecContext(ctx, tc.query, tc.args...)
		if !errors.Is(mapError(e), tc.want) {
			t.Fatalf("%s mapping: %v", tc.name, e)
		}
	}
	if got := mapError(errors.New("constraint failed: check")); errors.Is(got, store.ErrConflict) {
		t.Fatalf("unrelated constraint mapped: %v", got)
	}
	path := filepath.Join(t.TempDir(), "busy.sqlite")
	first, e := Open(ctx, path, Options{BusyTimeout: time.Millisecond})
	if e != nil {
		t.Fatal(e)
	}
	second, e := Open(ctx, path, Options{BusyTimeout: time.Millisecond})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = first.writer.ExecContext(ctx, "BEGIN IMMEDIATE"); e != nil {
		t.Fatal(e)
	}
	e = second.WithTx(ctx, func(store.Tx) error { return nil })
	if !errors.Is(e, store.ErrConflict) {
		t.Fatalf("busy mapping: %v", e)
	}
	if _, e = first.writer.ExecContext(ctx, "ROLLBACK"); e != nil {
		t.Fatal(e)
	}
	if e = first.Close(); e != nil {
		t.Fatal(e)
	}
	if e = second.Close(); e != nil {
		t.Fatal(e)
	}
}

func TestChangeMigrationAndReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = legacy.ExecContext(ctx, migrationV1+`
		CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY);
		INSERT INTO schema_migrations VALUES(1);
		INSERT INTO entities VALUES('items','active',1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'),('others','active',1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
		INSERT INTO entity_versions VALUES('items',1,'{}','h','','2026-01-01T00:00:00Z'),('others',1,'{}','h','','2026-01-01T00:00:00Z');
		CREATE TABLE ent_items(id TEXT PRIMARY KEY NOT NULL, tenant_id TEXT NULL, revision INTEGER NOT NULL, schema_version INTEGER NOT NULL, data TEXT NOT NULL CHECK(json_valid(data) AND json_type(data)='object'), invalid_since INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
		CREATE TABLE ent_others(id TEXT PRIMARY KEY NOT NULL, tenant_id TEXT NULL, revision INTEGER NOT NULL, schema_version INTEGER NOT NULL, data TEXT NOT NULL CHECK(json_valid(data) AND json_type(data)='object'), invalid_since INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
		CREATE INDEX idx_time_items ON ent_items(tenant_id,created_at DESC,id);
		CREATE INDEX idx_time_others ON ent_others(created_at DESC,id);
		INSERT INTO ent_items VALUES('b','t',1,1,'{"owner":"alice"}',0,'2026-01-01T00:00:00Z','2026-01-02T00:00:00Z'),('a','t',1,1,'{"owner":"alice"}',0,'2026-01-01T00:00:00Z','2026-01-02T00:00:00Z');
		INSERT INTO ent_others VALUES('a',NULL,1,1,'{"owner":"alice"}',0,'2026-01-01T00:00:00Z','2026-01-02T00:00:00Z'),('z',NULL,1,1,'{"owner":"alice"}',0,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
	`); err != nil {
		_ = legacy.Close()
		t.Fatal(err)
	}
	if err = legacy.Close(); err != nil {
		t.Fatal(err)
	}
	open := func() *DB {
		t.Helper()
		d, err := Open(ctx, path, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := open()
	storetest.CheckChangeMigration(t, d)
	for name, want := range map[string]string{"items": "tenant_id,change_seq", "others": "change_seq"} {
		var columns string
		if err = d.reader.QueryRowContext(ctx, "SELECT group_concat(name, ',') FROM (SELECT name FROM pragma_index_info(?) ORDER BY seqno)", "idx_change_"+name).Scan(&columns); err != nil || columns != want {
			t.Fatalf("change index %s: %q (%v)", name, columns, err)
		}
	}
	if err = d.Close(); err != nil {
		t.Fatal(err)
	}
	d = open()
	storetest.CheckChangeMigration(t, d)
	var deletedSeq int64
	if err = d.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.DeleteRecord(ctx, store.EntitySchema{Name: "items"}, "b", 1); err != nil {
			return err
		}
		tombs, err := tx.ListTombstones(ctx, "items", 4)
		if err != nil {
			return err
		}
		if len(tombs) != 1 || tombs[0].Seq != 5 {
			return fmt.Errorf("unexpected migrated deletion: %+v", tombs)
		}
		deletedSeq = tombs[0].Seq
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = d.Close(); err != nil {
		t.Fatal(err)
	}
	d = open()
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	storetest.CheckChangeReopen(t, d, deletedSeq)
}

func TestSecretsMigrationFromPreviousVersion(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "secrets-migration.sqlite")
	db, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	previous := len(migrations) - 1
	if _, err := db.writer.ExecContext(ctx, "DROP TABLE record_secret_recipients; DROP TABLE record_secrets; DELETE FROM schema_migrations WHERE version>?", previous); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, table := range []string{"record_secrets", "record_secret_recipients"} {
		var count int
		if err := db.reader.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name=?", table).Scan(&count); err != nil || count != 1 {
			t.Fatalf("migration did not create %s: %d %v", table, count, err)
		}
	}
}

// A process exit inside a transaction bypasses WithTx's deferred rollback.
func TestChangeProcessRollback(t *testing.T) {
	ctx := context.Background()
	const pathEnv = "ENTITYBASE_TEST_CHANGE_CRASH_PATH"
	if path := os.Getenv(pathEnv); path != "" {
		d, err := Open(ctx, path, Options{})
		if err != nil {
			t.Fatal(err)
		}
		err = d.WithTx(ctx, func(tx store.Tx) error {
			if err := tx.DeleteRecord(ctx, store.EntitySchema{Name: "items"}, "remaining", 1); err != nil {
				return err
			}
			os.Exit(77)
			return nil
		})
		t.Fatalf("expected process exit: %v", err)
	}
	path := filepath.Join(t.TempDir(), "crash.sqlite")
	d, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, store.EntitySchema{Name: "items"}, []byte(`{}`), "h", ""); err != nil {
			return err
		}
		for _, id := range []string{"remaining", "b"} {
			if err := tx.InsertRecord(ctx, "items", store.Record{ID: id, Data: []byte(`{}`)}); err != nil {
				return err
			}
		}
		return tx.DeleteRecord(ctx, store.EntitySchema{Name: "items"}, "b", 1)
	}); err != nil {
		t.Fatal(err)
	}
	if err = d.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestChangeProcessRollback$")
	cmd.Env = append(os.Environ(), pathEnv+"="+path)
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 77 {
		t.Fatalf("child exit: %v (%s)", err, out)
	}
	d, err = Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	r, err := d.GetRecord(ctx, "items", "remaining")
	if err != nil || r.Seq != 1 {
		t.Fatalf("record after process rollback: %+v (%v)", r, err)
	}
	storetest.CheckChangeReopen(t, d, 3)
}

func TestFingerprintMigrationAndReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v2.sqlite")
	open := func() *DB {
		t.Helper()
		d, err := Open(ctx, path, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	d := open()
	must(d.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, store.EntitySchema{Name: "items"}, []byte(`{}`), "h", "")
		must(err)
		for _, id := range []string{"existing", "deleted"} {
			must(tx.InsertRecord(ctx, "items", store.Record{ID: id, TenantID: "tenant", Data: []byte(`{}`)}))
		}
		return tx.DeleteRecord(ctx, store.EntitySchema{Name: "items"}, "deleted", 1)
	}))
	// Reconstruct v2 with both live records and deletion history.
	_, err := d.writer.ExecContext(ctx, `DROP TABLE trash_records;
		DROP INDEX idx_trash_roots_entity;
		DROP INDEX idx_trash_roots_tenant;
		ALTER TABLE tombstones DROP COLUMN trash_root_group;
		DROP INDEX idx_tombstones_trash_expiry;
		ALTER TABLE tombstones DROP COLUMN trash_expires_at;
		DROP TABLE retired_record_ids;
		DROP INDEX idx_tombstones_deleted_at;
		DROP TABLE sync_state;
		DROP TABLE purged_tombstone_watermarks;
		DROP TABLE create_fingerprints;
		DROP INDEX idx_tombstones_entity_record;
		DROP TABLE outbox;
		DELETE FROM schema_migrations WHERE version>=3`)
	must(err)
	must(d.Close())
	d = open()
	fingerprint := [32]byte{1, 2, 3}
	must(d.WithTx(ctx, func(tx store.Tx) error {
		for _, id := range []string{"existing", "deleted"} {
			if _, err := tx.CheckCreate(ctx, "items", id, fingerprint); !errors.Is(err, store.ErrConflict) {
				t.Fatalf("legacy ID %s: %v", id, err)
			}
		}
		must(tx.InsertRecord(ctx, "items", store.Record{ID: "put", TenantID: "tenant", Data: []byte(`{}`)}))
		return tx.InsertCreateFingerprint(ctx, "items", "put", fingerprint)
	}))
	must(d.Close())
	d = open()
	defer func() { must(d.Close()) }()
	must(d.WithTx(ctx, func(tx store.Tx) error {
		got, err := tx.CheckCreate(ctx, "items", "put", fingerprint)
		must(err)
		if got.ID != "put" || got.TenantID != "tenant" {
			t.Fatal(got)
		}
		must(tx.DeleteRecord(ctx, store.EntitySchema{Name: "items"}, "put", 1))
		return nil
	}))
	must(d.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.CheckCreate(ctx, "items", "put", fingerprint); !errors.Is(err, store.ErrGone) {
			t.Fatal(err)
		}
		return nil
	}))
}

type countedQueries struct {
	querier
	count int
}

func (q *countedQueries) QueryContext(ctx context.Context, sql string, args ...any) (*sql.Rows, error) {
	q.count++
	return q.querier.QueryContext(ctx, sql, args...)
}

func (q *countedQueries) QueryRowContext(ctx context.Context, sql string, args ...any) *sql.Row {
	q.count++
	return q.querier.QueryRowContext(ctx, sql, args...)
}

func TestVisibleRecordsUsesOneStatement(t *testing.T) {
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	schema := store.EntitySchema{
		Name: "customers", TenantScoped: true, Fields: []store.Field{{Name: "owner", Kind: "string"}},
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte(`{}`), "hash", ""); err != nil {
			return err
		}
		for _, record := range []struct{ id, tenant, owner string }{
			{"visible-1", "a", "alice"}, {"visible-2", "a", "alice"},
			{"other-user", "a", "bob"}, {"other-tenant", "b", "alice"},
		} {
			if err := tx.InsertRecord(ctx, schema.Name, store.Record{
				ID: record.id, TenantID: record.tenant, SchemaVersion: 1, Data: fmt.Appendf(nil, `{"owner":%q}`, record.owner),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rule, err := query.ParseRule("owner = $auth.sub")
	if err != nil {
		t.Fatal(err)
	}
	q := &countedQueries{querier: db.reader}
	ids := []string{"visible-1", "other-user", "missing", "other-tenant", "visible-2"}
	got, err := visibleRecords(ctx, q, schema, ids, &store.Access{Tenant: "a", Subject: "alice", Rule: rule})
	if err != nil {
		t.Fatal(err)
	}
	if q.count != 1 || len(got) != 2 || got["visible-1"].ID != "visible-1" || got["visible-2"].ID != "visible-2" {
		t.Fatalf("expected one statement and two visible records, got %d statements and %v", q.count, got)
	}
}
