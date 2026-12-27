# Reminders

A scheduled webhook: when the time in `remind_at` arrives, Entitybase calls an address with the record, unless the reminder is already `done`. [`receiver.py`](receiver.py) receives the call and checks its signature; it needs Python 3 and no packages.

The server signs with a secret read from its own environment, and refuses to publish the definition when the variable is missing. Start the server with the variable set:

```bash
ENTITYBASE_WEBHOOK_SECRET=local-example ENTITYBASE_AUTH_DISABLED=true ENTITYBASE_DATA_DIR=./data/examples go run ./cmd/entitybase serve
```

In a second terminal, start the receiver with the same secret:

```bash
ENTITYBASE_WEBHOOK_SECRET=local-example python3 examples/reminders/receiver.py
```

In a third terminal, set `API` as described in [Run the commands](../README.md#run-the-commands) and publish the definition:

```bash
go run ./cmd/entitybase apply -f examples/reminders/entities
```

Create a reminder that is already due. The receiver prints it within a few seconds:

```bash
curl -X PUT "$API/personal_reminders/01980000-0000-7000-8000-000000000030" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"text":"Call the bank","remind_at":"2026-01-01T09:00:00Z"}'
```

Stop the receiver and create another reminder with a different ID: the delivery waits and is tried again. See the pending ones with:

```bash
curl "http://127.0.0.1:8081/_admin/v1/deliveries?status=pending" -H "Authorization: Bearer $ENTITYBASE_TOKEN"
```

This example does not run inside Compose as it is: there, `127.0.0.1` is the container itself, and the secret is not set.

Next: [webhooks](../../docs/webhooks.md).
