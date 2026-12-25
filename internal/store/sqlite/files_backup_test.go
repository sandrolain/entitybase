package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/files"
)

func TestExistingFilesWithBackupProtectsBlobsUntilBackupRemoved(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	activePath := filepath.Join(dir, "entitybase.db")
	backupPath := activePath + ".bak"
	blobStore, err := files.Open(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blobStore.Close() }()
	blob, err := blobStore.Save(ctx, bytes.NewReader([]byte("x")), 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	blobID := blob.ID
	backupDB, err := Open(ctx, backupPath, Options{ReadPoolSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backupDB.writer.ExecContext(ctx, `INSERT INTO record_files(id,entity,record_id,field,name,content_type,size,sha256,created_at) VALUES(?,?,?,?,?,?,?,?,?)`, blobID, "notes", "r1", "files", "a.txt", "text/plain", 1, fmt.Sprintf("%x", sha256.Sum256([]byte("x"))), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if err := backupDB.Close(); err != nil {
		t.Fatal(err)
	}
	backupBlobPath := filepath.Join(backupPath+".files", blobID[len(blobID)-2:], blobID)
	if err := os.MkdirAll(filepath.Dir(backupBlobPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backupBlobPath, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	live, err := Open(ctx, activePath, Options{ReadPoolSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close() }()
	check := func(ctx context.Context, ids []string) (map[string]bool, error) {
		return live.ExistingFilesWithBackup(ctx, ids, backupPath)
	}
	if _, err := blobStore.Sweep(ctx, time.Now(), check); err != nil {
		t.Fatal(err)
	}
	if _, err := blobStore.Sweep(ctx, time.Now().Add(time.Hour), check); err != nil {
		t.Fatal(err)
	}
	if _, err := blobStore.Open(blobID); err != nil {
		t.Fatalf("backup-only blob was removed: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(backupPath + suffix); !os.IsNotExist(err) {
			t.Fatalf("backup sidecar %s: %v", suffix, err)
		}
	}
	restoredPath := filepath.Join(dir, "restored.db")
	if err := Restore(ctx, backupPath, restoredPath, 0); err != nil {
		t.Fatalf("restore after immutable backup read: %v", err)
	}
	restored, err := Open(ctx, restoredPath, Options{ReadPoolSize: 1})
	if err != nil {
		t.Fatalf("open restored database: %v", err)
	}
	_ = restored.Close()
	if err := os.Remove(backupPath); err != nil {
		t.Fatal(err)
	}
	if _, err := blobStore.Sweep(ctx, time.Now().Add(time.Hour), check); err != nil {
		t.Fatal(err)
	}
	if _, err := blobStore.Sweep(ctx, time.Now().Add(time.Hour), check); err != nil {
		t.Fatal(err)
	}
	if f, err := blobStore.Open(blobID); err == nil {
		_ = f.Close()
		t.Fatal("blob remained after backup removal and expired grace")
	}
}

func TestExistingFilesWithBackupCorruptionDoesNotRemoveBlobs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	active, err := Open(ctx, filepath.Join(dir, "entitybase.db"), Options{ReadPoolSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = active.Close() }()
	backupPath := filepath.Join(dir, "entitybase.db.bak")
	if err := os.WriteFile(backupPath, []byte("corrupt sqlite database"), 0600); err != nil {
		t.Fatal(err)
	}
	blobStore, err := files.Open(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blobStore.Close() }()
	blob, err := blobStore.Save(ctx, bytes.NewReader([]byte("x")), 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	blobID := blob.ID
	check := func(ctx context.Context, ids []string) (map[string]bool, error) {
		return active.ExistingFilesWithBackup(ctx, ids, backupPath)
	}
	_, err = blobStore.Sweep(ctx, time.Now().Add(time.Hour), check)
	if err == nil {
		t.Fatal("corrupt backup was accepted")
	}
	if f, err := blobStore.Open(blobID); err != nil {
		t.Fatalf("blob removed after backup read failure: %v", err)
	} else {
		_ = f.Close()
	}
}

func TestExistingFilesIgnoresBackupWithoutFileTable(t *testing.T) {
	dir := t.TempDir()
	live := openMaintenanceTestDB(t, filepath.Join(dir, "live.db"))
	defer func() { _ = live.Close() }()
	old := filepath.Join(dir, "old.db")
	db := openMaintenanceTestDB(t, old)
	if _, err := db.writer.Exec("DROP TABLE record_files"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := live.ExistingFilesWithBackup(t.Context(), []string{"018f47a1-7b2c-7abc-8def-0123456789ab"}, old); err != nil {
		t.Fatal(err)
	}
}
