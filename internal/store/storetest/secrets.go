package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

func secretTests(t *testing.T, f Factory) {
	ctx := context.Background()
	db := f(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	schema := store.EntitySchema{Name: "secret_records", TrashRetention: time.Hour}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte(`{"name":"secret_records","schema":{"type":"object","properties":{}}}`), "v1", ""); err != nil {
			return err
		}
		for _, id := range []string{"a", "b"} {
			if err := tx.InsertRecord(ctx, schema.Name, store.Record{ID: id, TenantID: map[string]string{"a": "one", "b": "two"}[id], Data: []byte("{}")}); err != nil {
				return err
			}
		}
		if err := tx.SetSecret(ctx, store.Secret{Entity: schema.Name, RecordID: "a", TenantID: "one", Field: "z", Mode: "server", Version: 1, Ciphertext: []byte{1, 2}, UpdatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Recipients: []store.SecretRecipient{{ID: "bob", WrappedKey: []byte{7}}, {ID: "alice", WrappedKey: []byte{8}}}}); err != nil {
			return err
		}
		return tx.SetSecret(ctx, store.Secret{Entity: schema.Name, RecordID: "b", TenantID: "two", Field: "client", Mode: "client", Version: 2, Ciphertext: []byte{9}, Recipients: []store.SecretRecipient{{ID: "hpke:client", WrappedKey: []byte{10}}}})
	}); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		count, err := tx.CountClientSecretsWithoutRecipient(ctx, schema.Name, "client", "hpke:other")
		if err != nil || count != 1 {
			t.Fatalf("count without recovery: %d %v", count, err)
		}
		count, err = tx.CountClientSecretsWithoutRecipient(ctx, schema.Name, "client", "hpke:client")
		if err != nil || count != 0 {
			t.Fatalf("count with recovery: %d %v", count, err)
		}
		if err := tx.DeleteRecord(ctx, schema, "b", 0); err != nil {
			return err
		}
		count, err = tx.CountClientSecretsWithoutRecipient(ctx, schema.Name, "client", "hpke:other")
		if err != nil || count != 1 {
			t.Fatalf("count trashed client value: %d %v", count, err)
		}
		page, err := tx.ListTrash(ctx, store.TrashQuery{Schema: schema})
		if err != nil {
			return err
		}
		for _, root := range page.Roots {
			if root.ID == "b" {
				return tx.RestoreTrash(ctx, store.TrashQuery{Schema: schema}, root.GroupID)
			}
		}
		return errors.New("trashed client record not found")
	}); err != nil {
		t.Fatalf("trash client value: %v", err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		return tx.SetSecret(ctx, store.Secret{Entity: schema.Name, RecordID: "a", TenantID: "one", Field: "a", Mode: "sealed", Version: 2, Ciphertext: []byte{3}})
	}); err != nil {
		t.Fatalf("second secret: %v", err)
	}
	infos, err := db.ListSecrets(ctx, schema.Name, "a")
	if err != nil || len(infos) != 2 || infos[0].Field != "a" || infos[1].Field != "z" {
		t.Fatalf("list secrets: %+v %v", infos, err)
	}
	if err := db.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		got, err := view.ListSecrets(ctx, schema.Name, "a")
		if err != nil || len(got) != 2 {
			t.Fatalf("snapshot secrets: %+v %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ids, err := db.SecretRecipients(ctx)
	if err != nil || len(ids) != 2 || ids[0] != "alice" || ids[1] != "bob" {
		t.Fatalf("recipients: %v %v", ids, err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		clients, err := tx.CountSecretsByMode(ctx, schema.Name, "client", "client")
		if err != nil || clients != 1 {
			t.Fatalf("count client mode: %d %v", clients, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err = db.WithTx(ctx, func(tx store.Tx) error {
		got, err := tx.GetSecret(ctx, schema.Name, "a", "z")
		if err != nil || string(got.Ciphertext) != string([]byte{1, 2}) || len(got.Recipients) != 2 {
			t.Fatalf("get secret: %+v %v", got, err)
		}
		if err := tx.ReplaceSecretRecipient(ctx, got, "alice", store.SecretRecipient{ID: "carol", WrappedKey: []byte{9}}); err != nil {
			return err
		}
		if err := tx.ReplaceSecretRecipient(ctx, got, "missing", store.SecretRecipient{ID: "d"}); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("replace missing recipient: %v", err)
		}
		all, err := tx.CountSecrets(ctx, schema.Name, "z", nil)
		if err != nil || all != 1 {
			t.Fatalf("count all: %d %v", all, err)
		}
		tenant := "one"
		count, err := tx.CountSecrets(ctx, schema.Name, "z", &tenant)
		if err != nil || count != 1 {
			t.Fatalf("count tenant: %d %v", count, err)
		}
		var scanned int
		if err := tx.ScanSecrets(ctx, func(s store.Secret) error {
			scanned++
			if s.Ciphertext != nil {
				t.Fatalf("scan returned ciphertext")
			}
			if s.Field == "a" {
				return tx.RemoveSecret(ctx, s.Entity, s.RecordID, s.Field)
			}
			return nil
		}); err != nil {
			return err
		}
		if scanned != 3 {
			t.Fatalf("scanned %d secrets", scanned)
		}
		n, err := tx.RemoveSecretField(ctx, schema.Name, "z")
		if err != nil || n != 1 {
			t.Fatalf("remove field: %d %v", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		return tx.SetSecret(ctx, store.Secret{Entity: schema.Name, RecordID: "a", TenantID: "one", Field: "secret", Mode: "m", Version: 1, Ciphertext: []byte{4}})
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, schema, "a", 0) }); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		got, err := tx.GetSecret(ctx, schema.Name, "a", "secret")
		if err != nil || string(got.Ciphertext) != string([]byte{4}) {
			t.Fatalf("trash lost secret: %+v %v", got, err)
		}
		page, err := tx.ListTrash(ctx, store.TrashQuery{Schema: schema})
		if err != nil || len(page.Roots) != 1 {
			return err
		}
		if err := tx.RestoreTrash(ctx, store.TrashQuery{Schema: schema}, page.Roots[0].GroupID); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, schema, "a", 0) }); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		page, err := tx.ListTrash(ctx, store.TrashQuery{Schema: schema})
		if err != nil {
			return err
		}
		return tx.PurgeTrash(ctx, store.TrashQuery{Schema: schema}, page.Roots[0].GroupID)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.GetSecret(ctx, schema.Name, "a", "secret")
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("purge retained secret: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.RemoveSecret(ctx, schema.Name, "missing", "field"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("remove missing secret: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	expiring := f(t)
	defer func() {
		if err := expiring.Close(); err != nil {
			t.Error(err)
		}
	}()
	short := store.EntitySchema{Name: "expiring_secrets", TrashRetention: time.Nanosecond}
	if err := expiring.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, short, []byte(`{"name":"expiring_secrets","schema":{"type":"object","properties":{}}}`), "v1", ""); err != nil {
			return err
		}
		if err := tx.InsertRecord(ctx, short.Name, store.Record{ID: "expired", Data: []byte("{}")}); err != nil {
			return err
		}
		return tx.SetSecret(ctx, store.Secret{Entity: short.Name, RecordID: "expired", Field: "f", Mode: "m", Version: 1, Ciphertext: []byte{5}})
	}); err != nil {
		t.Fatal(err)
	}
	if err := expiring.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, short, "expired", 0) }); err != nil {
		t.Fatal(err)
	}
	purge, ok := expiring.(interface {
		PurgeTombstones(context.Context, time.Time) error
	})
	if !ok {
		t.Fatal("store does not expose tombstone retention purge")
	}
	if err := purge.PurgeTombstones(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := expiring.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.GetSecret(ctx, short.Name, "expired", "f")
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("retention kept expired secret: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	plain := store.EntitySchema{Name: "plain_secret_records"}
	if err := expiring.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, plain, []byte(`{"name":"plain_secret_records","schema":{"type":"object","properties":{}}}`), "v1", ""); err != nil {
			return err
		}
		if err := tx.InsertRecord(ctx, plain.Name, store.Record{ID: "gone", Data: []byte("{}")}); err != nil {
			return err
		}
		return tx.SetSecret(ctx, store.Secret{Entity: plain.Name, RecordID: "gone", Field: "f", Mode: "m", Version: 1, Ciphertext: []byte{6}})
	}); err != nil {
		t.Fatal(err)
	}
	if err := expiring.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, plain, "gone", 0) }); err != nil {
		t.Fatal(err)
	}
	if err := expiring.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.GetSecret(ctx, plain.Name, "gone", "f")
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("no-trash delete kept secret: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	root := store.EntitySchema{Name: "secret_roots"}
	child := store.EntitySchema{Name: "secret_children", Fields: []store.Field{{Name: "parent", Kind: "string"}}, Indexes: [][]string{{"parent"}}, Relations: map[string]store.Relation{"parent": {Entity: root.Name, Kind: "one", OnDelete: "cascade"}}}
	if err := expiring.WithTx(ctx, func(tx store.Tx) error {
		for _, d := range []struct {
			schema store.EntitySchema
			raw    string
		}{{root, `{"name":"secret_roots","schema":{"type":"object","properties":{}}}`}, {child, `{"name":"secret_children","schema":{"type":"object","properties":{"parent":{"type":"string"}}},"relations":{"parent":{"entity":"secret_roots","kind":"one","onDelete":"cascade"}}}`}} {
			if _, err := tx.PublishEntity(ctx, d.schema, []byte(d.raw), "v1", ""); err != nil {
				return err
			}
		}
		if err := tx.InsertRecord(ctx, root.Name, store.Record{ID: "root", Data: []byte("{}")}); err != nil {
			return err
		}
		if err := tx.InsertRecord(ctx, child.Name, store.Record{ID: "child", Data: []byte(`{"parent":"root"}`)}); err != nil {
			return err
		}
		for _, s := range []store.Secret{{Entity: root.Name, RecordID: "root", Field: "f", Mode: "m", Version: 1, Ciphertext: []byte{1}}, {Entity: child.Name, RecordID: "child", Field: "f", Mode: "m", Version: 1, Ciphertext: []byte{2}}} {
			if err := tx.SetSecret(ctx, s); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := expiring.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, root, "root", 0) }); err != nil {
		t.Fatal(err)
	}
	if err := expiring.WithTx(ctx, func(tx store.Tx) error {
		for _, s := range []store.Secret{{Entity: root.Name, RecordID: "root", Field: "f"}, {Entity: child.Name, RecordID: "child", Field: "f"}} {
			if _, err := tx.GetSecret(ctx, s.Entity, s.RecordID, s.Field); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("cascade retained secret %s/%s: %v", s.Entity, s.RecordID, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
