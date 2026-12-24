package sqlite

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

func migrateSyncState(ctx context.Context, t *transaction) error {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	_, err := t.conn.ExecContext(ctx, `CREATE TABLE sync_state(
		id INTEGER PRIMARY KEY CHECK(id=1),
		hmac_secret BLOB NOT NULL CHECK(typeof(hmac_secret)='blob' AND length(hmac_secret)=32)
	);
	CREATE TABLE purged_tombstone_watermarks(
		entity TEXT NOT NULL REFERENCES entities(name),
		tenant TEXT NOT NULL,
		seq INTEGER NOT NULL CHECK(typeof(seq)='integer' AND seq>0),
		PRIMARY KEY(entity,tenant)
	) WITHOUT ROWID`)
	if err != nil {
		return mapError(err)
	}
	_, err = t.conn.ExecContext(ctx, "INSERT INTO sync_state VALUES(1,?)", secret[:])
	return mapError(err)
}

func (d *DB) GetSyncState(ctx context.Context) (store.SyncState, error) {
	return getSyncState(ctx, d.reader)
}

func (v readSnapshot) GetSyncState(ctx context.Context) (store.SyncState, error) {
	return getSyncState(ctx, v.tx)
}

func getSyncState(ctx context.Context, db querier) (store.SyncState, error) {
	var state store.SyncState
	var secret []byte
	err := db.QueryRowContext(ctx, "SELECT hmac_secret FROM sync_state WHERE id=1").Scan(&secret)
	if err != nil {
		return store.SyncState{}, mapError(err)
	}
	if len(secret) != len(state.HMACSecret) {
		return store.SyncState{}, fmt.Errorf("invalid sync secret length")
	}
	copy(state.HMACSecret[:], secret)
	return state, nil
}

func changeWatermarks(ctx context.Context, db querier, q store.ChangesQuery) (current, purged int64, err error) {
	stmt := "SELECT seq"
	var args []any
	if q.Incremental || q.Since > 0 {
		stmt += ", (SELECT coalesce(max(seq),0) FROM purged_tombstone_watermarks WHERE entity=?"
		args = append(args, q.Schema.Name)
		if q.Schema.TenantScoped {
			stmt += " AND tenant=?"
			args = append(args, q.Tenant)
		}
		stmt += ")"
	} else {
		stmt += ", 0"
	}
	err = db.QueryRowContext(ctx, stmt+" FROM change_counter WHERE id=1", args...).Scan(&current, &purged)
	return current, purged, mapError(err)
}

func migrateTombstoneRetention(ctx context.Context, t *transaction) error {
	_, err := t.conn.ExecContext(ctx, `CREATE TABLE retired_record_ids(
		entity TEXT NOT NULL REFERENCES entities(name),
		record_id TEXT NOT NULL,
		PRIMARY KEY(entity,record_id)
	) WITHOUT ROWID;
	CREATE INDEX idx_tombstones_deleted_at ON tombstones(deleted_at);`)
	return mapError(err)
}

const tombstonePurgeBatchSize = 500

// PurgeTombstones discards old deletion events in bounded transactions and
// advances the watermark atomically with each batch.
func (d *DB) PurgeTombstones(ctx context.Context, before time.Time) error {
	cutoff, now := stamp(before), stamp(time.Now())
	if err := d.expireTrash(ctx, now); err != nil {
		return err
	}
	for {
		deleted := int64(0)
		err := d.WithTx(ctx, func(tx store.Tx) error {
			t := tx.(*transaction)
			batch := `(SELECT seq FROM tombstones WHERE deleted_at < ? AND (trash_expires_at IS NULL OR trash_expires_at <= ?) ORDER BY seq LIMIT ?)`
			_, err := t.conn.ExecContext(ctx, `INSERT OR IGNORE INTO retired_record_ids(entity,record_id)
				SELECT entity,record_id FROM tombstones WHERE seq IN `+batch, cutoff, now, tombstonePurgeBatchSize)
			if err != nil {
				return mapError(err)
			}
			_, err = t.conn.ExecContext(ctx, `INSERT INTO purged_tombstone_watermarks(entity,tenant,seq)
				SELECT entity,coalesce(tenant_id,''),max(seq) FROM tombstones WHERE seq IN `+batch+`
				GROUP BY entity,coalesce(tenant_id,'')
				ON CONFLICT(entity,tenant) DO UPDATE SET seq=max(seq,excluded.seq)`, cutoff, now, tombstonePurgeBatchSize)
			if err != nil {
				return mapError(err)
			}
			result, err := t.conn.ExecContext(ctx, `DELETE FROM tombstones WHERE seq IN `+batch, cutoff, now, tombstonePurgeBatchSize)
			if err != nil {
				return mapError(err)
			}
			deleted, err = result.RowsAffected()
			return mapError(err)
		})
		if err != nil || deleted == 0 {
			return err
		}
	}
}

func (d *DB) expireTrash(ctx context.Context, now string) error {
	for {
		var count int
		err := d.WithTx(ctx, func(tx store.Tx) error {
			t := tx.(*transaction)
			const expired = `SELECT tombstones.seq FROM tombstones JOIN trash_records ON trash_records.seq=tombstones.seq
				WHERE trash_expires_at <= ? ORDER BY trash_expires_at,tombstones.seq LIMIT ?`
			if err := t.conn.QueryRowContext(ctx, "SELECT count(*) FROM ("+expired+")", now, tombstonePurgeBatchSize).Scan(&count); err != nil {
				return mapError(err)
			}
			if count == 0 {
				return nil
			}
			return t.clearTrash(ctx, expired, now, tombstonePurgeBatchSize)
		})
		if err != nil || count < tombstonePurgeBatchSize {
			return err
		}
	}
}
