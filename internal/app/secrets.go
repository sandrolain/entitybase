package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

// RewrapSecrets encrypts the key of every stored secret with the first key of
// the key file. The values do not change. The server must be stopped.
func RewrapSecrets(ctx context.Context, c config.Config) (changed, skipped int, err error) {
	var keys *secrets.Keyring
	if c.Secrets.KeyFile != "" {
		keys, err = secrets.Load(c.Secrets.KeyFile)
		if err != nil {
			return 0, 0, fmt.Errorf("secrets.key_file: %w", err)
		}
	}
	dbPath := databasePath(c.DataDir)
	info, err := os.Stat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, fmt.Errorf("database does not exist: %s", dbPath)
		}
		return 0, 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, 0, fmt.Errorf("database is not a regular file: %s", dbPath)
	}
	lock, err := lockDataDir(c.DataDir)
	if err != nil {
		return 0, 0, err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{BusyTimeout: c.BusyTimeout, Synchronous: c.Synchronous, ReadPoolSize: c.ReadPoolSize})
	if err != nil {
		return 0, 0, fmt.Errorf("open store: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var count int
	err = db.WithTx(ctx, func(tx store.Tx) error {
		scanErr := tx.ScanSecrets(ctx, func(s store.Secret) error {
			if s.Mode == "client" {
				skipped++
				return nil
			}
			if keys == nil {
				return errors.New("secrets.key_file is required for server secrets")
			}
			binding := secrets.Binding{Tenant: s.TenantID, Entity: s.Entity, Record: s.RecordID, Field: s.Field}
			for _, recipient := range s.Recipients {
				if recipient.ID == keys.PrimaryRecipient() {
					continue
				}
				sealed := secrets.Sealed{Version: s.Version, Mode: s.Mode, Recipient: recipient.ID, WrappedKey: recipient.WrappedKey}
				rewrapped, didChange, rewrapErr := keys.Rewrap(binding, sealed)
				if rewrapErr != nil {
					return fmt.Errorf("rewrap secret recipient %s for %s/%s/%s: %w", recipient.ID, s.Entity, s.RecordID, s.Field, rewrapErr)
				}
				if !didChange {
					continue
				}
				if replaceErr := tx.ReplaceSecretRecipient(ctx, s, recipient.ID, store.SecretRecipient{ID: rewrapped.Recipient, WrappedKey: rewrapped.WrappedKey}); replaceErr != nil {
					return fmt.Errorf("replace secret recipient %s for %s/%s/%s: %w", recipient.ID, s.Entity, s.RecordID, s.Field, replaceErr)
				}
				count++
			}
			return nil
		})
		if scanErr != nil {
			return scanErr
		}
		if count == 0 {
			return nil
		}
		return tx.AppendAudit(ctx, store.AuditEntry{ID: uuid.NewString(), Action: "rewrap_secrets", Actor: "cli", OccurredAt: time.Now().UTC(), Details: fmt.Sprintf(`{"changed":%d}`, count)})
	})
	if err != nil {
		return 0, 0, err
	}
	return count, skipped, nil
}

func missingSecretRecipients(ctx context.Context, s interface {
	SecretRecipients(context.Context) ([]string, error)
}, keys *secrets.Keyring) ([]string, error) {
	recipients, err := s.SecretRecipients(ctx)
	if err != nil {
		return nil, err
	}
	return missingRecipients(recipients, keys), nil
}

func missingRecipients(recipients []string, keys *secrets.Keyring) []string {
	var missing []string
	for _, id := range recipients {
		if !keys.Has(id) {
			missing = append(missing, id)
		}
	}
	return missing
}

func warnMissingSecretRecipients(ctx context.Context, ids []string) {
	slog.WarnContext(ctx, "secret fields use unavailable server keys", "recipient_ids", ids)
}
