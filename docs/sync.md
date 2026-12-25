# Sync records to a client

Use `GET /api/v1/entities/{entity}/changes` to maintain a local copy of records the caller can read. The endpoint is stateless: save the returned cursor with the local records and send it as `since` on the next request. Send the normal bearer token.

## Full sync

Start without `since`. Apply each `upsert` to a temporary empty copy, keyed by its opaque `key`. Request the next page with the returned `cursor` while `more` is `true`. When `more` is `false`, the copy covers the snapshot boundary captured for that run; atomically save the records and cursor and replace the active local copy.

## Incremental sync

Start with the saved cursor as `since`. Apply changes in response order to a working copy initialized from the saved copy. An `upsert` replaces the record for its `key`; a `remove` deletes that key if present. Continue paging until `more` is `false`, then atomically save the working copy and final cursor. Both operations are idempotent. Ignore `remove` keys that are not in the local copy: the server can emit removes for records the client never received.

Each `upsert` includes a record visible to the caller in that snapshot. If a record stops being readable, the feed sends a `remove`. Changes to a related record used by a one-hop access rule can cause referencing records to be emitted again as `upsert` or `remove`. Opaque keys do not expose record IDs and should only be compared with saved keys.

Example request:

```bash
curl -G 'https://api.example/api/v1/entities/tasks/changes' \
  -H "Authorization: Bearer $TOKEN" \
  --data-urlencode 'limit=100' \
  --data-urlencode "since=$CURSOR"
```

Response shape:

```json
{
  "changes": [
    { "op": "upsert", "key": "opaque-key", "record": { "id": "...", "data": {} } },
    { "op": "remove", "key": "opaque-key" }
  ],
  "cursor": "opaque-cursor",
  "more": false
}
```

The `limit` is 1–200 and defaults to 20. The endpoint does not support `expand`.

## Delete and trash

A deletion emits `remove`, whether the record is permanently deleted or moved to the configured trash. Restoring a trashed record emits an `upsert` with the same record ID and opaque key, if it is readable. Cascaded deletes and restores generate changes in each affected entity; sync each entity feed through `more: false`.

## When to restart

If a request with `since` returns `410 Gone`, discard that cursor and run a full sync into a fresh temporary copy. This happens when the cursor can no longer describe the caller's current view, including changed identity, roles, tenant scope, entity definition, or relevant related entity definition; it can also happen when required tombstones have expired, the cursor is ahead of the current change counter, or the database was restored. A malformed cursor returns `400`; an access denial is not fixed by restarting.

Tombstones are retained for 30 days by default and can be configured with `sync.tombstone_retention`. A client offline beyond retention may need a full sync. After database restore, old cursors and opaque record keys are invalid; replace the local copy after a full sync.
