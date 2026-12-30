package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

func TestBackupAndRestore(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "live.db")
	backup := filepath.Join(dir, "backup.db")
	live := openMaintenanceTestDB(t, path)
	if _, err := live.writer.ExecContext(ctx, `INSERT INTO record_secrets(entity,record_id,tenant_id,field,mode,version,ciphertext,updated_at) VALUES('items','r1','t1','private','sealed',1,?,?)`, []byte{1, 2, 3}, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if _, err := live.writer.ExecContext(ctx, `INSERT INTO record_secret_recipients(entity,record_id,field,recipient,wrapped_key) VALUES('items','r1','private','alice',?)`, []byte{9, 8}); err != nil {
		t.Fatal(err)
	}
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
	var secret store.Secret
	err = restored.WithTx(ctx, func(tx store.Tx) error {
		var getErr error
		secret, getErr = tx.GetSecret(ctx, "items", "r1", "private")
		return getErr
	})
	if err != nil || string(secret.Ciphertext) != string([]byte{1, 2, 3}) || len(secret.Recipients) != 1 || string(secret.Recipients[0].WrappedKey) != string([]byte{9, 8}) {
		t.Fatalf("restored secret: %+v %v", secret, err)
	}
	state, err = previous.GetSyncState(ctx)
	if err != nil || state != oldSecret {
		t.Fatalf("previous sync secret changed: %v", err)
	}
}

func TestPreservePreviousCopiesIndependentSnapshot(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "live.db")
	live := openMaintenanceTestDB(t, path)
	if err := live.AppendAudit(ctx, store.AuditEntry{ID: "snapshot"}); err != nil {
		t.Fatal(err)
	}
	if err := live.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".bak", []byte("old backup"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := preservePrevious(ctx, path, dir, 0); err != nil {
		t.Fatal(err)
	}
	activeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	backupInfo, err := os.Stat(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(activeInfo, backupInfo) {
		t.Fatal("active database and .bak share an inode")
	}
	backupBefore := readMaintenanceFile(t, path+".bak")
	if err := os.WriteFile(path, []byte("changed active database"), 0600); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backupBefore, readMaintenanceFile(t, path+".bak")) {
		t.Fatal("changing the active database changed .bak")
	}
}

func TestBackupRestoreIncludesAndValidatesBlobs(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	livePath := filepath.Join(dir, "live.db")
	live := openMaintenanceTestDB(t, livePath)
	defer func() { _ = live.Close() }()
	id := "018f47a1-7b2c-7abc-8def-0123456789ab"
	data := []byte("attachment contents")
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	if _, err := live.writer.ExecContext(ctx, "INSERT INTO record_files(id,entity,record_id,field,name,content_type,size,sha256,created_at) VALUES(?,?,?,?,?,?,?,?,?)", id, "notes", "r1", "attachments", "a.txt", "text/plain", len(data), hash, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	filesDir := filepath.Join(dir, "files")
	shard := id[len(id)-2:]
	if err := os.MkdirAll(filepath.Join(filesDir, shard), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filesDir, shard, id), data, 0600); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, "backup.db")
	if err := BackupWithFiles(ctx, livePath, backup, filesDir, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(backup+".files", shard, id)); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("backup blob: %q, %v", got, err)
	}
	targetDir := filepath.Join(dir, "restore-data")
	if err := os.Mkdir(targetDir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(targetDir, "restored.db")
	if err := Restore(ctx, backup, target, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(targetDir, "files", shard, id)); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("restored blob: %q, %v", got, err)
	}
	info, err := os.Stat(filepath.Join(targetDir, "files", shard, id))
	if err != nil || time.Since(info.ModTime()) > time.Minute {
		t.Fatalf("restored mtime: %v, %v", info, err)
	}
	aliasDir := filepath.Join(dir, "aliased-data")
	if err := os.Mkdir(aliasDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(backup+".files", filepath.Join(aliasDir, "files")); err != nil {
		t.Fatal(err)
	}
	aliasDB := filepath.Join(aliasDir, "target.db")
	aliasHandle := openMaintenanceTestDB(t, aliasDB)
	if err := aliasHandle.Close(); err != nil {
		t.Fatal(err)
	}
	aliasOriginal := readMaintenanceFile(t, aliasDB)
	if err := Restore(ctx, backup, aliasDB, 0); err == nil {
		t.Fatal("restore accepted files directory alias")
	}
	if !bytes.Equal(aliasOriginal, readMaintenanceFile(t, aliasDB)) {
		t.Fatal("alias rejection modified destination database")
	}
	if err := os.WriteFile(filepath.Join(backup+".files", shard, id), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	untouched := filepath.Join(dir, "untouched.db")
	untouchedDB := openMaintenanceTestDB(t, untouched)
	defer func() { _ = untouchedDB.Close() }()
	original := readMaintenanceFile(t, untouched)
	if err := os.Remove(filepath.Join(backup+".files", shard, id)); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, backup, untouched, 0); err == nil {
		t.Fatal("restore accepted missing blob")
	}
	if !bytes.Equal(original, readMaintenanceFile(t, untouched)) {
		t.Fatal("missing blob restore modified database")
	}
	if err := os.WriteFile(filepath.Join(backup+".files", shard, id), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, backup, untouched, 0); err == nil {
		t.Fatal("restore accepted corrupt blob")
	}
	if !bytes.Equal(original, readMaintenanceFile(t, untouched)) {
		t.Fatal("corrupt blob restore modified database")
	}
}

func TestCopyBlobsKeepsExistingBlobOnFailure(t *testing.T) {
	dir := t.TempDir()
	const id = "018f47a1-7b2c-7abc-8def-0123456789ab"
	shard := id[len(id)-2:]
	source, destination := filepath.Join(dir, "source"), filepath.Join(dir, "destination")
	for _, root := range []string{source, destination} {
		if err := os.MkdirAll(filepath.Join(root, shard), 0700); err != nil {
			t.Fatal(err)
		}
	}
	original := []byte("keep this old destination content")
	want := []byte("expected replacement blob")
	if err := os.WriteFile(filepath.Join(destination, shard, id), original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, shard, id), []byte("bad replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	b := backupBlob{ID: id, Size: int64(len(want)), SHA256: fmt.Sprintf("%x", sha256.Sum256(want))}
	if err := copyBlobs(t.Context(), source, destination, []backupBlob{b}, true); err == nil {
		t.Fatal("copy accepted mismatched source")
	}
	if got := readMaintenanceFile(t, filepath.Join(destination, shard, id)); !bytes.Equal(got, original) {
		t.Fatalf("existing blob changed: %q", got)
	}
	matches, err := filepath.Glob(filepath.Join(destination, shard, ".*.tmp-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary blobs remain: %v, %v", matches, err)
	}
}

func TestBlobVerificationRejectsFIFO(t *testing.T) {
	dir := t.TempDir()
	const id = "018f47a1-7b2c-7abc-8def-0123456789ab"
	shard := id[len(id)-2:]
	if err := os.MkdirAll(filepath.Join(dir, shard), 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, shard, id), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyBlobs(t.Context(), dir, []backupBlob{{ID: id}}); err == nil {
		t.Fatal("verification accepted FIFO")
	}
}

func TestBackupRetriesMissingBlobAndRejectsExistingFilesDestination(t *testing.T) {
	dir := t.TempDir()
	livePath := filepath.Join(dir, "live.db")
	live := openMaintenanceTestDB(t, livePath)
	defer func() { _ = live.Close() }()
	id := "018f47a1-7b2c-7abc-8def-0123456789ab"
	data := []byte("gone")
	if _, err := live.writer.Exec("INSERT INTO record_files(id,entity,record_id,field,name,content_type,size,sha256,created_at) VALUES(?,?,?,?,?,?,?,?,?)", id, "notes", "r1", "f", "a", "text/plain", len(data), fmt.Sprintf("%x", sha256.Sum256(data)), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if err := BackupWithFiles(t.Context(), livePath, filepath.Join(dir, "missing.db"), filepath.Join(dir, "absent-files"), 0); err == nil {
		t.Fatal("backup accepted missing live blob")
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial database remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.db.files")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial files remain: %v", err)
	}
	dest := filepath.Join(dir, "existing.db")
	if err := os.Mkdir(dest+".files", 0700); err != nil {
		t.Fatal(err)
	}
	if err := BackupWithFiles(t.Context(), livePath, dest, filepath.Join(dir, "absent-files"), 0); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing files destination: %v", err)
	}
}

func TestBackupRetryClearsFilesStateWhenLaterSnapshotHasNoBlobs(t *testing.T) {
	dir := t.TempDir()
	livePath := filepath.Join(dir, "live.db")
	live := openMaintenanceTestDB(t, livePath)
	defer func() { _ = live.Close() }()
	const id = "018f47a1-7b2c-7abc-8def-0123456789ab"
	data := []byte("live file")
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	if _, err := live.writer.Exec("INSERT INTO record_files(id,entity,record_id,field,name,content_type,size,sha256,created_at) VALUES(?,?,?,?,?,?,?,?,?)", id, "notes", "r1", "f", "a", "text/plain", len(data), hash, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	filesDir := filepath.Join(dir, "files")
	shard := id[len(id)-2:]
	if err := os.MkdirAll(filepath.Join(filesDir, shard), 0700); err != nil {
		t.Fatal(err)
	}
	blobPath := filepath.Join(filesDir, shard, id)
	if err := os.WriteFile(blobPath, data, 0600); err != nil {
		t.Fatal(err)
	}

	backup := filepath.Join(dir, "backup.db")
	copies := 0
	err := backupWithFiles(t.Context(), livePath, backup, filesDir, 0, func(ctx context.Context, source, destination string, blobs []backupBlob, preserve bool) error {
		copies++
		// The record and its file disappear while the first copy runs, after
		// it has already staged something.
		if err := copyBlobs(ctx, source, destination, blobs, preserve); err != nil {
			return err
		}
		if _, err := live.writer.ExecContext(ctx, "DELETE FROM record_files WHERE id=?", id); err != nil {
			return err
		}
		return errors.New("the live file changed")
	})
	if err != nil {
		t.Fatal(err)
	}
	if copies != 1 {
		t.Errorf("files copied %d times, want 1", copies)
	}
	if _, err := os.Stat(backup + ".files"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup published stale files directory: %v", err)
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
