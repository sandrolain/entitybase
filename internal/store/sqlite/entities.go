package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/registry"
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
		if _, ok := jsonPath(f.Name); !ok || fields[f.Name] {
			return fmt.Errorf("invalid or duplicate field %q", f.Name)
		}
		switch f.Kind {
		case "string", "integer", "number", "boolean", "array":
		default:
			return fmt.Errorf("invalid field kind %q", f.Kind)
		}
		fields[f.Name] = true
	}
	kinds := map[string]string{}
	for _, f := range s.Fields {
		kinds[f.Name] = f.Kind
	}
	for i, group := range append(append([][]string{}, s.Indexes...), s.Unique...) {
		if len(group) < 1 || len(group) > 5 {
			return fmt.Errorf("invalid index field count")
		}
		seen := map[string]bool{}
		for _, n := range group {
			if !fields[n] {
				return fmt.Errorf("unknown index field %q", n)
			}
			if kinds[n] == "array" && (i >= len(s.Indexes) || len(group) != 1) {
				return fmt.Errorf("array field %q requires a standalone index", n)
			}
			if seen[n] {
				return fmt.Errorf("duplicate index field %q", n)
			}
			seen[n] = true
		}
	}
	if len(s.Unique) > 10 {
		return fmt.Errorf("too many unique constraints")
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
func (t *transaction) GetEntityVersion(ctx context.Context, name string, version int) (store.EntityVersion, error) {
	return scanEntity(t.conn.QueryRowContext(ctx, entitySelect+" WHERE e.name=? AND v.version=?", name, version))
}
func (d *DB) GetEntityVersion(ctx context.Context, name string, version int) (store.EntityVersion, error) {
	return scanEntity(d.reader.QueryRowContext(ctx, entitySelect+" WHERE e.name=? AND v.version=?", name, version))
}
func (d *DB) ListEntities(ctx context.Context) ([]store.EntityVersion, error) {
	return listEntities(ctx, d.reader)
}
func (t *transaction) ListEntities(ctx context.Context) ([]store.EntityVersion, error) {
	return listEntities(ctx, t.conn)
}
func listEntities(ctx context.Context, q querier) ([]store.EntityVersion, error) {
	rows, err := q.QueryContext(ctx, entitySelect+" WHERE v.version=e.active_version ORDER BY e.name")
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
	var oldWebhooks []registry.Webhook
	if err == nil {
		oldWebhooks, err = activeWebhooks(v.Definition)
		if err != nil {
			return 0, err
		}
	}
	version := v.Version + 1
	if errors.Is(err, store.ErrNotFound) {
		if _, err = t.conn.ExecContext(ctx, "INSERT INTO entities(name,status,created_at,updated_at) VALUES(?,?,?,?)", s.Name, "active", now, now); err != nil {
			return 0, mapError(err)
		}
		if _, err = t.conn.ExecContext(ctx, "CREATE TABLE "+tbl+" (id TEXT PRIMARY KEY NOT NULL, tenant_id TEXT NULL, revision INTEGER NOT NULL, schema_version INTEGER NOT NULL, data TEXT NOT NULL CHECK(json_valid(data) AND json_type(data)='object'), invalid_since INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, change_seq INTEGER NOT NULL CHECK(change_seq>0))"); err != nil {
			return 0, mapError(err)
		}
	} else if err != nil {
		return 0, err
	}
	if err = t.SyncIndexes(ctx, s); err != nil {
		return 0, err
	}
	if _, err = t.conn.ExecContext(ctx, "INSERT INTO entity_versions(entity_name,version,definition_json,hash,author,created_at) VALUES(?,?,?,?,?,?)", s.Name, version, string(definition), hash, author, now); err != nil {
		return 0, mapError(err)
	}
	_, err = t.conn.ExecContext(ctx, "UPDATE entities SET active_version=?,updated_at=? WHERE name=?", version, now, s.Name)
	if err = mapError(err); err != nil {
		return 0, err
	}
	newWebhooks, err := activeWebhooks(definition)
	if err != nil {
		return 0, err
	}
	if err = t.reconcileSchedules(ctx, s.Name, oldWebhooks, newWebhooks); err != nil {
		return 0, err
	}
	return version, nil
}
func indexName(entity, field string) string { return indexNameFor(entity, []string{field}) }
func indexNameFor(entity string, fields []string) string {
	key := strings.Join(fields, "_")
	if len(fields) > 1 {
		var b strings.Builder
		for _, f := range fields {
			fmt.Fprintf(&b, "_%d_%s", len(f), f)
		}
		key = b.String()
	}
	return fmt.Sprintf("idx_field_%d_%s_%s", len(entity), entity, strings.TrimPrefix(key, "_"))
}
func (t *transaction) SyncIndexes(ctx context.Context, s store.EntitySchema) error {
	if err := validateSchema(s); err != nil {
		return err
	}
	tbl, _ := table(s.Name)
	prefix := ""
	if s.TenantScoped {
		prefix = "tenant_id,"
	}
	definition := func(name, columns string) string {
		return "CREATE INDEX " + quote(name) + " ON " + tbl + " (" + prefix + columns + ")"
	}
	arrayFields := membershipFields(s)
	desired := map[string]string{}
	// Between indexes that it considers equal, SQLite uses the one created last.
	// The order of the definition makes that choice the same in every database.
	var order []string
	want := func(name, sql string) {
		if _, ok := desired[name]; !ok {
			order = append(order, name)
		}
		desired[name] = sql
	}
	timeName := "idx_time_" + s.Name
	want(timeName, definition(timeName, "created_at DESC,id"))
	changeName := "idx_change_" + s.Name
	want(changeName, changeIndexSQL(s.Name, tbl, s.TenantScoped))
	for _, fields := range s.Indexes {
		if arrayFields[fields[0]] {
			continue
		}
		var exprs []string
		for _, field := range fields {
			f, err := resolve(s, field)
			if err != nil {
				return err
			}
			exprs = append(exprs, f.canonical())
		}
		cols := strings.Join(exprs, ",")
		// Preserve an efficient first-field sort index. The declared index itself
		// supports equality on the full key and newest-first pagination.
		sortName := indexName(s.Name, fields[0])
		first, err := resolve(s, fields[0])
		if err != nil {
			return err
		}
		want(sortName, definition(sortName, first.canonical()+",id"))
		if len(fields) == 1 {
			filterName := "idx_eq_" + strings.TrimPrefix(sortName, "idx_field_")
			want(filterName, definition(filterName, cols+",created_at DESC,id"))
		} else {
			name := compoundIndexName(s.Name, fields)
			want(name, definition(name, cols+",created_at DESC,id"))
		}
	}
	for _, field := range s.FoldIndexes {
		f, err := resolve(s, field)
		if err != nil {
			return err
		}
		if f.kind != "string" {
			return fmt.Errorf("fold index field %q must be a string", field)
		}
		name := fmt.Sprintf("idx_fold_%d_%s_%s", len(s.Name), s.Name, field)
		want(name, definition(name, foldFunction+"("+f.canonical()+"),created_at DESC,id"))
	}
	for i, fields := range s.Unique {
		var exprs []string
		if s.TenantScoped {
			exprs = append(exprs, "ifnull(tenant_id,'')")
		}
		for _, field := range fields {
			f, err := resolve(s, field)
			if err != nil {
				return err
			}
			exprs = append(exprs, f.canonical())
		}
		name := fmt.Sprintf("idx_unique_%s_%d", s.Name, i)
		want(name, "CREATE UNIQUE INDEX "+quote(name)+" ON "+tbl+" ("+strings.Join(exprs, ",")+")")
	}
	rows, err := t.conn.QueryContext(ctx, "SELECT name,sql FROM sqlite_schema WHERE type='index' AND tbl_name=? AND sql IS NOT NULL", "ent_"+s.Name)
	if err != nil {
		return mapError(err)
	}
	existing := map[string]string{}
	for rows.Next() {
		var name, sql string
		if err = rows.Scan(&name, &sql); err != nil {
			_ = rows.Close()
			return mapError(err)
		}
		existing[name] = sql
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return mapError(err)
	}
	for name, sql := range existing {
		if desired[name] == sql {
			delete(desired, name)
			continue
		}
		if _, err = t.conn.ExecContext(ctx, "DROP INDEX "+quote(name)); err != nil {
			return mapError(err)
		}
	}
	for _, name := range order {
		sql, missing := desired[name]
		if !missing {
			continue
		}
		if _, err = t.conn.ExecContext(ctx, sql); err != nil {
			return mapError(err)
		}
	}
	if err := t.syncMembershipIndexes(ctx, s.Name, tbl, arrayFields); err != nil {
		return err
	}
	return t.syncSearchIndexes(ctx, s, tbl)
}

// ValidateEntityChanges checks the resulting entity set while the publication write
// transaction is held, so another process cannot invalidate the check before commit.
func (t *transaction) ValidateEntityChanges(ctx context.Context, changed []store.EntitySchema) error {
	versions, err := t.ListEntities(ctx)
	if err != nil {
		return err
	}
	byName := make(map[string]store.EntityVersion, len(versions))
	for _, v := range versions {
		byName[v.Name] = v
	}
	changedByName := make(map[string]store.EntitySchema, len(changed))
	for _, s := range changed {
		changedByName[s.Name] = s
	}
	for name, s := range changedByName {
		v, ok := byName[name]
		if !ok {
			continue
		}
		if v.Version > 1 {
			previous, err := t.GetEntityVersion(ctx, name, v.Version-1)
			if err != nil {
				return err
			}
			var old struct {
				Relations map[string]store.Relation `json:"relations"`
			}
			if err := json.Unmarshal(previous.Definition, &old); err != nil {
				return err
			}
			for field, rel := range old.Relations {
				found := false
				for _, f := range s.Fields {
					if f.Name == field && ((f.Kind == "string" && rel.Kind == "one") || (f.Kind == "array" && rel.Kind == "many")) {
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("%w: entity %s field %s is used by relation %s.%s", store.ErrInvalidRelation, name, field, name, field)
				}
			}
		}
		if v.Status != "active" {
			for _, source := range versions {
				var def struct {
					Relations map[string]store.Relation `json:"relations"`
				}
				if json.Unmarshal(source.Definition, &def) == nil {
					for _, rel := range def.Relations {
						if rel.Entity == name {
							return store.ErrReferenced
						}
					}
				}
			}
		}
	}
	for _, source := range versions {
		var def struct {
			Relations map[string]store.Relation `json:"relations"`
		}
		if err := json.Unmarshal(source.Definition, &def); err != nil {
			return err
		}
		for field, rel := range def.Relations {
			target, ok := byName[rel.Entity]
			if !ok || target.Status != "active" {
				return fmt.Errorf("%w: relation %s.%s references missing or disabled entity %s", store.ErrInvalidRelation, source.Name, field, rel.Entity)
			}
			if candidate, changedSource := changedByName[source.Name]; changedSource {
				found := false
				for _, f := range candidate.Fields {
					if f.Name == field && ((f.Kind == "string" && rel.Kind == "one") || (f.Kind == "array" && rel.Kind == "many")) {
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("%w: entity %s field %s is used by relation %s.%s", store.ErrInvalidRelation, source.Name, field, source.Name, field)
				}
			}
		}
	}
	// Check relation definitions in the resulting changed sources as well. This permits
	// mutually referencing entities created by one apply, while rejecting missing targets.
	for _, source := range changed {
		for field, rel := range source.Relations {
			target, ok := byName[rel.Entity]
			if !ok || target.Status != "active" {
				return fmt.Errorf("%w: relation %s.%s references missing or disabled entity %s", store.ErrInvalidRelation, source.Name, field, rel.Entity)
			}
		}
	}
	return nil
}
func changeIndexSQL(entity, tbl string, tenantScoped bool) string {
	columns := "change_seq"
	if tenantScoped {
		columns = "tenant_id," + columns
	}
	return "CREATE INDEX " + quote("idx_change_"+entity) + " ON " + tbl + " (" + columns + ")"
}

func compoundIndexName(entity string, fields []string) string {
	var key strings.Builder
	for _, field := range fields {
		fmt.Fprintf(&key, "_%d_%s", len(field), field)
	}
	return fmt.Sprintf("idx_compound_%d_%s%s", len(entity), entity, key.String())
}

func uniqueExpressions(s store.EntitySchema, fields []string) ([]string, error) {
	exprs := []string{}
	if s.TenantScoped {
		exprs = append(exprs, "ifnull(tenant_id,'')")
	}
	for _, name := range fields {
		f, err := resolve(s, name)
		if err != nil {
			return nil, err
		}
		// Publication checks must include legacy values that do not match the
		// newly declared scalar type. The write index still guards valid writes.
		exprs = append(exprs, f.value)
	}
	return exprs, nil
}

func uniqueNonNullConditions(exprs []string) []string {
	where := make([]string, len(exprs))
	for i, expr := range exprs {
		where[i] = expr + " IS NOT NULL"
	}
	return where
}

func (t *transaction) FindUniqueDuplicates(ctx context.Context, s store.EntitySchema, limit int, tenant *string) ([]store.DuplicateGroup, error) {
	if err := validateSchema(s); err != nil {
		return nil, err
	}
	if limit < 1 {
		return []store.DuplicateGroup{}, nil
	}
	if tenant != nil && *tenant == "" {
		return []store.DuplicateGroup{}, nil
	}
	tbl, _ := table(s.Name)
	out := []store.DuplicateGroup{}
	for _, fields := range s.Unique {
		exprs, err := uniqueExpressions(s, fields)
		if err != nil {
			return nil, err
		}
		where := uniqueNonNullConditions(exprs)
		args := []any{}
		if tenant != nil {
			where = append(where, "tenant_id=?")
			args = append(args, *tenant)
		}
		q := "SELECT group_concat(id, char(31)) FROM " + tbl + " WHERE " + strings.Join(where, " AND ") + " GROUP BY " + strings.Join(exprs, ",") + " HAVING count(*)>1 LIMIT ?"
		args = append(args, limit-len(out))
		rows, err := t.conn.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, mapError(err)
		}
		for rows.Next() {
			var ids sql.NullString
			if err := rows.Scan(&ids); err != nil {
				_ = rows.Close()
				return nil, mapError(err)
			}
			if ids.Valid {
				out = append(out, store.DuplicateGroup{Fields: append([]string(nil), fields...), IDs: strings.Split(ids.String, string(rune(31)))})
			}
		}
		err = errors.Join(rows.Err(), rows.Close())
		if err != nil {
			return nil, mapError(err)
		}
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (t *transaction) HasUniqueDuplicatesOutsideTenant(ctx context.Context, s store.EntitySchema, tenant string) (bool, error) {
	if err := validateSchema(s); err != nil {
		return false, err
	}
	if !s.TenantScoped {
		return false, nil
	}
	tbl, _ := table(s.Name)
	for _, fields := range s.Unique {
		exprs, err := uniqueExpressions(s, fields)
		if err != nil {
			return false, err
		}
		where := uniqueNonNullConditions(exprs)
		where = append(where, "tenant_id IS NOT ?")
		q := "SELECT 1 FROM " + tbl + " WHERE " + strings.Join(where, " AND ") + " GROUP BY " + strings.Join(exprs, ",") + " HAVING count(*)>1 LIMIT 1"
		var found int
		err = t.conn.QueryRowContext(ctx, q, tenant).Scan(&found)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, mapError(err)
		}
	}
	return false, nil
}
func (t *transaction) SetEntityStatus(ctx context.Context, name, status string) error {
	if status != "active" && status != "disabled" {
		return fmt.Errorf("invalid status %q", status)
	}
	result, err := t.conn.ExecContext(ctx, "UPDATE entities SET status=?,updated_at=? WHERE name=?", status, stamp(time.Now()), name)
	return affected(result, err)
}
