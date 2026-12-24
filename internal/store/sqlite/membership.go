package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/sandrolain/entitybase/internal/store"
)

func membershipFields(s store.EntitySchema) map[string]bool {
	indexed := make(map[string]bool)
	for _, fields := range s.Indexes {
		if len(fields) == 1 {
			indexed[fields[0]] = true
		}
	}
	out := make(map[string]bool)
	for _, field := range s.Fields {
		if field.Kind == "array" && (indexed[field.Name] || s.Relations[field.Name].Kind == "many") {
			out[field.Name] = true
		}
	}
	return out
}

func membershipPrefix(entity string) string {
	return fmt.Sprintf("membership_%d_%s_", len(entity), entity)
}

func membershipName(entity, field string) string { return membershipPrefix(entity) + field }

// Normalize the same type families as sameJSONType. The value column has
// no affinity, preserving SQLite's comparison of integers, reals and text.
func membershipKind(expr string) string {
	return "CASE " + expr + " WHEN 'integer' THEN 'number' WHEN 'real' THEN 'number'" +
		" WHEN 'true' THEN 'boolean' WHEN 'false' THEN 'boolean' ELSE " + expr + " END"
}

func (t *transaction) syncMembershipIndexes(ctx context.Context, entity, source string, fields map[string]bool) error {
	prefix := membershipPrefix(entity)
	rows, err := t.conn.QueryContext(ctx, "SELECT name,sql FROM sqlite_schema WHERE name GLOB ?", prefix+"*")
	if err != nil {
		return mapError(err)
	}
	existing := make(map[string]string)
	for rows.Next() {
		var name, sql string
		if err = rows.Scan(&name, &sql); err != nil {
			return mapError(errors.Join(err, rows.Close()))
		}
		existing[name] = sql
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return mapError(err)
	}
	for name := range existing {
		field, found := strings.CutPrefix(name, prefix+"table_")
		if found && !fields[field] {
			if err := t.dropMembershipIndex(ctx, entity, field); err != nil {
				return err
			}
		}
	}
	for field := range fields {
		if err := t.syncMembershipIndex(ctx, entity, source, field, existing); err != nil {
			return err
		}
	}
	return nil
}

func (t *transaction) dropMembershipIndex(ctx context.Context, entity, field string) error {
	for _, event := range []string{"insert", "update", "delete"} {
		if _, err := t.conn.ExecContext(ctx, "DROP TRIGGER IF EXISTS "+quote(membershipName(entity, event+"_"+field))); err != nil {
			return mapError(err)
		}
	}
	_, err := t.conn.ExecContext(ctx, "DROP TABLE IF EXISTS "+quote(membershipName(entity, "table_"+field)))
	return mapError(err)
}

func (t *transaction) syncMembershipIndex(ctx context.Context, entity, source, field string, existing map[string]string) error {
	name := membershipName(entity, "table_"+field)
	tbl := quote(name)
	path, _ := jsonPath(field)
	path = "'" + path + "'"
	add := "INSERT INTO " + tbl + " (tenant_id,kind,value,record_id) SELECT DISTINCT "
	items := ", " + membershipKind("item.type") + ",item.value,"
	remove := "DELETE FROM " + tbl + " WHERE record_id=OLD.id;"
	insert := add + "NEW.tenant_id" + items + "NEW.id FROM json_each(NEW.data," + path + ") AS item" +
		" WHERE json_type(NEW.data," + path + ")='array' AND item.value IS NOT NULL;"
	lookup := membershipName(entity, "lookup_"+field)
	byID := membershipName(entity, "record_"+field)
	desired := map[string]string{
		name:   "CREATE TABLE " + tbl + " (tenant_id TEXT,kind TEXT NOT NULL,value NOT NULL,record_id TEXT NOT NULL)",
		lookup: "CREATE INDEX " + quote(lookup) + " ON " + tbl + " (kind,value,tenant_id,record_id)",
		byID:   "CREATE INDEX " + quote(byID) + " ON " + tbl + " (record_id)",
	}
	for _, event := range []struct{ name, when, body string }{
		{"insert", "INSERT", insert},
		{"update", "UPDATE OF data,tenant_id,id", remove + insert},
		{"delete", "DELETE", remove},
	} {
		key := membershipName(entity, event.name+"_"+field)
		desired[key] = "CREATE TRIGGER " + quote(key) + " AFTER " + event.when + " ON " + source + " BEGIN " + event.body + " END"
	}
	for key, stmt := range desired {
		if existing[key] != stmt {
			if err := t.dropMembershipIndex(ctx, entity, field); err != nil {
				return err
			}
			if _, err := t.conn.ExecContext(ctx, desired[name]); err != nil {
				return mapError(err)
			}
			for key, stmt := range desired {
				if key != name {
					if _, err := t.conn.ExecContext(ctx, stmt); err != nil {
						return mapError(err)
					}
				}
			}
			_, err := t.conn.ExecContext(ctx, add+"src.tenant_id"+items+"src.id FROM "+source+
				" AS src CROSS JOIN json_each(src.data,"+path+") AS item WHERE json_type(src.data,"+path+")='array' AND item.value IS NOT NULL")
			return mapError(err)
		}
	}
	return nil
}
