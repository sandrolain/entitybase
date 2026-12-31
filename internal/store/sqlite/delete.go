package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

const deleteRecordLimit = store.DeleteRecordLimit

type deleteKey struct{ entity, id string }

type incomingRelation struct {
	source, field string
	many          bool
}

type deleteRelations struct {
	cascade, restrict map[string][]incomingRelation
	webhooks          map[string][]registry.Webhook
}

func (t *transaction) loadDeleteRelations(ctx context.Context) (deleteRelations, error) {
	out := deleteRelations{cascade: make(map[string][]incomingRelation), restrict: make(map[string][]incomingRelation), webhooks: make(map[string][]registry.Webhook)}
	versions, err := t.ListEntities(ctx)
	if err != nil {
		return out, err
	}
	for _, version := range versions {
		var def struct {
			Relations map[string]store.Relation `json:"relations"`
			Webhooks  []registry.Webhook        `json:"webhooks"`
		}
		if err := json.Unmarshal(version.Definition, &def); err != nil {
			return out, err
		}
		out.webhooks[version.Name] = def.Webhooks
		for _, field := range slices.Sorted(maps.Keys(def.Relations)) {
			rel := def.Relations[field]
			if !validName.MatchString(field) {
				return out, fmt.Errorf("invalid relation field %q", field)
			}
			incoming := incomingRelation{source: version.Name, field: field}
			switch {
			case rel.Kind == "one" && rel.OnDelete == "cascade":
				out.cascade[rel.Entity] = append(out.cascade[rel.Entity], incoming)
			case rel.Kind == "one":
				out.restrict[rel.Entity] = append(out.restrict[rel.Entity], incoming)
			case rel.Kind == "many":
				incoming.many = true
				// An array always uses restrict. Its lookup uses a JSON path,
				// while a scalar lookup uses the indexed field expression.
				out.restrict[rel.Entity] = append(out.restrict[rel.Entity], incoming)
			default:
				return out, fmt.Errorf("invalid relation kind %q", rel.Kind)
			}
		}
	}
	return out, nil
}

func (r incomingRelation) lookupSQL(tenantScoped bool) string {
	tbl, _ := table(r.source)
	tenant := ""
	if tenantScoped {
		tenant = " AND tenant_id IS NULLIF(?, '')"
	}
	if r.many {
		path := "'$." + r.field + "'"
		return "SELECT id FROM " + tbl + " WHERE json_type(data," + path + ")='array'" +
			" AND EXISTS (SELECT 1 FROM json_each(data," + path + ") AS ref" +
			" WHERE ref.type='text' AND ref.value IN (SELECT value FROM json_each(?)))" + tenant
	}
	schema := store.EntitySchema{Fields: []store.Field{{Name: r.field, Kind: "string"}}}
	field, _ := resolve(schema, r.field)
	// Drive the join from the batch of target IDs so SQLite seeks the
	// expression index for each ID, including on an unanalyzed database.
	return "SELECT " + tbl + ".id FROM json_each(?) AS target CROSS JOIN " + tbl +
		" WHERE " + field.canonical() + "=target.value" + tenant
}

func (t *transaction) visitReferents(ctx context.Context, relations map[string][]incomingRelation, targets []deleteKey, tenant *string, visit func(deleteKey) error) error {
	idsByEntity := make(map[string][]string)
	for _, target := range targets {
		if len(relations[target.entity]) != 0 {
			idsByEntity[target.entity] = append(idsByEntity[target.entity], target.id)
		}
	}
	for _, entity := range slices.Sorted(maps.Keys(idsByEntity)) {
		// A single JSON parameter keeps the whole batch below SQLite's
		// bind variable limit, including at the maximum deletion size.
		ids, err := json.Marshal(idsByEntity[entity])
		if err != nil {
			return err
		}
		args := []any{string(ids)}
		if tenant != nil {
			args = append(args, *tenant)
		}
		for _, rel := range relations[entity] {
			if err := t.visitRelation(ctx, rel, args, tenant != nil, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *transaction) visitRelation(ctx context.Context, rel incomingRelation, args []any, tenantScoped bool, visit func(deleteKey) error) error {
	rows, err := t.conn.QueryContext(ctx, rel.lookupSQL(tenantScoped), args...)
	if err != nil {
		return mapError(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		key := deleteKey{entity: rel.source}
		if err := rows.Scan(&key.id); err != nil {
			return mapError(err)
		}
		if err := visit(key); err != nil {
			return err
		}
	}
	return mapError(rows.Err())
}

func (t *transaction) DeleteRecord(ctx context.Context, schema store.EntitySchema, id string, expectedRevision int) error {
	entity := schema.Name
	old, err := t.GetRecord(ctx, entity, id)
	if err != nil {
		return err
	}
	if expectedRevision != 0 && old.Revision != expectedRevision {
		return store.ErrConflict
	}
	relations, err := t.loadDeleteRelations(ctx)
	if err != nil {
		return err
	}
	var tenant *string
	if schema.TenantScoped || old.TenantID != "" {
		tenant = &old.TenantID
	}

	budget := store.DeleteBudget(ctx)
	if *budget < 1 {
		return store.ErrConflict
	}
	root := deleteKey{entity, id}
	pending := []deleteKey{root}
	visited := map[deleteKey]bool{root: true}
	add := func(key deleteKey) error {
		if visited[key] {
			return nil
		}
		if len(pending) == *budget {
			return store.ErrConflict
		}
		visited[key] = true
		pending = append(pending, key)
		return nil
	}
	for start := 0; start < len(pending); {
		end := len(pending)
		if err := t.visitReferents(ctx, relations.cascade, pending[start:end], tenant, add); err != nil {
			return err
		}
		start = end
	}
	if err := t.visitReferents(ctx, relations.restrict, pending, tenant, func(key deleteKey) error {
		if !visited[key] {
			return store.ErrReferenced
		}
		return nil
	}); err != nil {
		return err
	}
	*budget -= len(pending)
	now := time.Now()
	var expiry any
	var group string
	if schema.TrashRetention > 0 {
		id, err := uuid.NewRandom()
		if err != nil {
			return err
		}
		group = id.String()
		expiry = stamp(now.Add(schema.TrashRetention))
	}
	for _, key := range pending {
		seq, err := t.nextChangeSeq(ctx)
		if err != nil {
			return err
		}
		if err := t.deleteRecord(ctx, key, seq, group, key == root, stamp(now), expiry, relations.webhooks[key.entity]); err != nil {
			return err
		}
	}
	return nil
}

func (t *transaction) deleteRecord(ctx context.Context, key deleteKey, seq int64, group string, isRoot bool, deletedAt string, expiry any, hooks []registry.Webhook) error {
	tbl, _ := table(key.entity)
	var deleted store.Record
	if hasWebhookEvent(hooks, "delete") {
		var err error
		deleted, err = getRecord(ctx, t.conn, key.entity, key.id)
		if err != nil {
			return err
		}
	}
	var rootGroup any
	if isRoot && expiry != nil {
		rootGroup = group
	}
	_, err := t.conn.ExecContext(ctx, "INSERT INTO tombstones(seq,entity,record_id,tenant_id,data,deleted_at,trash_expires_at,trash_root_group)"+
		" SELECT ?,?,id,tenant_id,data,?,?,? FROM "+tbl+" WHERE id=?", seq, key.entity, deletedAt, expiry, rootGroup, key.id)
	if err != nil {
		return mapError(err)
	}
	if expiry != nil {
		_, err = t.conn.ExecContext(ctx, "INSERT INTO trash_records(seq,group_id,is_root,revision,schema_version,created_at,updated_at,invalid_since)"+
			" SELECT ?,?,?,revision,schema_version,created_at,updated_at,invalid_since FROM "+tbl+" WHERE id=?", seq, group, isRoot, key.id)
		if err != nil {
			return mapError(err)
		}
	}
	result, err := t.conn.ExecContext(ctx, "DELETE FROM "+tbl+" WHERE id=?", key.id)
	if err := affected(result, err); err != nil {
		return err
	}
	if expiry == nil {
		_, err = t.conn.ExecContext(ctx, "DELETE FROM record_secrets WHERE entity=? AND record_id=?", key.entity, key.id)
		if err != nil {
			return mapError(err)
		}
		_, err = t.conn.ExecContext(ctx, "DELETE FROM record_files WHERE entity=? AND record_id=?", key.entity, key.id)
	}
	if err = mapError(err); err != nil {
		return err
	}
	if _, err = t.conn.ExecContext(ctx, "DELETE FROM schedules WHERE entity=? AND record_id=? AND state!='fired'", key.entity, key.id); err != nil {
		return mapError(err)
	}
	if hasWebhookEvent(hooks, "delete") {
		return t.enqueueWebhooks(ctx, key.entity, "delete", deleted, hooks)
	}
	return nil
}
