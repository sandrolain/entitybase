package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

func migrateSchedules(ctx context.Context, t *transaction) error {
	_, err := t.conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schedules(entity TEXT NOT NULL, webhook TEXT NOT NULL, record_id TEXT NOT NULL, value TEXT NOT NULL, due INTEGER NOT NULL, state TEXT NOT NULL CHECK(state IN ('pending','fired','skipped')), PRIMARY KEY(entity,webhook,record_id)); CREATE INDEX IF NOT EXISTS idx_schedules_state_due ON schedules(state,due); CREATE TABLE IF NOT EXISTS schedule_fired(entity TEXT NOT NULL, webhook TEXT NOT NULL, record_id TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY(entity,webhook,record_id,value));`)
	return mapError(err)
}

func scheduledValue(data []byte, field string) (string, time.Time, bool) {
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return "", time.Time{}, false
	}
	var raw json.RawMessage
	var ok bool
	var current map[string]json.RawMessage
	current = doc
	parts := strings.Split(field, ".")
	for i, part := range parts {
		raw, ok = current[part]
		if !ok {
			return "", time.Time{}, false
		}
		if i < len(parts)-1 {
			current = nil
			if json.Unmarshal(raw, &current) != nil || current == nil {
				return "", time.Time{}, false
			}
		}
	}
	if string(raw) == "null" {
		return "", time.Time{}, false
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", time.Time{}, false
	}
	due, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return "", time.Time{}, false
	}
	return value, due, true
}

func (t *transaction) updateSchedules(ctx context.Context, entity string, rec store.Record, hooks []registry.Webhook) error {
	for _, hook := range hooks {
		if hook.Schedule == nil {
			continue
		}
		value, due, ok := scheduledValue(rec.Data, hook.Schedule.Field)
		if !ok {
			_, err := t.conn.ExecContext(ctx, "DELETE FROM schedules WHERE entity=? AND webhook=? AND record_id=? AND state!='fired'", entity, hook.Name, rec.ID)
			if err != nil {
				return mapError(err)
			}
			continue
		}
		var fired int
		if err := t.conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM schedule_fired WHERE entity=? AND webhook=? AND record_id=? AND value=?)", entity, hook.Name, rec.ID, value).Scan(&fired); err != nil {
			return mapError(err)
		}
		state := "pending"
		if fired != 0 {
			state = "fired"
		}
		_, err := t.conn.ExecContext(ctx, `INSERT INTO schedules(entity,webhook,record_id,value,due,state) VALUES(?,?,?,?,?,?) ON CONFLICT(entity,webhook,record_id) DO UPDATE SET value=excluded.value,due=excluded.due,state=excluded.state`, entity, hook.Name, rec.ID, value, due.UnixMicro(), state)
		if err != nil {
			return mapError(err)
		}
	}
	return nil
}

func scheduleFilter(h registry.Webhook) string {
	if h.Schedule == nil {
		return ""
	}
	return h.Schedule.Filter
}

// reconcileSchedules rebuilds this entity's schedule rows from its current records.
func (t *transaction) reconcileSchedules(ctx context.Context, entity string, oldHooks, hooks []registry.Webhook) error {
	// Without scheduled webhooks, before or after, there are no rows to rebuild.
	scheduled := func(h registry.Webhook) bool { return h.Schedule != nil }
	if !slices.ContainsFunc(oldHooks, scheduled) && !slices.ContainsFunc(hooks, scheduled) {
		return nil
	}
	identical := func() bool {
		old := map[string]string{}
		for _, h := range oldHooks {
			if h.Schedule != nil {
				old[h.Name] = h.Schedule.Field + "\x00" + h.Schedule.Filter
			}
		}
		current := map[string]string{}
		for _, h := range hooks {
			if h.Schedule != nil {
				current[h.Name] = h.Schedule.Field + "\x00" + h.Schedule.Filter
			}
		}
		if len(old) != len(current) {
			return false
		}
		for name, value := range old {
			if current[name] != value {
				return false
			}
		}
		return true
	}
	if identical() {
		return nil
	}
	oldByName := map[string]registry.Webhook{}
	for _, h := range oldHooks {
		if h.Schedule != nil {
			oldByName[h.Name] = h
		}
	}
	if _, err := t.conn.ExecContext(ctx, "CREATE TEMP TABLE IF NOT EXISTS schedule_previous(entity,webhook,record_id,value,state); DELETE FROM schedule_previous; INSERT INTO schedule_previous SELECT entity,webhook,record_id,value,state FROM schedules WHERE entity=?", entity); err != nil {
		return mapError(err)
	}
	if _, err := t.conn.ExecContext(ctx, "DELETE FROM schedules WHERE entity=?", entity); err != nil {
		return mapError(err)
	}
	tbl, err := table(entity)
	if err != nil {
		return err
	}
	type item struct {
		id   string
		data []byte
	}
	now := time.Now()
	for _, h := range hooks {
		if h.Schedule == nil {
			continue
		}
		old, existed := oldByName[h.Name]
		lastID := ""
		for {
			batchRows, err := t.conn.QueryContext(ctx, "SELECT id,data FROM "+tbl+" WHERE id>? ORDER BY id LIMIT 500", lastID)
			if err != nil {
				return mapError(err)
			}
			batch := make([]item, 0, 500)
			for batchRows.Next() {
				var x item
				if err := batchRows.Scan(&x.id, &x.data); err != nil {
					_ = batchRows.Close()
					return mapError(err)
				}
				batch = append(batch, x)
			}
			if err := errors.Join(batchRows.Err(), batchRows.Close()); err != nil {
				return mapError(err)
			}
			if len(batch) == 0 {
				break
			}
			lastID = batch[len(batch)-1].id
			for _, rec := range batch {
				value, due, ok := scheduledValue(rec.data, h.Schedule.Field)
				if !ok {
					continue
				}
				state := "pending"
				var priorValue, priorState string
				priorErr := t.conn.QueryRowContext(ctx, "SELECT value,state FROM schedule_previous WHERE entity=? AND webhook=? AND record_id=?", entity, h.Name, rec.id).Scan(&priorValue, &priorState)
				hadRow := priorErr == nil
				if priorErr != nil && !errors.Is(priorErr, sql.ErrNoRows) {
					return mapError(priorErr)
				}
				if existed && old.Schedule.Field == h.Schedule.Field && hadRow && priorValue == value {
					state = priorState
					if state == "skipped" && scheduleFilter(old) != scheduleFilter(h) {
						state = "pending"
					}
				} else if !existed || old.Schedule.Field != h.Schedule.Field {
					if !due.After(now) {
						state = "fired"
					}
				}
				var fired int
				if err := t.conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM schedule_fired WHERE entity=? AND webhook=? AND record_id=? AND value=?)", entity, h.Name, rec.id, value).Scan(&fired); err != nil {
					return mapError(err)
				}
				if fired != 0 {
					state = "fired"
				}
				if state == "fired" {
					if _, err := t.conn.ExecContext(ctx, "INSERT OR IGNORE INTO schedule_fired(entity,webhook,record_id,value) VALUES(?,?,?,?)", entity, h.Name, rec.id, value); err != nil {
						return mapError(err)
					}
				}
				_, err := t.conn.ExecContext(ctx, "INSERT INTO schedules(entity,webhook,record_id,value,due,state) VALUES(?,?,?,?,?,?)", entity, h.Name, rec.id, value, due.UnixMicro(), state)
				if err != nil {
					return mapError(err)
				}
			}
		}
	}
	return nil
}

func (d *DB) FireSchedules(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	processed := 0
	err := d.WithTx(ctx, func(tx store.Tx) error {
		t := tx.(*transaction)
		rows, err := t.conn.QueryContext(ctx, `SELECT s.entity,s.webhook,s.record_id FROM schedules s JOIN entities e ON e.name=s.entity WHERE s.state='pending' AND s.due<=? AND e.status='active' ORDER BY s.due,s.entity,s.webhook,s.record_id LIMIT ?`, now.UnixMicro(), limit)
		if err != nil {
			return mapError(err)
		}
		type dueRow struct{ entity, webhook, id string }
		var due []dueRow
		for rows.Next() {
			var x dueRow
			if err := rows.Scan(&x.entity, &x.webhook, &x.id); err != nil {
				_ = rows.Close()
				return mapError(err)
			}
			due = append(due, x)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return mapError(err)
		}
		definitions := map[string]*registry.Entity{}
		for _, x := range due {
			definition := definitions[x.entity]
			if definition == nil {
				version, err := t.GetEntity(ctx, x.entity)
				if err != nil {
					return err
				}
				if definition, err = registry.Parse(version.Definition); err != nil {
					return err
				}
				definitions[x.entity] = definition
			}
			hooks := definition.Webhooks
			var hook *registry.Webhook
			for i := range hooks {
				if hooks[i].Name == x.webhook && hooks[i].Schedule != nil {
					hook = &hooks[i]
					break
				}
			}
			if hook == nil {
				_, err := t.conn.ExecContext(ctx, "DELETE FROM schedules WHERE entity=? AND webhook=? AND record_id=?", x.entity, x.webhook, x.id)
				if err != nil {
					return mapError(err)
				}
				continue
			}
			rec, err := t.GetRecord(ctx, x.entity, x.id)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					_, e := t.conn.ExecContext(ctx, "DELETE FROM schedules WHERE entity=? AND webhook=? AND record_id=?", x.entity, x.webhook, x.id)
					return mapError(e)
				}
				return err
			}
			match := true
			if hook.FilterAST != nil {
				match, err = t.Match(ctx, catalog.Schema(definition), x.id, &store.Access{Rule: hook.FilterAST}, nil)
				if err != nil {
					slog.ErrorContext(ctx, "scheduled webhook filter failed; skipping row", "entity", x.entity, "webhook", x.webhook, "record_id", x.id, "error", err)
					if _, e := t.conn.ExecContext(ctx, "UPDATE schedules SET state='skipped' WHERE entity=? AND webhook=? AND record_id=?", x.entity, x.webhook, x.id); e != nil {
						return mapError(e)
					}
					processed++
					continue
				}
			}
			if match {
				res, err := t.conn.ExecContext(ctx, "INSERT OR IGNORE INTO schedule_fired(entity,webhook,record_id,value) SELECT entity,webhook,record_id,value FROM schedules WHERE entity=? AND webhook=? AND record_id=?", x.entity, x.webhook, x.id)
				if err != nil {
					return mapError(err)
				}
				inserted, err := res.RowsAffected()
				if err != nil {
					return mapError(err)
				}
				if inserted == 0 {
					match = false
				}
			}
			if match {
				if err := t.enqueueScheduled(ctx, x.entity, *hook, rec); err != nil {
					return err
				}
			}
			state := "skipped"
			if match {
				state = "fired"
			}
			if _, err = t.conn.ExecContext(ctx, "UPDATE schedules SET state=? WHERE entity=? AND webhook=? AND record_id=?", state, x.entity, x.webhook, x.id); err != nil {
				return mapError(err)
			}
			processed++
		}
		return nil
	})
	return processed, err
}

func (t *transaction) enqueueScheduled(ctx context.Context, entity string, hook registry.Webhook, rec store.Record) error {
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	occurred := time.Now().UTC()
	_, err = t.conn.ExecContext(ctx, `INSERT INTO outbox(id,entity,webhook,event,record_id,tenant_id,revision,data,occurred_at,attempts,next_attempt,status,last_error) VALUES(?,?,?,?,?,NULLIF(?,''),?,?,?,?,?,'pending','')`, id.String(), entity, hook.Name, hook.Name, rec.ID, rec.TenantID, rec.Revision, string(rec.Data), stamp(occurred), 0, stamp(occurred))
	return mapError(err)
}

func activeWebhooks(raw []byte) ([]registry.Webhook, error) {
	var definition struct {
		Webhooks []registry.Webhook `json:"webhooks"`
	}
	if err := json.Unmarshal(raw, &definition); err != nil {
		return nil, err
	}
	return definition.Webhooks, nil
}

func migrateWebhooks(ctx context.Context, t *transaction) error {
	_, err := t.conn.ExecContext(ctx, `CREATE TABLE outbox(
		id TEXT PRIMARY KEY,
		entity TEXT NOT NULL,
		webhook TEXT NOT NULL,
		event TEXT NOT NULL,
		record_id TEXT NOT NULL,
		tenant_id TEXT,
		revision INTEGER NOT NULL,
		data BLOB NOT NULL,
		occurred_at TEXT NOT NULL,
		attempts INTEGER NOT NULL DEFAULT 0,
		next_attempt TEXT NOT NULL,
		status TEXT NOT NULL CHECK(status IN ('pending','failed')),
		last_error TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX idx_outbox_status_next_attempt ON outbox(status,next_attempt);`)
	return mapError(err)
}

func (t *transaction) enqueueWebhooks(ctx context.Context, entity, event string, record store.Record, hooks []registry.Webhook) error {
	for _, hook := range hooks {
		if !webhookHasEvent(hook, event) {
			continue
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		occurred := time.Now().UTC()
		_, err = t.conn.ExecContext(ctx, `INSERT INTO outbox
			(id,entity,webhook,event,record_id,tenant_id,revision,data,occurred_at,attempts,next_attempt,status,last_error)
			VALUES(?,?,?,?,?,NULLIF(?,''),?,?,?,?,?,'pending','')`,
			id.String(), entity, hook.Name, event, record.ID, record.TenantID, record.Revision,
			string(record.Data), stamp(occurred), 0, stamp(occurred))
		if err != nil {
			return mapError(err)
		}
	}
	return nil
}

func hasWebhookEvent(hooks []registry.Webhook, event string) bool {
	for _, hook := range hooks {
		if webhookHasEvent(hook, event) {
			return true
		}
	}
	return false
}

func webhookHasEvent(hook registry.Webhook, event string) bool {
	for _, configured := range hook.Events {
		if configured == event {
			return true
		}
	}
	return false
}

func (d *DB) DueDeliveries(ctx context.Context, now time.Time, limit int) ([]store.Delivery, error) {
	if limit <= 0 {
		limit = 100
	}
	return listDeliveries(ctx, d.reader, "pending", limit, true, now)
}

func (d *DB) PendingDeliveries(ctx context.Context) (int64, error) {
	var count int64
	err := d.reader.QueryRowContext(ctx, "SELECT count(*) FROM outbox WHERE status='pending'").Scan(&count)
	return count, mapError(err)
}

func (d *DB) CompleteDelivery(ctx context.Context, id string) error {
	result, err := d.writer.ExecContext(ctx, "DELETE FROM outbox WHERE id=?", id)
	return affected(result, err)
}

func (d *DB) FailDelivery(ctx context.Context, id, errText string, next time.Time, final bool) error {
	status := "pending"
	if final {
		status = "failed"
	}
	if len(errText) > 500 {
		errText = errText[:500]
	}
	result, err := d.writer.ExecContext(ctx, `UPDATE outbox SET attempts=attempts+1,next_attempt=?,status=?,last_error=? WHERE id=?`, stamp(next), status, errText, id)
	return affected(result, err)
}

func (d *DB) ListDeliveries(ctx context.Context, status string, limit int) ([]store.Delivery, error) {
	return d.ListDeliveriesForTenant(ctx, status, limit, nil)
}

func (d *DB) ListDeliveriesForTenant(ctx context.Context, status string, limit int, tenant *string) ([]store.Delivery, error) {
	if status != "pending" && status != "failed" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 100
	}
	return listDeliveries(ctx, d.reader, status, min(limit, 200), false, time.Time{}, tenant)
}

func (d *DB) RetryDelivery(ctx context.Context, id string) error {
	return d.RetryDeliveryForTenant(ctx, id, nil)
}

func (d *DB) RetryDeliveryForTenant(ctx context.Context, id string, tenant *string) error {
	stmt := `UPDATE outbox SET status='pending',attempts=0,next_attempt=?,last_error='' WHERE id=? AND status='failed'`
	args := []any{stamp(time.Now().UTC()), id}
	if tenant != nil {
		stmt += ` AND tenant_id IS NULLIF(?, '')`
		args = append(args, *tenant)
	}
	result, err := d.writer.ExecContext(ctx, stmt, args...)
	return affected(result, err)
}

func (d *DB) PurgeDeliveries(ctx context.Context, before time.Time) error {
	_, err := d.writer.ExecContext(ctx, "DELETE FROM outbox WHERE status='failed' AND next_attempt<?", stamp(before))
	return mapError(err)
}

func listDeliveries(ctx context.Context, q querier, status string, limit int, due bool, now time.Time, tenants ...*string) ([]store.Delivery, error) {
	stmt := `SELECT id,entity,webhook,event,record_id,COALESCE(tenant_id,''),revision,data,occurred_at,attempts,next_attempt,status,last_error FROM outbox WHERE status=?`
	args := []any{status}
	if due {
		stmt += " AND next_attempt<=?"
		args = append(args, stamp(now))
	}
	if len(tenants) > 0 && tenants[0] != nil {
		stmt += ` AND tenant_id IS NULLIF(?, '')`
		args = append(args, *tenants[0])
	}
	stmt += " ORDER BY next_attempt,id LIMIT ?"
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.Delivery, 0)
	for rows.Next() {
		var delivery store.Delivery
		var occurred, next string
		if err := rows.Scan(&delivery.ID, &delivery.Entity, &delivery.Webhook, &delivery.Event,
			&delivery.RecordID, &delivery.TenantID, &delivery.Revision, &delivery.Data,
			&occurred, &delivery.Attempts, &next, &delivery.Status, &delivery.LastError); err != nil {
			return nil, mapError(err)
		}
		delivery.OccurredAt, err = time.Parse(time.RFC3339Nano, occurred)
		if err != nil {
			return nil, err
		}
		delivery.NextAttempt, err = time.Parse(time.RFC3339Nano, next)
		if err != nil {
			return nil, err
		}
		out = append(out, delivery)
	}
	return out, mapError(rows.Err())
}
