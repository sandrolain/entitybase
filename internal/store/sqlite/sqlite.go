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
func (d *DB) migrate(ctx context.Context) error {
	migrations := []string{`CREATE TABLE entities(name TEXT PRIMARY KEY,status TEXT NOT NULL,active_version INTEGER NOT NULL DEFAULT 0,created_at TEXT NOT NULL,updated_at TEXT NOT NULL); CREATE TABLE entity_versions(entity_name TEXT NOT NULL REFERENCES entities(name),version INTEGER NOT NULL,definition_json TEXT NOT NULL,hash TEXT NOT NULL,author TEXT NOT NULL,created_at TEXT NOT NULL,PRIMARY KEY(entity_name,version)); CREATE TABLE audit_logs(id TEXT PRIMARY KEY,action TEXT NOT NULL,entity TEXT NOT NULL,entity_id TEXT NOT NULL,actor TEXT NOT NULL,occurred_at TEXT NOT NULL,details TEXT NOT NULL); CREATE INDEX audit_logs_entity_time ON audit_logs(entity,occurred_at);`}
	if _, err := d.writer.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations(version INTEGER PRIMARY KEY)`); err != nil {
		return mapError(err)
	}
	var current int
	if err := d.writer.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	if current > len(migrations) {
		return fmt.Errorf("database schema version %d is newer than supported version %d", current, len(migrations))
	}
	for i, migration := range migrations {
		version := i + 1
		if version <= current {
			continue
		}
		if _, err := d.writer.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
			return mapError(err)
		}
		_, err := d.writer.ExecContext(ctx, migration)
		if err == nil {
			_, err = d.writer.ExecContext(ctx, "INSERT INTO schema_migrations(version) VALUES(?)", version)
		}
		if err == nil {
			_, err = d.writer.ExecContext(ctx, "COMMIT")
		} else {
			_, rbErr := d.writer.ExecContext(context.Background(), "ROLLBACK")
			if rbErr != nil {
				return errors.Join(mapError(err), mapError(rbErr))
			}
		}
		if err != nil {
			return mapError(err)
		}
	}
	return nil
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
