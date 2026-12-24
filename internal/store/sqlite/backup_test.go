package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sandrolain/entitybase/internal/store"
)

func TestBackupAndRestore(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "live.db")
	backup := filepath.Join(dir, "backup.db")
	live := openMaintenanceTestDB(t, path)
	if err := live.AppendAudit(ctx, store.AuditEntry{ID: "before"}); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, path, backup, 0); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(backup)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("backup permissions: %o", info.Mode().Perm())
	}
	if err := live.AppendAudit(ctx, store.AuditEntry{ID: "after"}); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, path, backup, 0); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwriting backup: %v", err)
	}

	// Copy the main file and WAL while no writes are in progress to
	// reproduce the files left by a server that exited without closing SQLite.
	crashed := filepath.Join(dir, "crashed.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.WriteFile(crashed+suffix, readMaintenanceFile(t, path+suffix), 0600); err != nil {
			t.Fatal(err)
		}
	}
	oldSecret, err := live.GetSyncState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	originalBackup := readMaintenanceFile(t, backup)
	if err := Restore(ctx, backup, crashed, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(originalBackup, readMaintenanceFile(t, backup)) {
		t.Fatal("restore modified its source")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(crashed + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("remaining sidecar %s: %v", suffix, err)
		}
	}
	restored := openMaintenanceTestDB(t, crashed)
	previous := openMaintenanceTestDB(t, crashed+".bak")
	for _, test := range []struct {
		db   *DB
		want int
	}{{restored, 1}, {previous, 2}} {
		audit, err := test.db.ListAudit(ctx, 10)
		if err != nil || len(audit) != test.want || audit[0].ID != "before" {
			t.Fatalf("audit: %+v, %v", audit, err)
		}
	}
	state, err := restored.GetSyncState(ctx)
	if err != nil || state == oldSecret {
		t.Fatalf("restored sync secret was not regenerated: %v", err)
	}
	state, err = previous.GetSyncState(ctx)
	if err != nil || state != oldSecret {
		t.Fatalf("previous sync secret changed: %v", err)
	}
}

func TestMaintenanceRejectsInvalidFiles(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	target := filepath.Join(dir, "live.db")
	live := openMaintenanceTestDB(t, target)
	if err := live.Close(); err != nil {
		t.Fatal(err)
	}
	original := readMaintenanceFile(t, target)
	for _, name := range []string{"missing", "corrupt", "foreign", "too-new", "incomplete", "broken-reference"} {
		t.Run(name, func(t *testing.T) {
			source := filepath.Join(dir, name)
			switch name {
			case "corrupt":
				if err := os.WriteFile(source, []byte("not SQLite"), 0600); err != nil {
					t.Fatal(err)
				}
			case "foreign":
				execMaintenanceSQL(t, source, "CREATE TABLE another_app(id INTEGER PRIMARY KEY)")
			case "too-new", "broken-reference":
				db := openMaintenanceTestDB(t, source)
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				if name == "too-new" {
					execMaintenanceSQL(t, source, "INSERT INTO schema_migrations SELECT max(version)+1 FROM schema_migrations")
				} else {
					execMaintenanceSQL(t, source, "INSERT INTO purged_tombstone_watermarks VALUES('missing','',1)")
				}
			case "incomplete":
				execMaintenanceSQL(t, source, "CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY); INSERT INTO schema_migrations VALUES(1)")
			}
			if err := Restore(t.Context(), source, target, 0); err == nil {
				t.Fatal("restore accepted invalid input")
			}
			if !bytes.Equal(original, readMaintenanceFile(t, target)) {
				t.Fatal("invalid restore modified database")
			}
			if _, err := os.Stat(target + ".bak"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected previous database: %v", err)
			}
		})
	}
	for _, source := range []string{"missing", "corrupt"} {
		if err := Backup(ctx, filepath.Join(dir, source), filepath.Join(dir, "output.db"), 0); err == nil {
			t.Fatal("backup accepted invalid input")
		}
	}
	for _, pattern := range []string{"output.db", ".entitybase-*"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil || len(matches) != 0 {
			t.Fatalf("maintenance left partial files: %v, %v", matches, err)
		}
	}
}

func TestRestoreMigratesOlderSchema(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "v1.db")
	execMaintenanceSQL(t, source, migrationV1+
		"CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY); INSERT INTO schema_migrations VALUES(1);")
	target := filepath.Join(dir, "restored.db")
	if err := Restore(t.Context(), source, target, 0); err != nil {
		t.Fatal(err)
	}
	db := openMaintenanceTestDB(t, target)
	if _, err := db.GetSyncState(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRejectsActiveDatabaseAliases(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "live.db")
	db := openMaintenanceTestDB(t, target)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	backup := target + ".bak"
	if err := os.Link(target, backup); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{target, backup, filepath.Join(dir, "live-link.db"), filepath.Join(dir, "backup-link.db")} {
		t.Run(filepath.Base(source), func(t *testing.T) {
			if source == filepath.Join(dir, "live-link.db") {
				if err := os.Symlink(target, source); err != nil {
					t.Fatal(err)
				}
			} else if source == filepath.Join(dir, "backup-link.db") {
				if err := os.Symlink(backup, source); err != nil {
					t.Fatal(err)
				}
			}
			if err := Restore(t.Context(), source, target, 0); err == nil {
				t.Fatal("restore accepted active database alias")
			}
		})
	}
}

func openMaintenanceTestDB(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(t.Context(), path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func readMaintenanceFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func execMaintenanceSQL(t *testing.T, path, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(context.Background(), query)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}
