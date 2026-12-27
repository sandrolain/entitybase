# Notes

Personal notes: each user sees and edits only their own. The rules compare `owner` with the subject of the token, and `defaults` fills `owner`, so a client cannot choose it.

[Start a server](../README.md#start-a-server) and set `API` first.

Publish the definition:

```bash
go run ./cmd/entitybase apply -f examples/notes/entities
```

Create a note. `status` is left out, so the server uses its default, `draft`:

```bash
export NOTE=01980000-0000-7000-8000-000000000001
curl -X PUT "$API/notes/$NOTE" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"title":"Groceries","body":"Bread, olives"}'
```

List the drafts, newest first:

```bash
curl -G "$API/notes" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  --data-urlencode 'filter={"field":"status","op":"eq","value":"draft"}' \
  --data-urlencode 'sort=-created_at'
```

Change it only if nobody changed it since revision 1. Running this twice returns `412`, because the revision is now 2:

```bash
curl -X PATCH "$API/notes/$NOTE" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/merge-patch+json' \
  -H 'If-Match: "1"' \
  -d '{"status":"final"}'
```

With Compose, get a token as `luca` and repeat the list: it is empty.

Next: [entity definitions](../../docs/definitions.md) and [access rules](../../docs/rules.md).
