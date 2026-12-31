package sqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

func migrateTrash(ctx context.Context, t *transaction) error {
	_, err := t.conn.ExecContext(ctx, `
		ALTER TABLE tombstones ADD COLUMN trash_expires_at TEXT;
		ALTER TABLE tombstones ADD COLUMN trash_root_group TEXT;
		CREATE TABLE trash_records(
			seq INTEGER PRIMARY KEY REFERENCES tombstones(seq) ON DELETE CASCADE,
			group_id TEXT NOT NULL,
			is_root INTEGER NOT NULL,
			revision INTEGER NOT NULL,
			schema_version INTEGER NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			invalid_since INTEGER NOT NULL
		);
		CREATE INDEX idx_trash_records_group ON trash_records(group_id,seq);
		CREATE UNIQUE INDEX idx_trash_roots_group ON trash_records(group_id) WHERE is_root=1;
		CREATE INDEX idx_tombstones_trash_expiry ON tombstones(trash_expires_at) WHERE trash_expires_at IS NOT NULL;
		CREATE INDEX idx_trash_roots_entity ON tombstones(entity,deleted_at,trash_root_group) WHERE trash_root_group IS NOT NULL;
		CREATE INDEX idx_trash_roots_tenant ON tombstones(entity,tenant_id,deleted_at,trash_root_group) WHERE trash_root_group IS NOT NULL;
		CREATE TRIGGER clear_trash_record AFTER DELETE ON trash_records BEGIN
			UPDATE tombstones SET data='{}', trash_expires_at=NULL, trash_root_group=NULL WHERE seq=OLD.seq;
		END;
	`)
	return mapError(err)
}

const trashRecordColumns = "record_id,revision,schema_version,data,created_at,updated_at,invalid_since,tenant_id,tombstones.seq"

func (t *transaction) trashRoots(q store.TrashQuery, now time.Time) (string, []any, error) {
	if err := validateSchema(q.Schema); err != nil {
		return "", nil, err
	}
	tbl, _ := table(q.Schema.Name)
	where, args, err := (compiler{}).compileScopedAccess(q.Schema, q.Access, nil, true, false)
	if err != nil {
		return "", nil, err
	}
	filter := "entity=? AND is_root=1 AND trash_expires_at>?"
	params := []any{q.Schema.Name, stamp(now)}
	if q.Schema.TenantScoped {
		filter += " AND tenant_id IS NULLIF(?, '')"
		params = append(params, q.Tenant)
	}
	stmt := " FROM (SELECT " + trashRecordColumns + ",deleted_at,trash_expires_at,group_id FROM tombstones" +
		" JOIN trash_records ON trash_records.seq=tombstones.seq WHERE " + filter +
		") AS " + tbl + " WHERE (" + where + ")"
	return stmt, append(params, args...), nil
}

const trashScanLimit = 200

func trashListSQL(q store.TrashQuery, now time.Time) (string, []any, error) {
	if err := validateSchema(q.Schema); err != nil {
		return "", nil, err
	}
	tbl, _ := table(q.Schema.Name)
	access, args, err := (compiler{}).compileScopedAccess(q.Schema, q.Access, nil, true, false)
	if err != nil {
		return "", nil, err
	}
	readable := ""
	var readArgs []any
	if q.ReadEnabled {
		read, values, err := (compiler{}).compileScopedAccess(q.Schema, q.Read, nil, true, false)
		if err != nil {
			return "", nil, err
		}
		readable = ",CASE WHEN trash_expires_at>? AND (" + read + ") THEN 1 ELSE 0 END"
		readArgs = append([]any{stamp(now)}, values...)
	}

	// Bound the index walk before testing expiry or any authorization rule.
	// The root marker excludes cascade members and sync-only tombstones.
	candidates := "SELECT seq FROM tombstones WHERE entity=? AND trash_root_group IS NOT NULL"
	params := []any{q.Schema.Name}
	if q.Schema.TenantScoped {
		candidates += " AND tenant_id IS NULLIF(?, '')"
		params = append(params, q.Tenant)
	}
	if q.After != "" {
		deleted, group, ok := strings.Cut(q.After, "/")
		if _, err := time.Parse(timestampLayout, deleted); !ok || err != nil {
			return "", nil, store.ErrInvalidCursor
		}
		if id, err := uuid.Parse(group); err != nil || id.String() != group {
			return "", nil, store.ErrInvalidCursor
		}
		candidates += " AND (deleted_at,trash_root_group)>(?,?)"
		params = append(params, deleted, group)
	}
	stmt := "WITH candidates AS MATERIALIZED (" + candidates + " ORDER BY deleted_at,trash_root_group LIMIT ?)" +
		" SELECT record_id,revision,schema_version,CASE WHEN trash_expires_at>? AND (" + access + ") THEN data END," +
		" created_at,updated_at,invalid_since,tenant_id,seq,deleted_at,trash_expires_at,group_id" + readable + " FROM (" +
		" SELECT " + trashRecordColumns + ",deleted_at,trash_expires_at,group_id FROM candidates" +
		" CROSS JOIN tombstones ON tombstones.seq=candidates.seq CROSS JOIN trash_records ON trash_records.seq=candidates.seq" +
		") AS " + tbl + " ORDER BY deleted_at,group_id"
	values := append(append(params, trashScanLimit, stamp(now)), args...)
	values = append(values, readArgs...)
	return stmt, values, nil
}

func (t *transaction) ListTrash(ctx context.Context, q store.TrashQuery) (store.TrashPage, error) {
	return listTrash(ctx, t.conn, q)
}

func (d *DB) ListTrash(ctx context.Context, q store.TrashQuery) (store.TrashPage, error) {
	return listTrash(ctx, d.reader, q)
}

func (v readSnapshot) ListTrash(ctx context.Context, q store.TrashQuery) (store.TrashPage, error) {
	return listTrash(ctx, v.tx, q)
}

func listTrash(ctx context.Context, db querier, q store.TrashQuery) (store.TrashPage, error) {
	page := store.TrashPage{Roots: []store.TrashRoot{}}
	stmt, args, err := trashListSQL(q, time.Now())
	if err != nil {
		return page, err
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	q.Limit = min(q.Limit, 200)
	rows, err := db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return page, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	size, scanned := 0, 0
	var last string
	for rows.Next() {
		var readable bool
		var extra []any
		if q.ReadEnabled {
			extra = []any{&readable}
		}
		r, err := scanTrashRoot(rows, extra...)
		if err != nil {
			return page, err
		}
		r.Readable = readable
		if r.Data != nil {
			if len(page.Roots) == q.Limit || (size > 0 && size+len(r.Data) > pageDataLimit) {
				page.Next = last
				return page, mapError(rows.Close())
			}
			page.Roots = append(page.Roots, r)
			size += len(r.Data)
		}
		last = stamp(r.DeletedAt) + "/" + r.GroupID
		scanned++
	}
	if scanned == trashScanLimit {
		page.Next = last
	}
	return page, mapError(rows.Err())
}

func scanTrashRoot(row scanner, extra ...any) (root store.TrashRoot, err error) {
	var deleted, expires string
	root.Record, err = recordScan(row, append([]any{&deleted, &expires, &root.GroupID}, extra...)...)
	if err != nil {
		return root, err
	}
	root.DeletedAt, err = time.Parse(time.RFC3339Nano, deleted)
	if err != nil {
		return root, err
	}
	root.ExpiresAt, err = time.Parse(time.RFC3339Nano, expires)
	return root, err
}

func (t *transaction) GetTrashRoot(ctx context.Context, q store.TrashQuery, group string) (store.TrashRoot, error) {
	return t.getTrashRoot(ctx, q, group, time.Now())
}

func (t *transaction) getTrashRoot(ctx context.Context, q store.TrashQuery, group string, now time.Time) (store.TrashRoot, error) {
	stmt, args, err := t.trashRoots(q, now)
	if err != nil {
		return store.TrashRoot{}, err
	}
	return scanTrashRoot(t.conn.QueryRowContext(ctx, "SELECT *"+stmt+" AND group_id=?", append(args, group)...))
}

func (t *transaction) trashSavepoint(ctx context.Context, fn func() error) (err error) {
	if _, err := t.conn.ExecContext(ctx, "SAVEPOINT trash_group"); err != nil {
		return mapError(err)
	}
	committable := false
	defer func() {
		if !committable {
			_, rollbackErr := t.conn.ExecContext(context.Background(), "ROLLBACK TO trash_group")
			err = errors.Join(err, mapError(rollbackErr))
		}
		_, releaseErr := t.conn.ExecContext(context.Background(), "RELEASE trash_group")
		err = errors.Join(err, mapError(releaseErr))
	}()
	err = fn()
	committable = err == nil
	return err
}

func (t *transaction) PurgeTrash(ctx context.Context, q store.TrashQuery, group string) error {
	if _, err := t.GetTrashRoot(ctx, q, group); err != nil {
		return err
	}
	return t.trashSavepoint(ctx, func() error {
		return t.clearTrash(ctx, "SELECT seq FROM trash_records WHERE group_id=?", group)
	})
}

func (t *transaction) clearTrash(ctx context.Context, selection string, args ...any) error {
	if _, err := t.conn.ExecContext(ctx, "DELETE FROM record_secrets WHERE (entity,record_id) IN (SELECT entity,record_id FROM tombstones WHERE seq IN ("+selection+"))", args...); err != nil {
		return mapError(err)
	}
	if _, err := t.conn.ExecContext(ctx, "DELETE FROM record_files WHERE (entity,record_id) IN (SELECT entity,record_id FROM tombstones WHERE seq IN ("+selection+"))", args...); err != nil {
		return mapError(err)
	}
	return t.clearTrashRecords(ctx, selection, args...)
}

func (t *transaction) clearTrashRecords(ctx context.Context, selection string, args ...any) error {
	_, err := t.conn.ExecContext(ctx, "DELETE FROM trash_records WHERE seq IN ("+selection+")", args...)
	return mapError(err)
}

type trashMember struct {
	entity string
	id     string
	seq    int64
}

func (t *transaction) trashMembers(ctx context.Context, group string) ([]trashMember, error) {
	rows, err := t.conn.QueryContext(ctx, `SELECT entity,record_id,tombstones.seq FROM trash_records
		JOIN tombstones ON tombstones.seq=trash_records.seq WHERE group_id=? ORDER BY trash_records.seq`, group)
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	var members []trashMember
	for rows.Next() {
		var member trashMember
		if err := rows.Scan(&member.entity, &member.id, &member.seq); err != nil {
			return nil, mapError(err)
		}
		members = append(members, member)
	}
	return members, mapError(rows.Err())
}

func (t *transaction) RestoreTrash(ctx context.Context, q store.TrashQuery, group string) error {
	now := time.Now()
	if _, err := t.getTrashRoot(ctx, q, group, now); err != nil {
		return err
	}
	members, err := t.trashMembers(ctx, group)
	if err != nil {
		return err
	}
	return t.trashSavepoint(ctx, func() error {
		definitions := make(map[string]*registry.Entity)
		for _, member := range members {
			if definitions[member.entity] == nil {
				version, err := t.GetEntity(ctx, member.entity)
				if err != nil {
					return err
				}
				definition, err := registry.Parse(version.Definition)
				if err != nil {
					return err
				}
				definitions[member.entity] = definition
			}
			if err := t.restoreTrashMember(ctx, member, definitions[member.entity], now); err != nil {
				return err
			}
		}
		// All group members must be live before checking references, including cycles.
		for _, member := range members {
			if err := t.checkTrashReferences(ctx, member, definitions[member.entity].Relations); err != nil {
				return err
			}
		}
		// The original sequence still belongs to the incremental feed.
		return t.clearTrashRecords(ctx, "SELECT seq FROM trash_records WHERE group_id=?", group)
	})
}

func (t *transaction) restoreTrashMember(ctx context.Context, member trashMember, definition *registry.Entity, now time.Time) error {
	rec, err := recordScan(t.conn.QueryRowContext(ctx, "SELECT "+trashRecordColumns+
		" FROM tombstones JOIN trash_records ON trash_records.seq=tombstones.seq WHERE tombstones.seq=?", member.seq))
	if err != nil {
		return err
	}
	doc, err := trashDocument(rec.Data)
	if err != nil {
		return err
	}
	if len(definition.Validate(doc)) != 0 {
		return store.ErrConflict
	}
	rec.InvalidSince = 0
	rec.Revision++
	rec.UpdatedAt = now
	rec.Seq = 0
	err = t.InsertRecord(ctx, member.entity, rec)
	if errors.Is(err, store.ErrUniqueViolation) {
		return errors.Join(store.ErrConflict, err)
	}
	return err
}

func trashDocument(data []byte) (map[string]any, error) {
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	err := decoder.Decode(&doc)
	return doc, err
}

func (t *transaction) checkTrashReferences(ctx context.Context, member trashMember, relations map[string]registry.Relation) error {
	if len(relations) == 0 {
		return nil
	}
	rec, err := t.GetRecord(ctx, member.entity, member.id)
	if err != nil {
		return err
	}
	doc, err := trashDocument(rec.Data)
	if err != nil {
		return err
	}
	for field, relation := range relations {
		values, _ := doc[field].([]any)
		if relation.Kind == "one" {
			values = []any{doc[field]}
		}
		for _, value := range values {
			id, ok := value.(string)
			if !ok {
				continue
			}
			match, err := t.MatchReference(ctx, store.EntitySchema{Name: relation.Entity}, id, &rec.TenantID, nil)
			if err != nil {
				return err
			}
			if !match {
				return store.ErrConflict
			}
		}
	}
	return nil
}
