package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

const timestampLayout = "2006-01-02T15:04:05.000000000Z"

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

func stamp(t time.Time) string { return t.UTC().Format(timestampLayout) }
func quote(s string) string    { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func table(name string) (string, error) {
	if !validName.MatchString(name) {
		return "", fmt.Errorf("invalid entity name %q", name)
	}
	return quote("ent_" + name), nil
}
func validateSchema(s store.EntitySchema) error {
	if _, err := table(s.Name); err != nil {
		return err
	}
	fields := map[string]bool{}
	for _, f := range s.Fields {
		if !validName.MatchString(f.Name) || fields[f.Name] {
			return fmt.Errorf("invalid or duplicate field %q", f.Name)
		}
		switch f.Kind {
		case "string", "integer", "number", "boolean", "array":
		default:
			return fmt.Errorf("invalid field kind %q", f.Kind)
		}
		fields[f.Name] = true
	}
	for _, n := range s.Indexes {
		if !fields[n] {
			return fmt.Errorf("unknown index field %q", n)
		}
	}
	return nil
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type scanner interface{ Scan(...any) error }

func readError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	return mapError(err)
}

const entitySelect = "SELECT e.name,v.version,e.status,v.definition_json,v.hash,v.author,v.created_at FROM entities e JOIN entity_versions v ON v.entity_name=e.name"

func scanEntity(row scanner) (store.EntityVersion, error) {
	var v store.EntityVersion
	var created string
	if err := row.Scan(&v.Name, &v.Version, &v.Status, &v.Definition, &v.Hash, &v.Author, &created); err != nil {
		return v, readError(err)
	}
	var err error
	v.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	return v, err
}
func getEntity(ctx context.Context, q querier, name string) (store.EntityVersion, error) {
	return scanEntity(q.QueryRowContext(ctx, entitySelect+" WHERE e.name=? AND v.version=e.active_version", name))
}
func (d *DB) GetEntity(ctx context.Context, name string) (store.EntityVersion, error) {
	return getEntity(ctx, d.reader, name)
}
func (t *transaction) GetEntity(ctx context.Context, name string) (store.EntityVersion, error) {
	return getEntity(ctx, t.conn, name)
}
func (d *DB) GetEntityVersion(ctx context.Context, name string, version int) (store.EntityVersion, error) {
	return scanEntity(d.reader.QueryRowContext(ctx, entitySelect+" WHERE e.name=? AND v.version=?", name, version))
}
func (d *DB) ListEntities(ctx context.Context) ([]store.EntityVersion, error) {
	rows, err := d.reader.QueryContext(ctx, entitySelect+" WHERE v.version=e.active_version ORDER BY e.name")
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.EntityVersion{}
	for rows.Next() {
		v, e := scanEntity(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, mapError(rows.Err())
}
func (t *transaction) PublishEntity(ctx context.Context, s store.EntitySchema, definition []byte, hash, author string) (int, error) {
	if err := validateSchema(s); err != nil {
		return 0, err
	}
	tbl, _ := table(s.Name)
	now := stamp(time.Now())
	v, err := t.GetEntity(ctx, s.Name)
	version := v.Version + 1
	if errors.Is(err, store.ErrNotFound) {
		if _, err = t.conn.ExecContext(ctx, "INSERT INTO entities(name,status,created_at,updated_at) VALUES(?,?,?,?)", s.Name, "active", now, now); err != nil {
			return 0, mapError(err)
		}
		if _, err = t.conn.ExecContext(ctx, "CREATE TABLE "+tbl+" (id TEXT PRIMARY KEY NOT NULL, tenant_id TEXT NULL, revision INTEGER NOT NULL, schema_version INTEGER NOT NULL, data TEXT NOT NULL CHECK(json_valid(data) AND json_type(data)='object'), invalid_since INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)"); err != nil {
			return 0, mapError(err)
		}
		if _, err = t.conn.ExecContext(ctx, "CREATE INDEX "+quote("idx_time_"+s.Name)+" ON "+tbl+" (created_at,id)"); err != nil {
			return 0, mapError(err)
		}
	} else if err != nil {
		return 0, err
	}
	if err = t.syncIndexes(ctx, s, tbl); err != nil {
		return 0, err
	}
	if _, err = t.conn.ExecContext(ctx, "INSERT INTO entity_versions(entity_name,version,definition_json,hash,author,created_at) VALUES(?,?,?,?,?,?)", s.Name, version, string(definition), hash, author, now); err != nil {
		return 0, mapError(err)
	}
	_, err = t.conn.ExecContext(ctx, "UPDATE entities SET active_version=?,updated_at=? WHERE name=?", version, now, s.Name)
	return version, mapError(err)
}
func indexName(entity, field string) string {
	return fmt.Sprintf("idx_field_%d_%s_%s", len(entity), entity, field)
}
func (t *transaction) syncIndexes(ctx context.Context, s store.EntitySchema, tbl string) error {
	rows, err := t.conn.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type='index' AND tbl_name=? AND sql IS NOT NULL AND name<>?", "ent_"+s.Name, "idx_time_"+s.Name)
	if err != nil {
		return mapError(err)
	}
	existing := map[string]bool{}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			_ = rows.Close()
			return mapError(err)
		}
		existing[name] = true
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return mapError(err)
	}
	for _, field := range s.Indexes {
		name := indexName(s.Name, field)
		if !existing[name] {
			if _, err = t.conn.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS "+quote(name)+" ON "+tbl+" ("+jsonExpr(field)+")"); err != nil {
				return mapError(err)
			}
		}
		delete(existing, name)
	}
	for name := range existing {
		// Index names are generated internally; quote names obtained from SQLite as well.
		if _, err = t.conn.ExecContext(ctx, "DROP INDEX "+quote(name)); err != nil {
			return mapError(err)
		}
	}
	return nil
}
func (t *transaction) SetEntityStatus(ctx context.Context, name, status string) error {
	if status != "active" && status != "disabled" {
		return fmt.Errorf("invalid status %q", status)
	}
	result, err := t.conn.ExecContext(ctx, "UPDATE entities SET status=?,updated_at=? WHERE name=?", status, stamp(time.Now()), name)
	return affected(result, err)
}
