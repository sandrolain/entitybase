package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

func migrateFiles(ctx context.Context, t *transaction) error {
	_, err := t.conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS record_files(
		id TEXT PRIMARY KEY, entity TEXT NOT NULL, record_id TEXT NOT NULL, field TEXT NOT NULL,
		name TEXT NOT NULL, content_type TEXT NOT NULL, size INTEGER NOT NULL, sha256 TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_record_files_record ON record_files(entity,record_id,field,id);`)
	return mapError(err)
}

type fileQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const fileColumns = "id,entity,record_id,field,name,content_type,size,sha256,created_at"

func scanFile(row scanner) (store.File, error) {
	var f store.File
	var created string
	if err := row.Scan(&f.ID, &f.Entity, &f.RecordID, &f.Field, &f.Name, &f.ContentType, &f.Size, &f.SHA256, &created); err != nil {
		return f, mapError(err)
	}
	var err error
	f.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	return f, err
}

func listFiles(ctx context.Context, db fileQuerier, entity, recordID string) ([]store.File, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+fileColumns+" FROM record_files WHERE entity=? AND record_id=? ORDER BY field,id", entity, recordID)
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.File{}
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, mapError(rows.Err())
}

func getFile(ctx context.Context, db fileQuerier, entity, recordID, id string) (store.File, error) {
	f, err := scanFile(db.QueryRowContext(ctx, "SELECT "+fileColumns+" FROM record_files WHERE entity=? AND record_id=? AND id=?", entity, recordID, id))
	if err == sql.ErrNoRows {
		return store.File{}, store.ErrNotFound
	}
	return f, err
}

func (d *DB) ListFiles(ctx context.Context, entity, recordID string) ([]store.File, error) {
	return listFiles(ctx, d.reader, entity, recordID)
}
func (v readSnapshot) ListFiles(ctx context.Context, entity, recordID string) ([]store.File, error) {
	return listFiles(ctx, v.tx, entity, recordID)
}
func (t *transaction) ListFiles(ctx context.Context, entity, recordID string) ([]store.File, error) {
	return listFiles(ctx, t.conn, entity, recordID)
}
func (d *DB) GetFile(ctx context.Context, entity, recordID, id string) (store.File, error) {
	return getFile(ctx, d.reader, entity, recordID, id)
}
func (v readSnapshot) GetFile(ctx context.Context, entity, recordID, id string) (store.File, error) {
	return getFile(ctx, v.tx, entity, recordID, id)
}
func (t *transaction) GetFile(ctx context.Context, entity, recordID, id string) (store.File, error) {
	return getFile(ctx, t.conn, entity, recordID, id)
}

func (t *transaction) AddFile(ctx context.Context, f store.File) error {
	if _, err := t.GetRecord(ctx, f.Entity, f.RecordID); err != nil {
		return err
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = time.Now().UTC()
	}
	_, err := t.conn.ExecContext(ctx, "INSERT INTO record_files("+fileColumns+") VALUES(?,?,?,?,?,?,?,?,?)", f.ID, f.Entity, f.RecordID, f.Field, f.Name, f.ContentType, f.Size, f.SHA256, f.CreatedAt.UTC().Format(time.RFC3339Nano))
	return mapError(err)
}

func (t *transaction) RemoveFile(ctx context.Context, entity, recordID, id string) error {
	result, err := t.conn.ExecContext(ctx, "DELETE FROM record_files WHERE entity=? AND record_id=? AND id=?", entity, recordID, id)
	return affected(result, err)
}

func (d *DB) ExistingFiles(ctx context.Context, ids []string) (map[string]bool, error) {
	return existingFileIDs(ctx, d.reader, ids)
}

// ExistingFilesWithBackup reports IDs present in either the live database or
// an optional immutable restore backup. Older backups without record_files
// are treated as having no files.
func (d *DB) ExistingFilesWithBackup(ctx context.Context, ids []string, backupPath string) (map[string]bool, error) {
	out, err := existingFileIDs(ctx, d.reader, ids)
	if err != nil {
		return nil, err
	}
	if backupPath == "" {
		return out, nil
	}
	if _, err := os.Stat(backupPath); errors.Is(err, os.ErrNotExist) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	backup, err := maintenanceDB(backupPath, "ro-immutable", 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = backup.Close() }()
	fromBackup, err := existingFileIDs(ctx, backup, ids)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return out, nil
		}
		return nil, err
	}
	for id, exists := range fromBackup {
		out[id] = out[id] || exists
	}
	return out, nil
}

func existingFileIDs(ctx context.Context, db fileQuerier, ids []string) (map[string]bool, error) {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = false
	}
	return existingFileIDsInto(ctx, db, ids, out)
}

func existingFileIDsInto(ctx context.Context, db fileQuerier, ids []string, out map[string]bool) (map[string]bool, error) {
	for start := 0; start < len(ids); start += 500 {
		end := min(start+500, len(ids))
		chunk := ids[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := db.QueryContext(ctx, "SELECT id FROM record_files WHERE id IN ("+placeholders+")", args...)
		if err != nil {
			return nil, mapError(err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, mapError(err)
			}
			out[id] = true
		}
		if err := mapError(rows.Err()); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := mapError(rows.Close()); err != nil {
			return nil, err
		}
	}
	return out, nil
}
