package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

const recordColumns = "id,revision,schema_version,data,created_at,updated_at,invalid_since,tenant_id,change_seq"

func recordScan(row scanner, extra ...any) (store.Record, error) {
	var r store.Record
	var created, updated string
	var tenant sql.NullString
	args := []any{&r.ID, &r.Revision, &r.SchemaVersion, &r.Data, &created, &updated, &r.InvalidSince, &tenant, &r.Seq}
	if err := row.Scan(append(args, extra...)...); err != nil {
		return r, readError(err)
	}
	r.TenantID = tenant.String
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
	seq := r.Seq
	if seq != -1 {
		seq, err = t.nextChangeSeq(ctx)
		if err != nil {
			return err
		}
	}
	if seq == -1 {
		seq = 1
	}
	_, err = t.conn.ExecContext(ctx, "INSERT INTO "+tbl+" ("+recordColumns+") VALUES(?,?,?,?,?,?,?,NULLIF(?, ''),?)", r.ID, r.Revision, r.SchemaVersion, string(r.Data), stamp(r.CreatedAt), stamp(r.UpdatedAt), r.InvalidSince, r.TenantID, seq)
	if err = t.writeError(ctx, entity, err); err != nil {
		return err
	}
	version, err := t.GetEntity(ctx, entity)
	if err != nil {
		return err
	}
	webhooks, err := activeWebhooks(version.Definition)
	if err != nil {
		return err
	}
	if err := t.updateSchedules(ctx, entity, r, webhooks); err != nil {
		return err
	}
	return t.enqueueWebhooks(ctx, entity, "create", r, webhooks)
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
	seq, err := t.nextChangeSeq(ctx)
	if err != nil {
		return err
	}
	result, err := t.conn.ExecContext(ctx, "UPDATE "+tbl+" SET revision=?,schema_version=?,data=?,updated_at=?,invalid_since=?,tenant_id=NULLIF(?, ''),change_seq=? WHERE id=?", expectedRevision+1, r.SchemaVersion, string(r.Data), stamp(r.UpdatedAt), r.InvalidSince, r.TenantID, seq, r.ID)
	if err != nil {
		return t.writeError(ctx, entity, err)
	}
	if err := affected(result, nil); err != nil {
		return err
	}
	version, err := t.GetEntity(ctx, entity)
	if err != nil {
		return err
	}
	webhooks, err := activeWebhooks(version.Definition)
	if err != nil {
		return err
	}
	r.Revision = expectedRevision + 1
	if err := t.updateSchedules(ctx, entity, r, webhooks); err != nil {
		return err
	}
	return t.enqueueWebhooks(ctx, entity, "update", r, webhooks)
}

func (t *transaction) writeError(ctx context.Context, entity string, err error) error {
	mapped := mapError(err)
	if !errors.Is(mapped, store.ErrConflict) {
		return mapped
	}
	var detail string
	if err != nil {
		detail = err.Error()
	}
	marker := "idx_unique_" + entity + "_"
	pos := strings.Index(detail, marker)
	if pos < 0 {
		return mapped
	}
	tail := detail[pos+len(marker):]
	end := 0
	for end < len(tail) && tail[end] >= '0' && tail[end] <= '9' {
		end++
	}
	if end == 0 {
		return mapped
	}
	idx := 0
	for _, c := range tail[:end] {
		idx = idx*10 + int(c-'0')
	}
	var raw []byte
	if e := t.conn.QueryRowContext(ctx, "SELECT v.definition_json FROM entities e JOIN entity_versions v ON v.entity_name=e.name AND v.version=e.active_version WHERE e.name=?", entity).Scan(&raw); e != nil {
		return mapped
	}
	var def struct {
		Unique [][]string `json:"unique"`
	}
	if json.Unmarshal(raw, &def) != nil || idx >= len(def.Unique) {
		return mapped
	}
	return &store.UniqueViolation{Fields: append([]string(nil), def.Unique[idx]...)}
}

// nextChangeSeq runs under BEGIN IMMEDIATE. The counter and its changes
// commit together; a rolled-back allocation is provisional.
func (t *transaction) nextChangeSeq(ctx context.Context) (int64, error) {
	var seq int64
	err := t.conn.QueryRowContext(ctx, "UPDATE change_counter SET seq=seq+1 WHERE id=1 RETURNING seq").Scan(&seq)
	return seq, mapError(err)
}

func (t *transaction) ListTombstones(ctx context.Context, entity string, after int64) ([]store.Tombstone, error) {
	if _, err := t.GetEntity(ctx, entity); err != nil {
		return nil, err
	}
	rows, err := t.conn.QueryContext(ctx, "SELECT seq,entity,record_id,tenant_id,data,deleted_at,trash_expires_at IS NOT NULL FROM tombstones WHERE entity=? AND seq>? ORDER BY seq", entity, after)
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.Tombstone{}
	for rows.Next() {
		var ts store.Tombstone
		var tenant sql.NullString
		var deleted string
		if err = rows.Scan(&ts.Seq, &ts.Entity, &ts.RecordID, &tenant, &ts.Data, &deleted, &ts.InTrash); err != nil {
			return nil, mapError(err)
		}
		ts.TenantID = tenant.String
		ts.DeletedAt, err = time.Parse(time.RFC3339Nano, deleted)
		if err != nil {
			return nil, err
		}
		out = append(out, ts)
	}
	return out, mapError(rows.Err())
}

func (t *transaction) SetRecordInvalid(ctx context.Context, entity, id string, version int) error {
	if version < 0 {
		return fmt.Errorf("invalid version")
	}
	old, err := t.GetRecord(ctx, entity, id)
	if err != nil {
		return err
	}
	if old.InvalidSince == version {
		return nil
	}
	seq, err := t.nextChangeSeq(ctx)
	if err != nil {
		return err
	}
	tbl, _ := table(entity)
	result, err := t.conn.ExecContext(ctx, "UPDATE "+tbl+" SET invalid_since=?,change_seq=? WHERE id=?", version, seq, id)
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

// Match evaluates access against the record visible in the current transaction.
func (t *transaction) Match(ctx context.Context, schema store.EntitySchema, id string, access *store.Access, old []byte) (bool, error) {
	return t.matchRecord(ctx, schema, id, access, old, nil)
}

func (t *transaction) MatchReference(ctx context.Context, schema store.EntitySchema, id string, tenant *string, access *store.Access) (bool, error) {
	matched, err := t.matchRecord(ctx, schema, id, access, nil, tenant)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return matched, err
}

func (t *transaction) matchRecord(ctx context.Context, schema store.EntitySchema, id string, access *store.Access, old []byte, tenant *string) (bool, error) {
	return matchRecord(ctx, t.conn, schema, id, access, old, tenant)
}

func matchRecord(ctx context.Context, q querier, schema store.EntitySchema, id string, access *store.Access, old []byte, tenant *string) (bool, error) {
	if err := validateSchema(schema); err != nil {
		return false, err
	}
	tbl, _ := table(schema.Name)
	where, args, err := (compiler{ctx: ctx, db: q}).compileAccess(schema, access, old)
	if err != nil {
		return false, err
	}
	if _, err = getEntity(ctx, q, schema.Name); err != nil {
		return false, err
	}
	if tenant != nil {
		where = "(" + where + ") AND tenant_id IS NULLIF(?, '')"
		args = append(args, *tenant)
	}
	var match bool
	err = q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+tbl+" WHERE id=? AND ("+where+"))", append([]any{id}, args...)...).Scan(&match)
	return match, mapError(err)
}

func getVisibleRecord(ctx context.Context, q querier, schema store.EntitySchema, id string, access *store.Access) (store.Record, error) {
	if err := validateSchema(schema); err != nil {
		return store.Record{}, err
	}
	tbl, _ := table(schema.Name)
	where, args, err := (compiler{ctx: ctx, db: q}).compileAccess(schema, access, nil)
	if err != nil {
		return store.Record{}, err
	}
	return recordScan(q.QueryRowContext(ctx, "SELECT "+recordColumns+" FROM "+tbl+" WHERE id=? AND ("+where+")", append([]any{id}, args...)...))
}
func (d *DB) GetVisibleRecord(ctx context.Context, schema store.EntitySchema, id string, access *store.Access) (store.Record, error) {
	var record store.Record
	err := d.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		var err error
		record, err = view.GetVisibleRecord(ctx, schema, id, access)
		return err
	})
	return record, err
}

func (t *transaction) GetVisibleRecord(ctx context.Context, schema store.EntitySchema, id string, access *store.Access) (store.Record, error) {
	return getVisibleRecord(ctx, t.conn, schema, id, access)
}

func visibleRecords(ctx context.Context, q querier, schema store.EntitySchema, ids []string, access *store.Access) (map[string]store.Record, error) {
	out := make(map[string]store.Record, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > 1000 {
		return nil, fmt.Errorf("too many related records")
	}
	if err := validateSchema(schema); err != nil {
		return nil, err
	}
	tbl, _ := table(schema.Name)
	where, accessArgs, err := (compiler{ctx: ctx, db: q}).compileAccess(schema, access, nil)
	if err != nil {
		return nil, err
	}
	args := make([]any, 0, len(ids)+len(accessArgs))
	marks := make([]string, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args = append(args, id)
	}
	rows, err := q.QueryContext(ctx, "SELECT "+recordColumns+" FROM "+tbl+" WHERE id IN ("+strings.Join(marks, ",")+") AND ("+where+")", append(args, accessArgs...)...)
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		rec, e := recordScan(rows)
		if e != nil {
			return nil, e
		}
		out[rec.ID] = rec
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err)
	}
	return out, mapError(rows.Close())
}
func (d *DB) GetVisibleRecords(ctx context.Context, schema store.EntitySchema, ids []string, access *store.Access) (map[string]store.Record, error) {
	var records map[string]store.Record
	err := d.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		var err error
		records, err = view.GetVisibleRecords(ctx, schema, ids, access)
		return err
	})
	return records, err
}
func (t *transaction) GetVisibleRecords(ctx context.Context, schema store.EntitySchema, ids []string, access *store.Access) (map[string]store.Record, error) {
	return visibleRecords(ctx, t.conn, schema, ids, access)
}

// CheckCreate runs inside the same writer transaction as the subsequent insert.
func (t *transaction) CheckCreate(ctx context.Context, entity, id string, fingerprint [32]byte) (store.Record, error) {
	var saved []byte
	err := t.conn.QueryRowContext(ctx, "SELECT fingerprint FROM create_fingerprints WHERE entity=? AND record_id=?", entity, id).Scan(&saved)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return store.Record{}, mapError(err)
	}
	if err == nil {
		if !bytes.Equal(saved, fingerprint[:]) {
			return store.Record{}, store.ErrConflict
		}
		rec, err := t.GetRecord(ctx, entity, id)
		if errors.Is(err, store.ErrNotFound) {
			return store.Record{}, store.ErrGone
		}
		return rec, err
	}
	if _, err := t.GetRecord(ctx, entity, id); err == nil {
		return store.Record{}, store.ErrConflict
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.Record{}, err
	}
	var deleted bool
	err = t.conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tombstones WHERE entity=? AND record_id=?
 UNION ALL SELECT 1 FROM retired_record_ids WHERE entity=? AND record_id=?)`, entity, id, entity, id).Scan(&deleted)
	if err != nil {
		return store.Record{}, mapError(err)
	}
	if deleted {
		return store.Record{}, store.ErrConflict
	}
	return store.Record{}, store.ErrNotFound
}

func (t *transaction) InsertCreateFingerprint(ctx context.Context, entity, id string, fingerprint [32]byte) error {
	_, err := t.conn.ExecContext(ctx, "INSERT INTO create_fingerprints(entity,record_id,fingerprint) VALUES(?,?,?)", entity, id, fingerprint[:])
	return mapError(err)
}

func (t *transaction) MatchProposed(ctx context.Context, schema store.EntitySchema, tenant string, data []byte, access *store.Access, old []byte) (bool, error) {
	if err := validateSchema(schema); err != nil {
		return false, err
	}
	where, args, err := (compiler{ctx: ctx, db: t.conn}).compileScopedAccess(schema, access, old, false, true)
	if err != nil {
		return false, err
	}
	tbl, _ := table(schema.Name)
	var matched bool
	err = t.conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM (SELECT ? AS data, NULLIF(?, '') AS tenant_id) AS "+tbl+" WHERE ("+where+"))", append([]any{string(data), tenant}, args...)...).Scan(&matched)
	return matched, mapError(err)
}
