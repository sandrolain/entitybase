package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

// ReadSecretRecipients reads recipient IDs without migrating the database.
func ReadSecretRecipients(ctx context.Context, path string) ([]string, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: absPath}
	query := dsn.Query()
	query.Set("mode", "ro")
	dsn.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='record_secret_recipients')").Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, "SELECT DISTINCT r.recipient FROM record_secret_recipients r JOIN record_secrets s USING(entity,record_id,field) WHERE s.mode='server' ORDER BY r.recipient")
	if err != nil {
		return nil, fmt.Errorf("read secret recipients: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var recipients []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		recipients = append(recipients, id)
	}
	return recipients, rows.Err()
}

func migrateSecrets(ctx context.Context, t *transaction) error {
	_, err := t.conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS record_secrets(
		entity TEXT NOT NULL, record_id TEXT NOT NULL, tenant_id TEXT NOT NULL, field TEXT NOT NULL,
		mode TEXT NOT NULL, version INTEGER NOT NULL CHECK(version>0), ciphertext BLOB NOT NULL,
		updated_at TEXT NOT NULL, PRIMARY KEY(entity,record_id,field)
	);
	CREATE TABLE IF NOT EXISTS record_secret_recipients(
		entity TEXT NOT NULL, record_id TEXT NOT NULL, field TEXT NOT NULL, recipient TEXT NOT NULL,
		wrapped_key BLOB NOT NULL,
		PRIMARY KEY(entity,record_id,field,recipient),
		FOREIGN KEY(entity,record_id,field) REFERENCES record_secrets(entity,record_id,field) ON DELETE CASCADE
	);
	CREATE INDEX IF NOT EXISTS idx_record_secrets_tenant ON record_secrets(entity,field,tenant_id);`)
	return mapError(err)
}

type secretQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const secretColumns = "entity,record_id,tenant_id,field,mode,version,ciphertext,updated_at"

func scanSecret(row scanner) (store.Secret, error) {
	var s store.Secret
	var updated string
	if err := row.Scan(&s.Entity, &s.RecordID, &s.TenantID, &s.Field, &s.Mode, &s.Version, &s.Ciphertext, &updated); err != nil {
		return s, mapError(err)
	}
	var err error
	s.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	return s, err
}

func secretRecipients(ctx context.Context, db secretQuerier, entity, recordID, field string) ([]store.SecretRecipient, error) {
	rows, err := db.QueryContext(ctx, "SELECT recipient,wrapped_key FROM record_secret_recipients WHERE entity=? AND record_id=? AND field=? ORDER BY recipient", entity, recordID, field)
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.SecretRecipient{}
	for rows.Next() {
		var r store.SecretRecipient
		if err := rows.Scan(&r.ID, &r.WrappedKey); err != nil {
			return nil, mapError(err)
		}
		out = append(out, r)
	}
	return out, mapError(rows.Err())
}

func listSecrets(ctx context.Context, db secretQuerier, entity, recordID string) ([]store.SecretInfo, error) {
	rows, err := db.QueryContext(ctx, "SELECT field,updated_at,mode FROM record_secrets WHERE entity=? AND record_id=? ORDER BY field", entity, recordID)
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.SecretInfo{}
	for rows.Next() {
		var info store.SecretInfo
		var updated string
		if err := rows.Scan(&info.Field, &updated, &info.Mode); err != nil {
			return nil, mapError(err)
		}
		info.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	if err := mapError(rows.Err()); err != nil {
		return nil, err
	}
	for i := range out {
		recipients, err := secretRecipients(ctx, db, entity, recordID, out[i].Field)
		if err != nil {
			return nil, err
		}
		for _, recipient := range recipients {
			out[i].Recipients = append(out[i].Recipients, recipient.ID)
		}
	}
	return out, nil
}

func getSecret(ctx context.Context, db secretQuerier, entity, recordID, field string) (store.Secret, error) {
	s, err := scanSecret(db.QueryRowContext(ctx, "SELECT "+secretColumns+" FROM record_secrets WHERE entity=? AND record_id=? AND field=?", entity, recordID, field))
	if errors.Is(err, sql.ErrNoRows) {
		return store.Secret{}, store.ErrNotFound
	}
	if err != nil {
		return store.Secret{}, err
	}
	s.Recipients, err = secretRecipients(ctx, db, entity, recordID, field)
	return s, err
}

func (d *DB) ListSecrets(ctx context.Context, entity, recordID string) ([]store.SecretInfo, error) {
	return listSecrets(ctx, d.reader, entity, recordID)
}
func (v readSnapshot) ListSecrets(ctx context.Context, entity, recordID string) ([]store.SecretInfo, error) {
	return listSecrets(ctx, v.tx, entity, recordID)
}
func (t *transaction) ListSecrets(ctx context.Context, entity, recordID string) ([]store.SecretInfo, error) {
	return listSecrets(ctx, t.conn, entity, recordID)
}

func (d *DB) SecretRecipients(ctx context.Context) ([]string, error) {
	rows, err := d.reader.QueryContext(ctx, "SELECT DISTINCT r.recipient FROM record_secret_recipients r JOIN record_secrets s USING(entity,record_id,field) WHERE s.mode='server' ORDER BY r.recipient")
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapError(err)
		}
		out = append(out, id)
	}
	return out, mapError(rows.Err())
}

func (t *transaction) GetSecret(ctx context.Context, entity, recordID, field string) (store.Secret, error) {
	return getSecret(ctx, t.conn, entity, recordID, field)
}

func (t *transaction) SetSecret(ctx context.Context, s store.Secret) error {
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = time.Now().UTC()
	}
	if _, err := t.conn.ExecContext(ctx, "INSERT INTO record_secrets("+secretColumns+") VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(entity,record_id,field) DO UPDATE SET tenant_id=excluded.tenant_id,mode=excluded.mode,version=excluded.version,ciphertext=excluded.ciphertext,updated_at=excluded.updated_at", s.Entity, s.RecordID, s.TenantID, s.Field, s.Mode, s.Version, s.Ciphertext, s.UpdatedAt.UTC().Format(time.RFC3339Nano)); err != nil {
		return mapError(err)
	}
	if _, err := t.conn.ExecContext(ctx, "DELETE FROM record_secret_recipients WHERE entity=? AND record_id=? AND field=?", s.Entity, s.RecordID, s.Field); err != nil {
		return mapError(err)
	}
	for _, r := range s.Recipients {
		if _, err := t.conn.ExecContext(ctx, "INSERT INTO record_secret_recipients(entity,record_id,field,recipient,wrapped_key) VALUES(?,?,?,?,?)", s.Entity, s.RecordID, s.Field, r.ID, r.WrappedKey); err != nil {
			return mapError(err)
		}
	}
	return nil
}

func (t *transaction) RemoveSecret(ctx context.Context, entity, recordID, field string) error {
	result, err := t.conn.ExecContext(ctx, "DELETE FROM record_secrets WHERE entity=? AND record_id=? AND field=?", entity, recordID, field)
	return affected(result, err)
}

func (t *transaction) CountSecrets(ctx context.Context, entity, field string, tenant *string) (int, error) {
	query := "SELECT count(*) FROM record_secrets WHERE entity=? AND field=?"
	args := []any{entity, field}
	if tenant != nil {
		query += " AND tenant_id=?"
		args = append(args, *tenant)
	}
	var count int
	err := t.conn.QueryRowContext(ctx, query, args...).Scan(&count)
	return count, mapError(err)
}

func (t *transaction) CountSecretsByMode(ctx context.Context, entity, field, mode string) (int, error) {
	var count int
	err := t.conn.QueryRowContext(ctx, "SELECT count(*) FROM record_secrets WHERE entity=? AND field=? AND mode=?", entity, field, mode).Scan(&count)
	return count, mapError(err)
}

func (t *transaction) CountClientSecretsWithoutRecipient(ctx context.Context, entity, field, recipient string) (int, error) {
	var count int
	err := t.conn.QueryRowContext(ctx, `SELECT count(*) FROM record_secrets s
		WHERE s.entity=? AND s.field=? AND s.mode='client'
		AND NOT EXISTS (SELECT 1 FROM record_secret_recipients r
			WHERE r.entity=s.entity AND r.record_id=s.record_id AND r.field=s.field AND r.recipient=?)`, entity, field, recipient).Scan(&count)
	return count, mapError(err)
}

func (t *transaction) RemoveSecretField(ctx context.Context, entity, field string) (int, error) {
	result, err := t.conn.ExecContext(ctx, "DELETE FROM record_secrets WHERE entity=? AND field=?", entity, field)
	if err != nil {
		return 0, mapError(err)
	}
	n, err := result.RowsAffected()
	return int(n), mapError(err)
}

func (t *transaction) ReplaceSecretRecipient(ctx context.Context, s store.Secret, oldID string, replacement store.SecretRecipient) error {
	result, err := t.conn.ExecContext(ctx, "UPDATE record_secret_recipients SET recipient=?,wrapped_key=? WHERE entity=? AND record_id=? AND field=? AND recipient=?", replacement.ID, replacement.WrappedKey, s.Entity, s.RecordID, s.Field, oldID)
	return affected(result, err)
}

func (t *transaction) ScanSecrets(ctx context.Context, fn func(store.Secret) error) error {
	var lastEntity, lastRecord, lastField string
	started := false
	for {
		// The encrypted values can be large and the callers do not need them.
		query := "SELECT entity,record_id,tenant_id,field,mode,version,NULL,updated_at FROM record_secrets"
		args := []any{}
		if started {
			query += " WHERE (entity,record_id,field)>(?,?,?)"
			args = append(args, lastEntity, lastRecord, lastField)
		}
		query += " ORDER BY entity,record_id,field LIMIT 100"
		rows, err := t.conn.QueryContext(ctx, query, args...)
		if err != nil {
			return mapError(err)
		}
		batch := make([]store.Secret, 0, 100)
		for rows.Next() {
			s, err := scanSecret(rows)
			if err != nil {
				_ = rows.Close()
				return err
			}
			batch = append(batch, s)
		}
		err = mapError(rows.Err())
		closeErr := mapError(rows.Close())
		if err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
		if len(batch) == 0 {
			return nil
		}
		for i := range batch {
			s := &batch[i]
			s.Recipients, err = secretRecipients(ctx, t.conn, s.Entity, s.RecordID, s.Field)
			if err != nil {
				return err
			}
			if err = fn(*s); err != nil {
				return err
			}
			lastEntity, lastRecord, lastField, started = s.Entity, s.RecordID, s.Field, true
		}
		if len(batch) < 100 {
			return nil
		}
	}
}
