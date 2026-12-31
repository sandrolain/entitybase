package sqlite

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
	_ "modernc.org/sqlite"
	driver "modernc.org/sqlite"
	lib "modernc.org/sqlite/lib"
)

type Options struct {
	BusyTimeout  time.Duration
	Synchronous  string
	ReadPoolSize int
}
type DB struct {
	writer, reader *sql.DB
}

func Open(ctx context.Context, path string, o Options) (*DB, error) {
	if o.ReadPoolSize < 1 {
		o.ReadPoolSize = 4
	}
	if o.BusyTimeout == 0 {
		o.BusyTimeout = 5 * time.Second
	}
	if o.Synchronous == "" {
		o.Synchronous = "NORMAL"
	}
	if o.Synchronous != "NORMAL" && o.Synchronous != "FULL" {
		return nil, fmt.Errorf("invalid synchronous mode")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if e != nil {
			return nil, e
		}
		if e = f.Close(); e != nil {
			return nil, e
		}
	}
	base := url.URL{Scheme: "file", Path: path}
	q := url.Values{}
	q.Set("_pragma", "foreign_keys(1)")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", o.BusyTimeout.Milliseconds()))
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous("+o.Synchronous+")")
	base.RawQuery = q.Encode()
	writer, err := sql.Open("sqlite", base.String())
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	r := base
	r.RawQuery = q.Encode() + "&mode=ro"
	reader, err := sql.Open("sqlite", r.String())
	if err != nil {
		if closeErr := writer.Close(); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		return nil, err
	}
	reader.SetMaxOpenConns(o.ReadPoolSize)
	reader.SetMaxIdleConns(o.ReadPoolSize)
	d := &DB{writer: writer, reader: reader}
	if err = d.migrate(ctx); err != nil {
		if closeErr := d.Close(); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		return nil, err
	}
	if err = writer.PingContext(ctx); err != nil {
		if closeErr := d.Close(); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		return nil, mapError(err)
	}
	return d, nil
}
func (d *DB) Close() error {
	a := d.reader.Close()
	b := d.writer.Close()
	if a != nil {
		return a
	}
	return b
}
func (d *DB) Ping(ctx context.Context) error { return mapError(d.reader.PingContext(ctx)) }

var migrations = [...]func(context.Context, *transaction) error{
	func(ctx context.Context, t *transaction) error {
		_, err := t.conn.ExecContext(ctx, migrationV1)
		return mapError(err)
	},
	migrateChanges,
	func(ctx context.Context, t *transaction) error {
		_, err := t.conn.ExecContext(ctx, `CREATE TABLE create_fingerprints(entity TEXT NOT NULL REFERENCES entities(name), record_id TEXT NOT NULL, fingerprint BLOB NOT NULL CHECK(length(fingerprint)=32), PRIMARY KEY(entity,record_id));
			CREATE INDEX idx_tombstones_entity_record ON tombstones(entity,record_id);`)
		return mapError(err)
	},
	migrateSyncState,
	migrateTombstoneRetention,
	migrateTrash,
	migrateFiles,
	migrateWebhooks,
	migrateSchedules,
	migrateSecrets,
}

func (d *DB) migrate(ctx context.Context) error {
	return d.WithTx(ctx, func(tx store.Tx) error {
		t := tx.(*transaction)
		if _, err := t.conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations(version INTEGER PRIMARY KEY)`); err != nil {
			return mapError(err)
		}
		var current int
		if err := t.conn.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&current); err != nil {
			return mapError(err)
		}
		if current > len(migrations) {
			return fmt.Errorf("database schema version %d is newer than supported version %d", current, len(migrations))
		}
		for i := current; i < len(migrations); i++ {
			if err := migrations[i](ctx, t); err != nil {
				return err
			}
			if _, err := t.conn.ExecContext(ctx, "INSERT INTO schema_migrations(version) VALUES(?)", i+1); err != nil {
				return mapError(err)
			}
		}
		return nil
	})
}

const migrationV1 = `CREATE TABLE entities(name TEXT PRIMARY KEY,status TEXT NOT NULL,active_version INTEGER NOT NULL DEFAULT 0,created_at TEXT NOT NULL,updated_at TEXT NOT NULL); CREATE TABLE entity_versions(entity_name TEXT NOT NULL REFERENCES entities(name),version INTEGER NOT NULL,definition_json TEXT NOT NULL,hash TEXT NOT NULL,author TEXT NOT NULL,created_at TEXT NOT NULL,PRIMARY KEY(entity_name,version)); CREATE TABLE audit_logs(id TEXT PRIMARY KEY,action TEXT NOT NULL,entity TEXT NOT NULL,entity_id TEXT NOT NULL,actor TEXT NOT NULL,occurred_at TEXT NOT NULL,details TEXT NOT NULL); CREATE INDEX audit_logs_entity_time ON audit_logs(entity,occurred_at);`

func migrateChanges(ctx context.Context, t *transaction) error {
	_, err := t.conn.ExecContext(ctx, `
		CREATE TABLE change_counter(id INTEGER PRIMARY KEY CHECK(id=1), seq INTEGER NOT NULL CHECK(typeof(seq)='integer' AND seq>=0));
		INSERT INTO change_counter VALUES(1,0);
		CREATE TABLE tombstones(seq INTEGER PRIMARY KEY, entity TEXT NOT NULL, record_id TEXT NOT NULL, tenant_id TEXT, data TEXT NOT NULL, deleted_at TEXT NOT NULL);
		CREATE INDEX idx_tombstones_entity_seq ON tombstones(entity,seq);
		CREATE TEMP TABLE migration_records(entity TEXT NOT NULL, id TEXT NOT NULL, updated_at TEXT NOT NULL);
	`)
	if err != nil {
		return mapError(err)
	}
	rows, err := t.conn.QueryContext(ctx, "SELECT name FROM entities ORDER BY name")
	if err != nil {
		return mapError(err)
	}
	defer func() { _ = rows.Close() }()
	var entities []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return mapError(err)
		}
		entities = append(entities, name)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return mapError(err)
	}
	for _, name := range entities {
		tbl, err := table(name)
		if err != nil {
			return err
		}
		if _, err = t.conn.ExecContext(ctx, "ALTER TABLE "+tbl+" ADD COLUMN change_seq INTEGER NOT NULL DEFAULT 0"); err != nil {
			return mapError(err)
		}
		if _, err = t.conn.ExecContext(ctx, "INSERT INTO migration_records SELECT ?,id,updated_at FROM "+tbl, name); err != nil {
			return mapError(err)
		}
	}
	// Assign one global sequence across all entities, with entity as a tie-breaker.
	if _, err = t.conn.ExecContext(ctx, `
		CREATE TEMP TABLE migration_sequences AS SELECT entity,id,row_number() OVER (ORDER BY updated_at,id,entity) AS seq FROM migration_records;
		CREATE UNIQUE INDEX migration_sequences_key ON migration_sequences(entity,id);
		UPDATE change_counter SET seq=(SELECT coalesce(max(seq),0) FROM migration_sequences) WHERE id=1;
		DROP TABLE migration_records;
	`); err != nil {
		return mapError(err)
	}
	for _, name := range entities {
		tbl, _ := table(name)
		if _, err = t.conn.ExecContext(ctx, "UPDATE "+tbl+" SET change_seq=(SELECT seq FROM migration_sequences WHERE entity=? AND migration_sequences.id="+tbl+".id)", name); err != nil {
			return mapError(err)
		}
		var tenantScoped bool
		if err = t.conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_index_info(?) WHERE seqno=0 AND name='tenant_id')", "idx_time_"+name).Scan(&tenantScoped); err != nil {
			return mapError(err)
		}
		if _, err = t.conn.ExecContext(ctx, changeIndexSQL(name, tbl, tenantScoped)); err != nil {
			return mapError(err)
		}
	}
	_, err = t.conn.ExecContext(ctx, "DROP TABLE migration_sequences")
	return mapError(err)
}

func (d *DB) WithTx(ctx context.Context, fn func(store.Tx) error) (err error) {
	c, e := d.writer.Conn(ctx)
	if e != nil {
		return mapError(e)
	}
	defer func() {
		if closeErr := c.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	if _, e = c.ExecContext(ctx, "BEGIN IMMEDIATE"); e != nil {
		return mapError(e)
	}
	done := false
	defer func() {
		if !done {
			if _, rollbackErr := c.ExecContext(context.Background(), "ROLLBACK"); rollbackErr != nil {
				err = errors.Join(err, mapError(rollbackErr))
				rawErr := c.Raw(func(any) error { return sqldriver.ErrBadConn })
				if rawErr != nil && !errors.Is(rawErr, sqldriver.ErrBadConn) {
					err = errors.Join(err, rawErr)
				}
			}
		}
	}()
	tx := &transaction{conn: c}
	if e = fn(tx); e != nil {
		return e
	}
	if _, e = c.ExecContext(ctx, "COMMIT"); e != nil {
		return mapError(e)
	}
	done = true
	return nil
}

type transaction struct{ conn *sql.Conn }

func (t *transaction) AppendAudit(ctx context.Context, a store.AuditEntry) error {
	if a.OccurredAt.IsZero() {
		a.OccurredAt = time.Now().UTC()
	}
	_, e := t.conn.ExecContext(ctx, "INSERT INTO audit_logs(id,action,entity,entity_id,actor,occurred_at,details) VALUES(?,?,?,?,?,?,?)", a.ID, a.Action, a.Entity, a.EntityID, a.Actor, a.OccurredAt.UTC().Format(time.RFC3339Nano), a.Details)
	return mapError(e)
}
func (d *DB) ListAudit(ctx context.Context, limit int) ([]store.AuditEntry, error) {
	if limit < 1 {
		limit = 100
	}
	rows, e := d.reader.QueryContext(ctx, "SELECT id,action,entity,entity_id,actor,occurred_at,details FROM audit_logs ORDER BY occurred_at,id LIMIT ?", limit)
	if e != nil {
		return nil, mapError(e)
	}
	// Close is a no-op after the explicit Close below; it covers early returns.
	defer func() { _ = rows.Close() }()
	out := []store.AuditEntry{}
	for rows.Next() {
		var a store.AuditEntry
		var stamp string
		if e = rows.Scan(&a.ID, &a.Action, &a.Entity, &a.EntityID, &a.Actor, &stamp, &a.Details); e != nil {
			return nil, mapError(e)
		}
		a.OccurredAt, e = time.Parse(time.RFC3339Nano, stamp)
		if e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	if e = rows.Err(); e != nil {
		closeErr := rows.Close()
		return nil, errors.Join(mapError(e), mapError(closeErr))
	}
	if e = rows.Close(); e != nil {
		return nil, mapError(e)
	}
	return out, nil
}
func (d *DB) AppendAudit(ctx context.Context, a store.AuditEntry) error {
	if a.OccurredAt.IsZero() {
		a.OccurredAt = time.Now().UTC()
	}
	_, err := d.writer.ExecContext(ctx, "INSERT INTO audit_logs(id,action,entity,entity_id,actor,occurred_at,details) VALUES(?,?,?,?,?,?,?)", a.ID, a.Action, a.Entity, a.EntityID, a.Actor, a.OccurredAt.UTC().Format(time.RFC3339Nano), a.Details)
	return mapError(err)
}
func mapError(err error) error {
	if err == nil {
		return nil
	}
	var sqliteErr *driver.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() {
		case lib.SQLITE_CONSTRAINT_UNIQUE, lib.SQLITE_CONSTRAINT_PRIMARYKEY, lib.SQLITE_BUSY, lib.SQLITE_BUSY_RECOVERY, lib.SQLITE_BUSY_SNAPSHOT, lib.SQLITE_BUSY_TIMEOUT, lib.SQLITE_LOCKED, lib.SQLITE_LOCKED_SHAREDCACHE, lib.SQLITE_LOCKED_VTAB:
			return fmt.Errorf("%w: %v", store.ErrConflict, err)
		case lib.SQLITE_CONSTRAINT_FOREIGNKEY:
			return fmt.Errorf("%w: %v", store.ErrReferenced, err)
		}
	}
	return err
}

type readSnapshot struct{ tx *sql.Tx }

func (d *DB) ReadSnapshot(ctx context.Context, fn func(store.ReadSnapshot) error) error {
	tx, err := d.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return mapError(err)
	}
	view := readSnapshot{tx: tx}
	if err := fn(view); err != nil {
		_ = tx.Rollback()
		return err
	}
	return mapError(tx.Commit())
}
func (v readSnapshot) GetEntity(ctx context.Context, name string) (store.EntityVersion, error) {
	return getEntity(ctx, v.tx, name)
}
func (v readSnapshot) GetVisibleRecord(ctx context.Context, schema store.EntitySchema, id string, access *store.Access) (store.Record, error) {
	return getVisibleRecord(ctx, v.tx, schema, id, access)
}
func (v readSnapshot) Match(ctx context.Context, schema store.EntitySchema, id string, access *store.Access, old []byte) (bool, error) {
	return matchRecord(ctx, v.tx, schema, id, access, old, nil)
}
func (v readSnapshot) GetVisibleRecords(ctx context.Context, schema store.EntitySchema, ids []string, access *store.Access) (map[string]store.Record, error) {
	return visibleRecords(ctx, v.tx, schema, ids, access)
}
func (v readSnapshot) Explain(ctx context.Context, q store.FindQuery) ([]string, error) {
	return explainIn(ctx, v.tx, q)
}
func (v readSnapshot) Find(ctx context.Context, q store.FindQuery) (store.Page, error) {
	return findIn(ctx, v.tx, q)
}
