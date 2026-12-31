package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func TestRewrapSecrets(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	oldKey, newKey := secrets.GenerateKey(), secrets.GenerateKey()
	oldRing, err := secrets.Parse([]byte(oldKey))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(ctx, databasePath(dataDir), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	const total = 207
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		for i := 0; i < total; i++ {
			id := fmt.Sprintf("record-%03d", i)
			binding := secrets.Binding{Tenant: "tenant", Entity: "items", Record: id, Field: "token"}
			sealed, err := oldRing.Seal(binding, []byte("secret"))
			if err != nil {
				return err
			}
			if err := tx.SetSecret(ctx, store.Secret{Entity: binding.Entity, RecordID: id, TenantID: binding.Tenant, Field: binding.Field, Mode: sealed.Mode, Version: sealed.Version, Ciphertext: sealed.Ciphertext, Recipients: []store.SecretRecipient{{ID: sealed.Recipient, WrappedKey: sealed.WrappedKey}}}); err != nil {
				return err
			}
		}
		return tx.SetSecret(ctx, store.Secret{Entity: "items", RecordID: "client", TenantID: "tenant", Field: "token", Mode: "client", Version: 2, Ciphertext: []byte(`{"opaque":true}`), Recipients: []store.SecretRecipient{{ID: "hpke:0123456789abcdef0123456789abcdef", WrappedKey: []byte("client-wrap")}}})
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dataDir, "keys")
	writeKeys(t, keyFile, newKey+"\n"+oldKey)
	c := config.Config{DataDir: dataDir, Secrets: config.SecretsConfig{KeyFile: keyFile}}
	changed, skipped, err := RewrapSecrets(ctx, c)
	if err != nil || changed != total || skipped != 1 {
		t.Fatalf("RewrapSecrets() = %d, %v; want %d, nil", changed, err, total)
	}
	writeKeys(t, keyFile, newKey)
	newOnly, err := secrets.Load(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	db, err = sqlite.Open(ctx, databasePath(dataDir), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for i := 0; i < total; i++ {
		id := fmt.Sprintf("record-%03d", i)
		var value []byte
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			secret, err := tx.GetSecret(ctx, "items", id, "token")
			if err != nil {
				return err
			}
			if len(secret.Recipients) != 1 || !newOnly.Has(secret.Recipients[0].ID) {
				t.Fatalf("record %s recipients = %+v", id, secret.Recipients)
			}
			value, err = newOnly.Open(secrets.Binding{Tenant: secret.TenantID, Entity: secret.Entity, Record: secret.RecordID, Field: secret.Field}, secrets.Sealed{Version: secret.Version, Mode: secret.Mode, Ciphertext: secret.Ciphertext, Recipient: secret.Recipients[0].ID, WrappedKey: secret.Recipients[0].WrappedKey})
			return err
		}); err != nil || string(value) != "secret" {
			t.Fatalf("open record %s = %q, %v", id, value, err)
		}
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		got, err := tx.GetSecret(ctx, "items", "client", "token")
		if err != nil {
			return err
		}
		if got.Mode != "client" || string(got.Ciphertext) != `{"opaque":true}` || len(got.Recipients) != 1 || got.Recipients[0].ID != "hpke:0123456789abcdef0123456789abcdef" || string(got.Recipients[0].WrappedKey) != "client-wrap" {
			t.Fatalf("rewrap changed client secret: %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	changed, skipped, err = RewrapSecrets(ctx, c)
	if err != nil || changed != 0 || skipped != 1 {
		t.Fatalf("second RewrapSecrets() = %d, %v; want 0, nil", changed, err)
	}
	audit, err := db.ListAudit(ctx, 10)
	if err != nil || len(audit) != 1 || audit[0].Action != "rewrap_secrets" || audit[0].Actor != "cli" {
		t.Fatalf("audit = %+v, %v; want one rewrap_secrets entry by cli", audit, err)
	}
}

func TestRestoreBeforeRotationKeepsOldRecipient(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	oldKey, newKey := secrets.GenerateKey(), secrets.GenerateKey()
	oldRing, _ := secrets.Parse([]byte(oldKey))
	db, err := sqlite.Open(ctx, databasePath(dataDir), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	binding := secrets.Binding{Entity: "items", Record: "record", Field: "token"}
	sealed, err := oldRing.Seal(binding, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		return tx.SetSecret(ctx, store.Secret{Entity: binding.Entity, RecordID: binding.Record, Field: binding.Field, Mode: sealed.Mode, Version: sealed.Version, Ciphertext: sealed.Ciphertext, Recipients: []store.SecretRecipient{{ID: sealed.Recipient, WrappedKey: sealed.WrappedKey}}})
	}); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "before.db")
	if err := sqlite.Backup(ctx, databasePath(dataDir), backup, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dataDir, "keys")
	writeKeys(t, keyFile, newKey+"\n"+oldKey)
	c := config.Config{DataDir: dataDir, Secrets: config.SecretsConfig{KeyFile: keyFile}}
	if _, _, err := RewrapSecrets(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, c, backup); err != nil {
		t.Fatal(err)
	}
	db, err = sqlite.Open(ctx, databasePath(dataDir), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		got, err := tx.GetSecret(ctx, binding.Entity, binding.Record, binding.Field)
		if err != nil {
			return err
		}
		if len(got.Recipients) != 1 || got.Recipients[0].ID != oldRing.PrimaryRecipient() {
			return fmt.Errorf("restored recipient = %+v", got.Recipients)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRewrapSecretsFailuresLeaveRowsUntouched(t *testing.T) {
	for _, altered := range []bool{false, true} {
		name := "missing key"
		if altered {
			name = "altered value"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dataDir := t.TempDir()
			oldKey, newKey := secrets.GenerateKey(), secrets.GenerateKey()
			oldRing, _ := secrets.Parse([]byte(oldKey))
			db, err := sqlite.Open(ctx, databasePath(dataDir), sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				id := fmt.Sprintf("record-%d", i)
				binding := secrets.Binding{Entity: "items", Record: id, Field: "token"}
				sealed, err := oldRing.Seal(binding, []byte("secret"))
				if err != nil {
					t.Fatal(err)
				}
				if altered && i == 1 {
					sealed.WrappedKey[0] ^= 0xff
				}
				if err := db.WithTx(ctx, func(tx store.Tx) error {
					return tx.SetSecret(ctx, store.Secret{Entity: binding.Entity, RecordID: id, Field: binding.Field, Mode: sealed.Mode, Version: sealed.Version, Ciphertext: sealed.Ciphertext, Recipients: []store.SecretRecipient{{ID: sealed.Recipient, WrappedKey: sealed.WrappedKey}}})
				}); err != nil {
					t.Fatal(err)
				}
			}
			before := make(map[string][]byte)
			if err := db.WithTx(ctx, func(tx store.Tx) error {
				for i := 0; i < 2; i++ {
					s, err := tx.GetSecret(ctx, "items", fmt.Sprintf("record-%d", i), "token")
					if err != nil {
						return err
					}
					before[s.RecordID] = append([]byte(nil), s.Recipients[0].WrappedKey...)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			keyFile := filepath.Join(dataDir, "keys")
			values := newKey + "\n" + oldKey
			if !altered {
				values = newKey
			}
			writeKeys(t, keyFile, values)
			changed, _, err := RewrapSecrets(ctx, config.Config{DataDir: dataDir, Secrets: config.SecretsConfig{KeyFile: keyFile}})
			if err == nil || changed != 0 {
				t.Fatalf("RewrapSecrets() = %d, %v; want error and no changes", changed, err)
			}
			db, err = sqlite.Open(ctx, databasePath(dataDir), sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			if err := db.WithTx(ctx, func(tx store.Tx) error {
				for i := 0; i < 2; i++ {
					s, err := tx.GetSecret(ctx, "items", fmt.Sprintf("record-%d", i), "token")
					if err != nil {
						return err
					}
					if string(s.Recipients[0].WrappedKey) != string(before[s.RecordID]) {
						return errors.New("failed rotation changed a recipient row")
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRewrapSecretsFailsWhileDataDirLocked(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.WriteFile(databasePath(dataDir), []byte("database placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dataDir, "keys")
	writeKeys(t, keyFile, secrets.GenerateKey())
	lock, err := lockDataDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if _, _, err := RewrapSecrets(context.Background(), config.Config{DataDir: dataDir, Secrets: config.SecretsConfig{KeyFile: keyFile}}); err == nil {
		t.Fatal("RewrapSecrets succeeded while data directory was locked")
	}
}

func TestRewrapSecretsCancelledDuringScanRollsBack(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	oldKey, newKey := secrets.GenerateKey(), secrets.GenerateKey()
	oldRing, _ := secrets.Parse([]byte(oldKey))
	db, err := sqlite.Open(ctx, databasePath(dataDir), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 120; i++ {
		id := fmt.Sprintf("record-%03d", i)
		binding := secrets.Binding{Entity: "items", Record: id, Field: "token"}
		sealed, err := oldRing.Seal(binding, []byte("secret"))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			return tx.SetSecret(ctx, store.Secret{Entity: binding.Entity, RecordID: id, Field: binding.Field, Mode: sealed.Mode, Version: sealed.Version, Ciphertext: sealed.Ciphertext, Recipients: []store.SecretRecipient{{ID: sealed.Recipient, WrappedKey: sealed.WrappedKey}}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dataDir, "keys")
	writeKeys(t, keyFile, newKey+"\n"+oldKey)
	cancel := &cancelAfterDone{Context: context.Background(), done: make(chan struct{}), after: 100}
	if changed, _, err := RewrapSecrets(cancel, config.Config{DataDir: dataDir, Secrets: config.SecretsConfig{KeyFile: keyFile}}); err == nil || changed != 0 {
		t.Fatalf("RewrapSecrets() = %d, %v; want cancellation and no changes", changed, err)
	}
	db, err = sqlite.Open(ctx, databasePath(dataDir), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		return tx.ScanSecrets(ctx, func(s store.Secret) error {
			if len(s.Recipients) != 1 || s.Recipients[0].ID != oldRing.PrimaryRecipient() {
				return fmt.Errorf("cancelled rotation changed %s", s.RecordID)
			}
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
}

type cancelAfterDone struct {
	context.Context
	done  chan struct{}
	after int64
	calls atomic.Int64
	once  sync.Once
}

func (c *cancelAfterDone) Done() <-chan struct{} {
	if c.calls.Add(1) >= c.after {
		c.once.Do(func() { close(c.done) })
	}
	return c.done
}

func (c *cancelAfterDone) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}

func TestMissingSecretRecipientWarningContainsOnlyIDs(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	defer slog.SetDefault(previous)
	warnMissingSecretRecipients(context.Background(), []string{"server:1234abcd"})
	message := output.String()
	if !strings.Contains(message, "server:1234abcd") || strings.Contains(message, "entity") || strings.Contains(message, "record") || strings.Contains(message, "wrapped") {
		t.Fatalf("warning = %q", message)
	}
}

func writeKeys(t *testing.T, path, values string) {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(values[:base64.StdEncoding.EncodedLen(32)])
	if err != nil || len(decoded) != 32 {
		t.Fatalf("invalid test key: %v", err)
	}
	if err := os.WriteFile(path, []byte(values), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRestoreMixedSecretModesWithoutClientKey(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sqlite.Open(ctx, databasePath(dir), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	server := store.Secret{Entity: "items", RecordID: "server", TenantID: "t", Field: "value", Mode: "server", Version: 2, Ciphertext: []byte("server-ciphertext"), Recipients: []store.SecretRecipient{{ID: "server:key", WrappedKey: []byte("server-wrap")}}}
	client := store.Secret{Entity: "items", RecordID: "client", TenantID: "t", Field: "value", Mode: "client", Version: 2, Ciphertext: []byte(`{"sealed":true}`), Recipients: []store.SecretRecipient{{ID: "hpke:0123456789abcdef0123456789abcdef", WrappedKey: []byte("client-wrap")}}}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.SetSecret(ctx, server); err != nil {
			return err
		}
		return tx.SetSecret(ctx, client)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, "backup.db")
	if err := Backup(ctx, config.Config{DataDir: dir}, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(databasePath(dir)); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, config.Config{DataDir: dir}, backup); err != nil {
		t.Fatal(err)
	}
	db, err = sqlite.Open(ctx, databasePath(dir), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		for _, want := range []store.Secret{server, client} {
			got, err := tx.GetSecret(ctx, want.Entity, want.RecordID, want.Field)
			if err != nil {
				return err
			}
			if got.Mode != want.Mode || string(got.Ciphertext) != string(want.Ciphertext) || len(got.Recipients) != 1 || got.Recipients[0].ID != want.Recipients[0].ID || string(got.Recipients[0].WrappedKey) != string(want.Recipients[0].WrappedKey) {
				t.Fatalf("restored %s secret = %+v", want.Mode, got)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
