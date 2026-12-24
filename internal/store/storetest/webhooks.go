package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

func webhookTests(t *testing.T, f Factory) {
	t.Run("scheduled webhook fires once after its due time", func(t *testing.T) {
		ctx := context.Background()
		s := f(t)
		defer func() { _ = s.Close() }()
		schema := store.EntitySchema{Name: "scheduled_items", Fields: []store.Field{{Name: "when", Kind: "string"}, {Name: "enabled", Kind: "boolean"}}, Indexes: [][]string{{"when"}}}
		definition := []byte(`{"name":"scheduled_items","schema":{"type":"object","properties":{"when":{"type":"string","format":"date-time"},"enabled":{"type":"boolean"}}},"indexes":["when"],"webhooks":[{"name":"remind","schedule":{"field":"when","filter":"enabled = true"},"url":"https://example.test/hook","secretEnv":"HOOK_SECRET"}]}`)
		due := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
		if err := s.WithTx(ctx, func(tx store.Tx) error {
			if _, err := tx.PublishEntity(ctx, schema, definition, "v1", "test"); err != nil {
				return err
			}
			if err := tx.InsertRecord(ctx, schema.Name, store.Record{ID: "eligible", Data: []byte(`{"when":"` + due + `","enabled":true}`)}); err != nil {
				return err
			}
			return tx.InsertRecord(ctx, schema.Name, store.Record{ID: "filtered", Data: []byte(`{"when":"` + due + `","enabled":false}`)})
		}); err != nil {
			t.Fatal(err)
		}
		if n, err := s.FireSchedules(ctx, time.Now(), 100); err != nil || n != 2 {
			t.Fatalf("fire schedules=(%d,%v), want 2 processed", n, err)
		}
		if got, err := s.ListDeliveries(ctx, "pending", 10); err != nil || len(got) != 1 || got[0].RecordID != "eligible" || got[0].Event != "remind" {
			t.Fatalf("scheduled deliveries: %#v, %v", got, err)
		}
		if n, err := s.FireSchedules(ctx, time.Now().Add(time.Hour), 100); err != nil || n != 0 {
			t.Fatalf("second schedule pass=(%d,%v)", n, err)
		}
	})

	t.Run("cascade trash and restore", func(t *testing.T) {
		ctx := context.Background()
		s := f(t)
		defer func() { _ = s.Close() }()
		rootSchema := store.EntitySchema{Name: "hook_roots", TrashRetention: time.Hour}
		childSchema := store.EntitySchema{Name: "hook_children", Fields: []store.Field{{Name: "root", Kind: "string"}}, Indexes: [][]string{{"root"}}, Relations: map[string]store.Relation{"root": {Entity: "hook_roots", Kind: "one", OnDelete: "cascade"}}}
		rootDefinition := `{"name":"hook_roots","schema":{"type":"object","properties":{"value":{"type":"string"}}},"webhooks":[{"name":"hook","events":["create","delete"],"url":"https://example.test/hook","secretEnv":"HOOK_SECRET"}]}`
		childDefinition := `{"name":"hook_children","schema":{"type":"object","properties":{"root":{"type":"string"}}},"relations":{"root":{"entity":"hook_roots","kind":"one","onDelete":"cascade"}},"webhooks":[{"name":"hook","events":["create","delete"],"url":"https://example.test/hook","secretEnv":"HOOK_SECRET"}]}`
		if err := s.WithTx(ctx, func(tx store.Tx) error {
			if _, err := tx.PublishEntity(ctx, rootSchema, []byte(rootDefinition), "v1", "test"); err != nil {
				return err
			}
			if _, err := tx.PublishEntity(ctx, childSchema, []byte(childDefinition), "v1", "test"); err != nil {
				return err
			}
			if err := tx.InsertRecord(ctx, rootSchema.Name, store.Record{ID: "root", Data: []byte(`{}`), SchemaVersion: 1}); err != nil {
				return err
			}
			return tx.InsertRecord(ctx, childSchema.Name, store.Record{ID: "child", Data: []byte(`{"root":"root"}`), SchemaVersion: 1})
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.WithTx(ctx, func(tx store.Tx) error {
			return tx.DeleteRecord(ctx, rootSchema, "root", 1)
		}); err != nil {
			t.Fatal(err)
		}
		deleted, err := s.ListDeliveries(ctx, "pending", 10)
		if err != nil || len(deleted) != 4 || countEvent(deleted, "delete") != 2 {
			t.Fatalf("cascade delete deliveries: %#v, %v", deleted, err)
		}
		trashQuery := store.TrashQuery{Schema: rootSchema}
		page, err := s.ListTrash(ctx, trashQuery)
		if err != nil || len(page.Roots) != 1 {
			t.Fatalf("trash roots: %#v, %v", page, err)
		}
		if err := s.WithTx(ctx, func(tx store.Tx) error {
			return tx.RestoreTrash(ctx, trashQuery, page.Roots[0].GroupID)
		}); err != nil {
			t.Fatal(err)
		}
		restored, err := s.ListDeliveries(ctx, "pending", 10)
		if err != nil || len(restored) != 6 || countEvent(restored, "create") != 4 {
			t.Fatalf("restore deliveries: %#v, %v", restored, err)
		}
	})

	ctx := context.Background()
	s := f(t)
	defer func() { _ = s.Close() }()
	schema := store.EntitySchema{Name: "hook_items", Fields: []store.Field{{Name: "value", Kind: "string"}}}
	definition := map[string]any{
		"schema":   map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string"}}},
		"webhooks": []any{map[string]any{"name": "all_events", "events": []string{"create", "update", "delete"}, "url": "https://example.test/hook", "secretEnv": "HOOK_SECRET"}},
	}
	raw, err := json.Marshal(definition)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, raw, "v1", "test"); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, schema.Name, store.Record{ID: "record", Data: []byte(`{"value":"one"}`), SchemaVersion: 1})
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.ListDeliveries(ctx, "pending", 10)
	if err != nil || len(created) != 1 || created[0].Event != "create" || created[0].Webhook != "all_events" {
		t.Fatalf("create delivery: %#v, %v", created, err)
	}
	if len(created[0].ID) != 36 || created[0].Revision != 1 || string(created[0].Data) != `{"value":"one"}` {
		t.Fatalf("unexpected create payload: %#v", created[0])
	}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		return tx.SetRecordInvalid(ctx, schema.Name, "record", 2)
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ListDeliveries(ctx, "pending", 10); err != nil || len(got) != 1 {
		t.Fatalf("invalid marker created delivery: %#v, %v", got, err)
	}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		r, err := tx.GetRecord(ctx, schema.Name, "record")
		if err != nil {
			return err
		}
		r.Data = []byte(`{"value":"two"}`)
		return tx.UpdateRecord(ctx, schema.Name, r, r.Revision)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		return tx.DeleteRecord(ctx, schema, "record", 2)
	}); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListDeliveries(ctx, "pending", 10)
	if err != nil || len(all) != 3 || countEvent(all, "create") != 1 || countEvent(all, "update") != 1 || countEvent(all, "delete") != 1 {
		t.Fatalf("event sequence: %#v, %v", all, err)
	}
	deleteData := false
	for _, delivery := range all {
		if delivery.Event == "delete" {
			deleteData = string(delivery.Data) == `{"value":"two"}` && delivery.Revision == 2
		}
	}
	if !deleteData {
		t.Fatalf("delete delivery did not preserve the last record data: %#v", all)
	}
	if err := s.FailDelivery(ctx, all[0].ID, strings.Repeat("x", 501), time.Now().Add(time.Hour), true); err != nil {
		t.Fatal(err)
	}
	failed, err := s.ListDeliveries(ctx, "failed", 500)
	if err != nil || len(failed) != 1 || failed[0].Attempts != 1 || len(failed[0].LastError) != 500 {
		t.Fatalf("failed delivery: %#v, %v", failed, err)
	}
	if err := s.RetryDelivery(ctx, all[0].ID); err != nil {
		t.Fatal(err)
	}
	pending, err := s.DueDeliveries(ctx, time.Now().Add(time.Second), 1)
	if err != nil || len(pending) != 1 || pending[0].Attempts != 0 {
		t.Fatalf("retried delivery: %#v, %v", pending, err)
	}
	if err := s.CompleteDelivery(ctx, pending[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RetryDelivery(ctx, pending[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("retry pending: %v", err)
	}
	if err := s.PurgeDeliveries(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	failed, err = s.ListDeliveries(ctx, "failed", 10)
	if err != nil || len(failed) != 0 {
		t.Fatalf("purge failed deliveries: %#v, %v", failed, err)
	}

	if err := s.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.InsertRecord(ctx, schema.Name, store.Record{ID: "rolled_back", Data: []byte(`{"value":"no"}`), SchemaVersion: 1}); err != nil {
			return err
		}
		return errors.New("rollback")
	}); err == nil {
		t.Fatal("expected transaction rollback")
	}
	if got, err := s.ListDeliveries(ctx, "pending", 10); err != nil || len(got) != 2 {
		t.Fatalf("rollback delivery: %#v, %v", got, err)
	}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		plain := store.EntitySchema{Name: "plain_items"}
		if _, err := tx.PublishEntity(ctx, plain, []byte(`{"schema":{"type":"object","properties":{"value":{"type":"string"}}}}`), "v1", "test"); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, plain.Name, store.Record{ID: "plain", Data: []byte(`{}`), SchemaVersion: 1})
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ListDeliveries(ctx, "pending", 10); err != nil || len(got) != 2 {
		t.Fatalf("entity without webhook created delivery: %#v, %v", got, err)
	}
}

func countEvent(deliveries []store.Delivery, event string) int {
	count := 0
	for _, delivery := range deliveries {
		if delivery.Event == event {
			count++
		}
	}
	return count
}
