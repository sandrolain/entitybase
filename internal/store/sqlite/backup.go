package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// Backup publishes a consistent snapshot without replacing an existing path.
func Backup(ctx context.Context, source, destination string, timeout time.Duration) error {
	if _, err := os.Lstat(destination); err == nil {
		return fmt.Errorf("backup destination %q already exists: %w", destination, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".entitybase-backup-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	staged := filepath.Join(dir, "snapshot.db")
	if err := snapshotFile(ctx, source, staged, timeout, false); err != nil {
		return fmt.Errorf("create backup: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Link(staged, destination); err != nil {
		return fmt.Errorf("publish backup: %w", err)
	}
	return syncDirectory(filepath.Dir(destination))
}

// Restore requires the caller to hold the data directory lock.
func Restore(ctx context.Context, source, destination string, timeout time.Duration) error {
	if err := rejectRestoreSourceAliases(source, destination); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".entitybase-restore-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	staged := filepath.Join(dir, "restore.db")
	if err := snapshotFile(ctx, source, staged, timeout, true); err != nil {
		return fmt.Errorf("read restore source: %w", err)
	}
	if err := prepareRestore(ctx, staged, timeout); err != nil {
		return fmt.Errorf("validate and prepare restore: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := preservePrevious(ctx, destination, dir, timeout); err != nil {
		return fmt.Errorf("preserve previous database: %w", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.Remove(destination + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove old SQLite sidecar: %w", err)
		}
	}
	if err := os.Rename(staged, destination); err != nil {
		return fmt.Errorf("replace database: %w", err)
	}
	return syncDirectories(filepath.Dir(staged), filepath.Dir(destination))
}

func rejectRestoreSourceAliases(source, destination string) error {
	sourceInfo, err := os.Stat(source)
	if err != nil {
		return err
	}
	for _, protected := range []string{destination, destination + ".bak"} {
		protectedInfo, err := os.Stat(protected)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if os.SameFile(sourceInfo, protectedInfo) {
			return fmt.Errorf("restore source %q is the active database or its backup", source)
		}
	}
	return nil
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func syncDirectories(paths ...string) error {
	seen := make(map[string]struct{}, len(paths))
	var err error
	for _, path := range paths {
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		err = errors.Join(err, syncDirectory(path))
	}
	return err
}

func maintenanceDB(path, mode string, timeout time.Duration) (*sql.DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	u := url.URL{Scheme: "file", Path: path}
	u.RawQuery = url.Values{
		"mode":    {mode},
		"_pragma": {fmt.Sprintf("busy_timeout(%d)", timeout.Milliseconds()), "trusted_schema(OFF)"},
	}.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func snapshotFile(ctx context.Context, source, staged string, timeout time.Duration, validate bool) (err error) {
	db, err := maintenanceDB(source, "ro", timeout)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if validate {
		if err := checkIntegrity(ctx, db); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	absolute, err := filepath.Abs(staged)
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", absolute); err != nil {
		return err
	}
	// VACUUM INTO leaves syncing the output file to its caller.
	return f.Sync()
}

func preservePrevious(ctx context.Context, path, dir string, timeout time.Duration) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("database path %q is not a regular file", path)
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			if err := checkpointPrevious(ctx, path, timeout); err != nil {
				return err
			}
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// Keep the main file in place until the replacement rename succeeds.
	previous := filepath.Join(dir, "previous.db")
	if err := os.Link(path, previous); err != nil {
		return err
	}
	if err := syncDirectory(dir); err != nil {
		return err
	}
	if err := os.Rename(previous, path+".bak"); err != nil {
		return err
	}
	return syncDirectories(dir, filepath.Dir(path))
}

func checkpointPrevious(ctx context.Context, path string, timeout time.Duration) error {
	db, err := maintenanceDB(path, "rw", timeout)
	if err != nil {
		return err
	}
	var mode string
	err = db.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode)
	if err := errors.Join(err, db.Close()); err != nil {
		return err
	}
	if mode != "delete" {
		return fmt.Errorf("could not checkpoint previous database (journal mode %q)", mode)
	}
	return nil
}

func checkIntegrity(ctx context.Context, db *sql.DB) error {
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("SQLite integrity check failed: %s", result)
	}
	var violations int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		return err
	}
	if violations != 0 {
		return fmt.Errorf("SQLite foreign key check found %d violations", violations)
	}
	return nil
}

func prepareRestore(ctx context.Context, path string, timeout time.Duration) (err error) {
	db, err := maintenanceDB(path, "rw", timeout)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var count, first, last int
	if err := db.QueryRowContext(ctx, "SELECT count(*), coalesce(min(version),0), coalesce(max(version),0) FROM schema_migrations").Scan(&count, &first, &last); err != nil {
		return fmt.Errorf("read entitybase schema version: %w", err)
	}
	if first != 1 || count != last || last > len(migrations) {
		return fmt.Errorf("unsupported entitybase schema version (first %d, last %d, count %d)", first, last, count)
	}
	if err := (&DB{writer: db}).migrate(ctx); err != nil {
		return err
	}
	if err := checkRestoreSchema(ctx, db); err != nil {
		return err
	}
	if err := checkRecordTables(ctx, db); err != nil {
		return err
	}
	var seq int64
	if err := db.QueryRowContext(ctx, "SELECT seq FROM change_counter WHERE id=1").Scan(&seq); err != nil {
		return err
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "UPDATE sync_state SET hmac_secret=? WHERE id=1", secret[:]); err != nil {
		return err
	}
	state, err := getSyncState(ctx, db)
	if err != nil {
		return err
	}
	if state.HMACSecret != secret {
		return fmt.Errorf("could not replace sync secret")
	}
	return checkIntegrity(ctx, db)
}

func checkRestoreSchema(ctx context.Context, db *sql.DB) (err error) {
	reference, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return err
	}
	reference.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, reference.Close()) }()
	if err := (&DB{writer: reference}).migrate(ctx); err != nil {
		return err
	}
	rows, err := reference.QueryContext(ctx, "SELECT type, name, sql FROM sqlite_schema WHERE sql IS NOT NULL")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind, name, expected, actual string
		if err := rows.Scan(&kind, &name, &expected); err != nil {
			return err
		}
		err := db.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type=? AND name=?", kind, name).Scan(&actual)
		if err != nil || actual != expected {
			return fmt.Errorf("invalid entitybase %s %q", kind, name)
		}
	}
	return rows.Err()
}

func checkRecordTables(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	rows, err := conn.QueryContext(ctx, "SELECT name FROM entities")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		tbl, err := table(name)
		if err != nil {
			return err
		}
		records, err := conn.QueryContext(ctx, "SELECT id,tenant_id,revision,schema_version,data,invalid_since,created_at,updated_at,change_seq FROM "+tbl+" LIMIT 0")
		if err != nil {
			return fmt.Errorf("invalid record table for %q: %w", name, err)
		}
		if err := records.Close(); err != nil {
			return err
		}
	}
	return rows.Err()
}
