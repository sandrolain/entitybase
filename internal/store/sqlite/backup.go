package sqlite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sandrolain/entitybase/internal/files"
)

// Backup publishes a consistent snapshot without replacing an existing path.
func Backup(ctx context.Context, source, destination string, timeout time.Duration) error {
	return BackupWithFiles(ctx, source, destination, "", timeout)
}

// BackupWithFiles includes blobs referenced by each database snapshot. A missing
// live blob can mean the server's collector raced the snapshot; retry it.
func BackupWithFiles(ctx context.Context, source, destination, liveFiles string, timeout time.Duration) error {
	return backupWithFiles(ctx, source, destination, liveFiles, timeout, copyBlobs)
}

type copyBlobsFunc func(ctx context.Context, source, destination string, blobs []backupBlob, preserveExisting bool) error

// backupWithFiles takes the copy function so that tests can change the live
// data between a snapshot and its copy.
func backupWithFiles(ctx context.Context, source, destination, liveFiles string, timeout time.Duration, copyFiles copyBlobsFunc) error {
	if _, err := os.Lstat(destination); err == nil {
		return fmt.Errorf("backup destination %q already exists: %w", destination, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	filesDestination := destination + ".files"
	if _, err := os.Lstat(filesDestination); err == nil {
		return fmt.Errorf("backup files destination %q already exists: %w", filesDestination, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".entitybase-backup-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	staged := filepath.Join(dir, "snapshot.db")
	stagedFiles := filepath.Join(dir, "snapshot.files")
	hasFiles := false
	for attempt := 0; attempt < 5; attempt++ {
		hasFiles = false
		_ = os.Remove(staged)
		_ = os.RemoveAll(stagedFiles)
		if err := snapshotFile(ctx, source, staged, timeout, false); err != nil {
			return fmt.Errorf("create backup: %w", err)
		}
		blobs, err := snapshotBlobs(ctx, staged, timeout)
		if err != nil {
			return err
		}
		if len(blobs) == 0 {
			break
		}
		hasFiles = true
		if err := copyFiles(ctx, liveFiles, stagedFiles, blobs, false); err == nil {
			break
		} else if attempt == 4 {
			return fmt.Errorf("copy backup files after 5 snapshots: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if hasFiles {
		if err := os.Chmod(stagedFiles, 0700); err != nil {
			return err
		}
		if err := syncTree(stagedFiles); err != nil {
			return err
		}
		if err := os.Rename(stagedFiles, filesDestination); err != nil {
			return fmt.Errorf("publish backup files: %w", err)
		}
		if err := syncDirectory(filepath.Dir(filesDestination)); err != nil {
			_ = os.RemoveAll(filesDestination)
			return err
		}
	}
	if err := os.Link(staged, destination); err != nil {
		if hasFiles {
			_ = os.RemoveAll(filesDestination)
			_ = syncDirectory(filepath.Dir(filesDestination))
		}
		return fmt.Errorf("publish backup: %w", err)
	}
	if err := syncDirectory(filepath.Dir(destination)); err != nil {
		_ = os.Remove(destination)
		if hasFiles {
			_ = os.RemoveAll(filesDestination)
		}
		return err
	}
	return nil
}

// Restore requires the caller to hold the data directory lock.
func Restore(ctx context.Context, source, destination string, timeout time.Duration) error {
	if err := rejectRestoreSourceAliases(source, destination); err != nil {
		return err
	}
	if err := rejectRestoreFilesAlias(source, destination); err != nil {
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
	blobs, err := snapshotBlobs(ctx, staged, timeout)
	if err != nil {
		return err
	}
	if len(blobs) != 0 {
		if err := verifyBlobs(ctx, source+".files", blobs); err != nil {
			return fmt.Errorf("validate restore files: %w", err)
		}
		if err := copyBlobs(ctx, source+".files", filepath.Join(filepath.Dir(destination), "files"), blobs, true); err != nil {
			return fmt.Errorf("restore files: %w", err)
		}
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

func rejectRestoreFilesAlias(source, destination string) error {
	backupFiles := source + ".files"
	dataFiles := filepath.Join(filepath.Dir(destination), "files")
	a, err := resolvedPath(backupFiles)
	if err != nil {
		return err
	}
	b, err := resolvedPath(dataFiles)
	if err != nil {
		return err
	}
	if a == b {
		return fmt.Errorf("restore files directory %q aliases backup files %q", dataFiles, backupFiles)
	}
	return nil
}

func resolvedPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return filepath.Clean(resolved), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parent, base := filepath.Dir(abs), filepath.Base(abs)
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, base), nil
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

type backupBlob struct {
	ID     string
	Size   int64
	SHA256 string
}

func snapshotBlobs(ctx context.Context, path string, timeout time.Duration) ([]backupBlob, error) {
	db, err := maintenanceDB(path, "ro", timeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, "SELECT id,size,sha256 FROM record_files ORDER BY id")
	if err != nil {
		// Databases made before file support have no record_files table.
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []backupBlob
	for rows.Next() {
		var b backupBlob
		if err := rows.Scan(&b.ID, &b.Size, &b.SHA256); err != nil {
			return nil, err
		}
		if !files.ValidID(b.ID) || b.Size < 0 {
			return nil, fmt.Errorf("invalid file metadata for blob %q", b.ID)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func verifyBlobs(ctx context.Context, dir string, blobs []backupBlob) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, b := range blobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, _ := files.BlobPath(b.ID)
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return fmt.Errorf("blob %s: %w", b.ID, err)
		}
		info, statErr := f.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			if statErr != nil {
				return statErr
			}
			return fmt.Errorf("blob %s is not a regular file", b.ID)
		}
		h := sha256.New()
		n, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
		if n != b.Size || fmt.Sprintf("%x", h.Sum(nil)) != strings.ToLower(b.SHA256) {
			return fmt.Errorf("blob %s size or sha256 mismatch", b.ID)
		}
	}
	return nil
}

func copyBlobs(ctx context.Context, source, destination string, blobs []backupBlob, preserveExisting bool) error {
	if err := os.MkdirAll(destination, 0700); err != nil {
		return err
	}
	src, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenRoot(destination)
	if err != nil {
		return err
	}
	defer func() { _ = dst.Close() }()
	for _, b := range blobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, _ := files.BlobPath(b.ID)
		shard := filepath.Dir(name)
		if err := dst.MkdirAll(shard, 0700); err != nil {
			return err
		}
		if preserveExisting {
			if f, err := dst.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0); err == nil {
				info, statErr := f.Stat()
				h := sha256.New()
				n, e := io.Copy(h, f)
				ce := f.Close()
				if err := errors.Join(statErr, e, ce); err != nil {
					return err
				}
				if !info.Mode().IsRegular() {
					return fmt.Errorf("existing blob %s is not a regular file", b.ID)
				}
				if n == b.Size && fmt.Sprintf("%x", h.Sum(nil)) == strings.ToLower(b.SHA256) {
					continue
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		in, err := src.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return fmt.Errorf("blob %s: %w", b.ID, err)
		}
		info, err := in.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = in.Close()
			if err != nil {
				return err
			}
			return fmt.Errorf("blob %s is not a regular file", b.ID)
		}
		tmp := filepath.Join(shard, fmt.Sprintf(".%s.tmp-%d", filepath.Base(name), time.Now().UnixNano()))
		out, err := dst.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			_ = in.Close()
			return err
		}
		published := false
		defer func() {
			if !published {
				_ = dst.Remove(tmp)
			}
		}()
		h := sha256.New()
		n, e := io.Copy(io.MultiWriter(out, h), in)
		e = errors.Join(e, in.Close(), out.Sync(), out.Close())
		if e == nil && (n != b.Size || fmt.Sprintf("%x", h.Sum(nil)) != strings.ToLower(b.SHA256)) {
			e = fmt.Errorf("blob %s size or sha256 mismatch", b.ID)
		}
		if e != nil {
			return e
		}
		if err := syncRootDir(dst, shard); err != nil {
			return err
		}
		if err := dst.Rename(tmp, name); err != nil {
			return err
		}
		published = true
		if err := syncRootDir(dst, shard); err != nil {
			return err
		}
	}
	return syncRootDir(dst, ".")
}

func syncRootDir(root *os.Root, path string) error {
	d, err := root.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
func syncTree(path string) error {
	r, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	d, err := r.Open(".")
	if err != nil {
		return err
	}
	entries, err := d.ReadDir(-1)
	err = errors.Join(err, d.Close())
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			if err := syncRootDir(r, e.Name()); err != nil {
				return err
			}
		} else {
			f, err := r.Open(e.Name())
			if err != nil {
				return err
			}
			err = errors.Join(f.Sync(), f.Close())
			if err != nil {
				return err
			}
		}
	}
	return syncRootDir(r, ".")
}

// maintenanceDB opens a database without migrating it. The schema is trusted:
// check one that comes from outside with checkUntrustedSchema first.
func maintenanceDB(path, mode string, timeout time.Duration) (*sql.DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	immutable := mode == "ro-immutable"
	if immutable {
		mode = "ro"
	}
	u := url.URL{Scheme: "file", Path: path}
	query := url.Values{
		"mode":    {mode},
		"_pragma": {fmt.Sprintf("busy_timeout(%d)", timeout.Milliseconds())},
	}
	if immutable {
		query.Set("immutable", "1")
	}
	u.RawQuery = query.Encode()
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
		if err := checkUntrustedSchema(ctx, db); err != nil {
			return err
		}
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
	// Build an independent, consistent snapshot before replacing the backup.
	previous := filepath.Join(dir, "previous.db")
	if err := snapshotFile(ctx, path, previous, timeout, false); err != nil {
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
	reference, err := referenceDB(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, reference.Close()) }()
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
