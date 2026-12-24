package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

func TestScheduledWebhookFireAndReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "schedules.sqlite")
	db, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	definition := []byte(`{"name":"items","schema":{"type":"object","properties":{"when":{"type":"string","format":"date-time"},"enabled":{"type":"boolean"}}},"indexes":["when"],"webhooks":[{"name":"remind","schedule":{"field":"when","filter":"enabled = true"},"url":"https://example.test/hook","secretEnv":"WEBHOOK_SECRET"}]}`)
	schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "when", Kind: "string"}, {Name: "enabled", Kind: "boolean"}}, Indexes: [][]string{{"when"}}}
	due := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	err = db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, definition, "v1", ""); err != nil {
			return err
		}
		if err := tx.InsertRecord(ctx, "items", store.Record{ID: "yes", Data: []byte(`{"when":"` + due + `","enabled":true}`)}); err != nil {
			return err
		}
		if err := tx.InsertRecord(ctx, "items", store.Record{ID: "no", Data: []byte(`{"when":"` + due + `","enabled":false}`)}); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, "items", store.Record{ID: "later", Data: []byte(`{"when":"` + future + `","enabled":true}`)})
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := db.FireSchedules(ctx, time.Now(), 100); err != nil || n != 2 {
		t.Fatalf("FireSchedules=(%d,%v), want processed 2", n, err)
	}
	items, err := db.ListDeliveries(ctx, "pending", 10)
	if err != nil || len(items) != 1 || items[0].Webhook != "remind" || items[0].RecordID != "yes" {
		t.Fatalf("deliveries=%+v err=%v", items, err)
	}
	if n, err := db.FireSchedules(ctx, time.Now(), 100); err != nil || n != 0 {
		t.Fatalf("second FireSchedules=(%d,%v)", n, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if n, err := db.FireSchedules(ctx, time.Now().Add(2*time.Hour), 100); err != nil || n != 1 {
		t.Fatalf("reopen FireSchedules=(%d,%v), want overdue record", n, err)
	}
	deliveries, err := db.ListDeliveries(ctx, "pending", 10)
	if err != nil || len(deliveries) != 2 || deliveries[0].RecordID != "later" && deliveries[1].RecordID != "later" {
		t.Fatalf("deliveries after stopped interval=%+v err=%v", deliveries, err)
	}
}

func TestAdminDeliveryTenantScopeAndRetry(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "deliveries.sqlite"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	for _, row := range []struct{ id, tenant string }{{"other", "b"}, {"mine", "a"}} {
		_, err := db.writer.ExecContext(ctx, `INSERT INTO outbox(id,entity,webhook,event,record_id,tenant_id,revision,data,occurred_at,attempts,next_attempt,status,last_error) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, row.id, "items", "hook", "update", "record", row.tenant, 2, `{"private":true}`, stamp, 4, stamp, "failed", "oops")
		if err != nil {
			t.Fatal(err)
		}
	}
	tenant := "a"
	got, err := db.ListDeliveriesForTenant(ctx, "failed", 1, &tenant)
	if err != nil || len(got) != 1 || got[0].ID != "mine" {
		t.Fatalf("tenant-filtered deliveries=%+v err=%v", got, err)
	}
	if err := db.RetryDeliveryForTenant(ctx, "other", &tenant); err != store.ErrNotFound {
		t.Fatalf("retry other tenant err=%v, want not found", err)
	}
	if err := db.RetryDeliveryForTenant(ctx, "mine", &tenant); err != nil {
		t.Fatal(err)
	}
	if got, err = db.ListDeliveriesForTenant(ctx, "pending", 10, &tenant); err != nil || len(got) != 1 || got[0].Attempts != 0 || got[0].LastError != "" {
		t.Fatalf("retried deliveries=%+v err=%v", got, err)
	}
	if err := db.RetryDeliveryForTenant(ctx, "mine", &tenant); err != store.ErrNotFound {
		t.Fatalf("retry non-failed err=%v, want not found", err)
	}
}

func TestScheduleChangedValueReplansAndDeleteClearsPending(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	definition := []byte(`{"name":"items","schema":{"type":"object","properties":{"when":{"type":"string","format":"date-time"}}},"indexes":["when"],"webhooks":[{"name":"remind","schedule":{"field":"when"},"url":"https://example.test/hook","secretEnv":"WEBHOOK_SECRET"}]}`)
	schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "when", Kind: "string"}}, Indexes: [][]string{{"when"}}, TrashRetention: time.Hour}
	first := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	second := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, definition, "v1", ""); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, "items", store.Record{ID: "a", Data: []byte(`{"when":"` + first + `"}`)})
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		r, err := tx.GetRecord(ctx, "items", "a")
		if err != nil {
			return err
		}
		r.Data = []byte(`{"when":"` + second + `"}`)
		return tx.UpdateRecord(ctx, "items", r, r.Revision)
	}); err != nil {
		t.Fatal(err)
	}
	var value string
	var due int64
	if err := db.reader.QueryRowContext(ctx, "SELECT value,due FROM schedules WHERE entity='items' AND record_id='a'").Scan(&value, &due); err != nil {
		t.Fatal(err)
	}
	parsed, _ := time.Parse(time.RFC3339, second)
	if value != second || due != parsed.UnixMicro() {
		t.Fatalf("schedule value=%q due=%d", value, due)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, schema, "a", 0) }); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.reader.QueryRowContext(ctx, "SELECT count(*) FROM schedules WHERE entity='items' AND record_id='a'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("pending schedule rows after delete=%d", count)
	}
}

func TestSchedulePublicationTimezoneAndRestore(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "when", Kind: "string"}}, Indexes: [][]string{{"when"}}, TrashRetention: time.Hour}
	base := []byte(`{"name":"items","schema":{"type":"object","properties":{"when":{"type":"string","format":"date-time"}}},"indexes":["when"]}`)
	published := []byte(`{"name":"items","schema":{"type":"object","properties":{"when":{"type":"string","format":"date-time"}}},"indexes":["when"],"trash":{"retention":"1h"},"webhooks":[{"name":"remind","schedule":{"field":"when"},"url":"https://example.test/hook","secretEnv":"WEBHOOK_SECRET"}]}`)
	localDue := time.Now().UTC().Add(-time.Hour).In(time.FixedZone("test-offset", 5*60*60)).Format("2006-01-02T15:04:05-07:00")
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, base, "v1", ""); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, "items", store.Record{ID: "old", Data: []byte(`{"when":"` + localDue + `"}`)})
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error { _, err := tx.PublishEntity(ctx, schema, published, "v2", ""); return err }); err != nil {
		t.Fatal(err)
	}
	var state string
	var due int64
	if err := db.reader.QueryRowContext(ctx, "SELECT state,due FROM schedules WHERE entity='items' AND webhook='remind' AND record_id='old'").Scan(&state, &due); err != nil {
		t.Fatal(err)
	}
	parsed, err := time.Parse(time.RFC3339, localDue)
	if err != nil {
		t.Fatal(err)
	}
	if state != "fired" || due != parsed.UnixMicro() {
		t.Fatalf("published past schedule=(%s,%d), want fired %d", state, due, parsed.UnixMicro())
	}
	if n, err := db.FireSchedules(ctx, time.Now().Add(time.Hour), 100); err != nil || n != 0 {
		t.Fatalf("historical schedule emitted: n=%d err=%v", n, err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, schema, "old", 0) }); err != nil {
		t.Fatal(err)
	}
	trash, err := db.ListTrash(ctx, store.TrashQuery{Schema: schema, Limit: 10})
	if err != nil || len(trash.Roots) != 1 {
		t.Fatalf("trash result %+v, %v", trash, err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		return tx.RestoreTrash(ctx, store.TrashQuery{Schema: schema}, trash.Roots[0].GroupID)
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := db.FireSchedules(ctx, time.Now().Add(time.Hour), 100); err != nil || n != 0 {
		t.Fatalf("restored fired schedule emitted: n=%d err=%v", n, err)
	}
}

func TestScheduledValueUsesNestedObjectAtEveryLevel(t *testing.T) {
	value, _, ok := scheduledValue([]byte(`{"settings":{},"remind_at":"2300-01-01T00:00:00Z"}`), "settings.remind_at")
	if ok || value != "" {
		t.Fatalf("scheduledValue read root field: %q, %v", value, ok)
	}
}

func TestScheduleYear2300AndRememberedValue(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	defer func() { _ = db.Close() }()
	definition := []byte(`{"name":"items","schema":{"type":"object","properties":{"when":{"type":"string","format":"date-time"}}},"indexes":["when"],"webhooks":[{"name":"remind","schedule":{"field":"when"},"url":"https://example.test/hook","secretEnv":"WEBHOOK_SECRET"}]}`)
	schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "when", Kind: "string"}}, Indexes: [][]string{{"when"}}}
	a := "2300-01-01T00:00:00Z"
	b := "2300-02-01T00:00:00Z"
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, definition, "v1", ""); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, "items", store.Record{ID: "a", Data: []byte(`{"when":"` + a + `"}`)})
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := db.FireSchedules(ctx, time.Date(2300, 1, 2, 0, 0, 0, 0, time.UTC), 10); err != nil || n != 1 {
		t.Fatalf("year 2300 fire=(%d,%v)", n, err)
	}
	for i, value := range []string{b, a} {
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			r, e := tx.GetRecord(ctx, "items", "a")
			if e != nil {
				return e
			}
			r.Data = []byte(`{"when":"` + value + `"}`)
			return tx.UpdateRecord(ctx, "items", r, r.Revision)
		}); err != nil {
			t.Fatal(err)
		}
		want := 1
		if i == 1 {
			want = 0
		}
		if n, e := db.FireSchedules(ctx, time.Date(2301, 1, 1, 0, 0, 0, 0, time.UTC), 10); e != nil || n != want {
			t.Fatalf("fire value %s=(%d,%v)", value, n, e)
		}
	}
	var count int
	if err := db.reader.QueryRowContext(ctx, "SELECT count(*) FROM schedule_fired WHERE entity='items' AND webhook='remind' AND record_id='a'").Scan(&count); err != nil || count != 2 {
		t.Fatalf("remembered values=%d err=%v", count, err)
	}
}

func TestScheduleFilterRejectsUncompilableContains(t *testing.T) {
	// Filters accepted by parsing must be compilable by the SQL query compiler.
	definition := []byte(`{"name":"items","schema":{"type":"object","properties":{"when":{"type":"string","format":"date-time"},"objects":{"type":"array","items":{"type":"object","properties":{"x":{"type":"string"}}}}}},"indexes":["when"],"webhooks":[{"name":"remind","schedule":{"field":"when","filter":"objects contains \"x\""},"url":"https://example.test/hook","secretEnv":"WEBHOOK_SECRET"}]}`)
	if _, err := registry.Parse(definition); err == nil {
		t.Fatal("expected unsupported contains filter rejection")
	}
}

func TestScheduleReconcileBatchesRecordsAndSkipsIdenticalHooks(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	defer func() { _ = db.Close() }()
	schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "when", Kind: "string"}, {Name: "enabled", Kind: "boolean"}}, Indexes: [][]string{{"when"}}}
	base := `{"name":"items","schema":{"type":"object","properties":{"when":{"type":"string","format":"date-time"},"enabled":{"type":"boolean"}}},"indexes":["when"],"webhooks":[{"name":"remind","schedule":{"field":"when"},"url":"https://example.test/hook","secretEnv":"WEBHOOK_SECRET"}]}`
	withFilter := strings.Replace(base, `"field":"when"}`, `"field":"when","filter":"enabled = true"}`, 1)
	withFilterBytes := []byte(withFilter)
	due := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte(base), "v1", ""); err != nil {
			return err
		}
		for i := 0; i < 501; i++ {
			if err := tx.InsertRecord(ctx, "items", store.Record{ID: fmt.Sprintf("r%03d", i), Data: []byte(`{"when":"` + due + `","enabled":true}`)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, schema, withFilterBytes, "v2", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.reader.QueryRowContext(ctx, "SELECT count(*) FROM schedules WHERE entity='items' AND webhook='remind'").Scan(&count); err != nil || count != 501 {
		t.Fatalf("reconciled schedules=%d err=%v", count, err)
	}
	if _, err := db.writer.ExecContext(ctx, "UPDATE schedules SET state='skipped' WHERE entity='items' AND record_id='r000'"); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, schema, withFilterBytes, "v3", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := db.reader.QueryRowContext(ctx, "SELECT state FROM schedules WHERE entity='items' AND record_id='r000'").Scan(&state); err != nil || state != "skipped" {
		t.Fatalf("identical schedule reconcile state=%q err=%v", state, err)
	}
}
