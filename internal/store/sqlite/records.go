package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

const recordColumns = "id,revision,schema_version,data,created_at,updated_at,invalid_since"

func recordScan(row scanner, extra ...any) (store.Record, error) {
	var r store.Record
	var created, updated string
	args := []any{&r.ID, &r.Revision, &r.SchemaVersion, &r.Data, &created, &updated, &r.InvalidSince}
	if err := row.Scan(append(args, extra...)...); err != nil {
		return r, readError(err)
	}
	var err error
	r.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return r, err
	}
	r.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	return r, err
}
func getRecord(ctx context.Context, q querier, entity, id string) (store.Record, error) {
	tbl, err := table(entity)
	if err != nil {
		return store.Record{}, err
	}
	if _, err = getEntity(ctx, q, entity); err != nil {
		return store.Record{}, err
	}
	return recordScan(q.QueryRowContext(ctx, "SELECT "+recordColumns+" FROM "+tbl+" WHERE id=?", id))
}
func (d *DB) GetRecord(ctx context.Context, entity, id string) (store.Record, error) {
	return getRecord(ctx, d.reader, entity, id)
}
func (t *transaction) GetRecord(ctx context.Context, entity, id string) (store.Record, error) {
	return getRecord(ctx, t.conn, entity, id)
}
func (t *transaction) InsertRecord(ctx context.Context, entity string, r store.Record) error {
	tbl, err := table(entity)
	if err != nil {
		return err
	}
	if _, err = t.GetEntity(ctx, entity); err != nil {
		return err
	}
	if r.Revision == 0 {
		r.Revision = 1
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = r.CreatedAt
	}
	_, err = t.conn.ExecContext(ctx, "INSERT INTO "+tbl+" ("+recordColumns+") VALUES(?,?,?,?,?,?,?)", r.ID, r.Revision, r.SchemaVersion, string(r.Data), stamp(r.CreatedAt), stamp(r.UpdatedAt), r.InvalidSince)
	return mapError(err)
}
func affected(result sql.Result, err error) error {
	if err != nil {
		return mapError(err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return mapError(err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}
func (t *transaction) UpdateRecord(ctx context.Context, entity string, r store.Record, expectedRevision int) error {
	old, err := t.GetRecord(ctx, entity, r.ID)
	if err != nil {
		return err
	}
	if old.Revision != expectedRevision {
		return store.ErrConflict
	}
	tbl, _ := table(entity)
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = time.Now()
	}
	result, err := t.conn.ExecContext(ctx, "UPDATE "+tbl+" SET revision=?,schema_version=?,data=?,updated_at=?,invalid_since=? WHERE id=?", expectedRevision+1, r.SchemaVersion, string(r.Data), stamp(r.UpdatedAt), r.InvalidSince, r.ID)
	return affected(result, err)
}
func (t *transaction) DeleteRecord(ctx context.Context, entity, id string, expectedRevision int) error {
	old, err := t.GetRecord(ctx, entity, id)
	if err != nil {
		return err
	}
	if expectedRevision != 0 && old.Revision != expectedRevision {
		return store.ErrConflict
	}
	tbl, _ := table(entity)
	result, err := t.conn.ExecContext(ctx, "DELETE FROM "+tbl+" WHERE id=?", id)
	return affected(result, err)
}
func (t *transaction) SetRecordInvalid(ctx context.Context, entity, id string, version int) error {
	tbl, err := table(entity)
	if err != nil {
		return err
	}
	if _, err = t.GetEntity(ctx, entity); err != nil {
		return err
	}
	if version < 0 {
		return fmt.Errorf("invalid version")
	}
	result, err := t.conn.ExecContext(ctx, "UPDATE "+tbl+" SET invalid_since=? WHERE id=?", version, id)
	return affected(result, err)
}
func (t *transaction) ScanRecords(ctx context.Context, entity string, fn func(store.Record) error) error {
	return scanRecords(ctx, t.conn, entity, fn)
}

// ScanRecords visits a consistent snapshot using the read pool.
func (d *DB) ScanRecords(ctx context.Context, entity string, fn func(store.Record) error) error {
	tx, err := d.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return mapError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = scanRecords(ctx, tx, entity, fn); err != nil {
		return err
	}
	return mapError(tx.Commit())
}
func scanRecords(ctx context.Context, q querier, entity string, fn func(store.Record) error) error {
	tbl, err := table(entity)
	if err != nil {
		return err
	}
	if _, err = getEntity(ctx, q, entity); err != nil {
		return err
	}
	const size = 200
	var last any
	for {
		rows, err := q.QueryContext(ctx, "SELECT "+recordColumns+" FROM "+tbl+" WHERE (? IS NULL OR id>?) ORDER BY id LIMIT ?", last, last, size)
		if err != nil {
			return mapError(err)
		}
		batch := make([]store.Record, 0, size)
		bytes := 0
		truncated := false
		for rows.Next() {
			r, e := recordScan(rows)
			if e != nil {
				_ = rows.Close()
				return e
			}
			if len(batch) > 0 && bytes+len(r.Data) > pageDataLimit {
				truncated = true
				break
			}
			bytes += len(r.Data)
			batch = append(batch, r)
		}
		err = rows.Err()
		closeErr := rows.Close()
		if err != nil {
			return mapError(err)
		}
		if closeErr != nil {
			return mapError(closeErr)
		}
		for _, r := range batch {
			if err = fn(r); err != nil {
				return err
			}
			last = r.ID
		}
		if len(batch) < size && !truncated {
			return nil
		}
	}
}
