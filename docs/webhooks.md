# Webhooks

Declare up to 10 webhooks in an entity definition. Each webhook has a unique lowercase `name`, an absolute HTTP or HTTPS `url`, and `secretEnv`, the environment variable containing its signing secret. The URL cannot contain user information or a fragment and is limited to 2048 bytes.

Set the secret in the environment of the server before you publish: a definition whose variable is missing or empty is rejected with `422`. To try webhooks on your computer, follow the [reminders example](../examples/reminders/README.md).

## Event and scheduled hooks

An event hook has one or more `events`: `create`, `update`, or `delete`.

```json
{
  "name": "record_changes",
  "events": ["create", "update", "delete"],
  "url": "https://hooks.example/events",
  "secretEnv": "ENTITYBASE_WEBHOOK_SECRET"
}
```

A scheduled hook has `schedule` instead of `events`. Its `field` must name an indexed schema field with `format: "date-time"`; optional `filter` is an access-rule expression over declared record fields. Scheduled hook names cannot be `create`, `update`, or `delete`.

```json
{
  "name": "reminder_due",
  "schedule": { "field": "remind_at", "filter": "status = \"open\"" },
  "url": "https://hooks.example/reminders",
  "secretEnv": "ENTITYBASE_WEBHOOK_SECRET"
}
```

Records written by an [import](import-export.md) run these hooks as any create does, so turn them off or point them elsewhere before a large import.

## Request payload and signature

Entitybase sends a `POST` with `Content-Type: application/json`. The payload fields are:

| Field | Meaning |
|---|---|
| `id` | Delivery ID. |
| `event` | `create`, `update`, or `delete` for an event hook; the scheduled hook's name for a scheduled hook. |
| `entity` | Entity name. |
| `record_id` | Record ID. |
| `tenant` | Tenant ID when present. |
| `revision` | Record revision. |
| `occurred_at` | Event time in UTC. |
| `record` | Record data captured for this delivery. |

The request also has `X-Entitybase-Event-Id`, `X-Entitybase-Timestamp` (Unix seconds), and `X-Entitybase-Signature`. The signature is `v1=` plus lowercase hex HMAC-SHA256 using the configured secret over the exact bytes `timestamp + "." + raw request body`.

Python verification example:

```python
import hashlib, hmac, time

def verify(headers, raw_body, secret):
    timestamp = headers["X-Entitybase-Timestamp"]
    supplied = headers["X-Entitybase-Signature"]
    if abs(int(time.time()) - int(timestamp)) > 300:
        return False
    digest = hmac.new(secret.encode(), timestamp.encode() + b"." + raw_body,
                      hashlib.sha256).hexdigest()
    expected = "v1=" + digest
    return hmac.compare_digest(supplied, expected)
```

Read the body as raw bytes before JSON decoding. The timestamp window in the example is an application replay-defense choice; Entitybase signs the timestamp but does not impose that receiver-side window.

## Retries and delivery administration

A 2xx response completes a delivery. Network errors and non-2xx responses are retried with exponential backoff starting at 10 seconds, capped at one hour. After 10 attempts the delivery is marked failed. Missing or invalid hook definitions are terminal failures; if the signing secret is no longer set when a delivery is sent, it is recorded as a failure. Redirects are not followed.

Admins can inspect and retry deliveries:

- `GET /_admin/v1/deliveries?status=failed&limit=100` lists failed deliveries. `status` is `failed` (default) or `pending`; `limit` defaults to 100 and is capped at 200. Each item includes `id`, `entity`, `webhook`, `event`, `record_id`, `revision`, `occurred_at`, `attempts`, `next_attempt`, `status`, and `last_error`.
- `POST /_admin/v1/deliveries/{id}/retry` requeues a failed delivery and returns `204`; unknown IDs return `404`.

Both routes require the admin role. When tenant claims are configured, an admin sees and can retry deliveries only for their own tenant. Publishing definitions, including their webhooks, while tenant claims are configured requires the configured global admin role; without tenant claims, the normal admin role applies.
