# Documents

Documents with attachments, text search, and a trash that keeps deleted records for 30 days. Whoever can read a document can download its files; only the owner can change them.

[Start a server](../README.md#start-a-server) and set `API` first.

Publish the definition:

```bash
go run ./cmd/entitybase apply -f examples/documents/entities
```

Create a document and attach a file. The type is detected from the content, not from the name:

```bash
export DOC=01980000-0000-7000-8000-000000000020
curl -X PUT "$API/documents/$DOC" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"title":"Annual report","summary":"Revenue and forecasts"}'
curl -X POST "$API/documents/$DOC/files/attachments" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -F 'file=@LICENSE'
```

An upload needs 1 GiB of free disk space by default; see `ENTITYBASE_FILES_MIN_FREE` in the [configuration](../../docs/configuration.md#environment-variables).

Search by word, then by part of a word:

```bash
curl -G "$API/documents" -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  --data-urlencode 'search=revenue'
curl -G "$API/documents" -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  --data-urlencode 'search=forec' --data-urlencode 'match=substring'
```

Delete the document and look at the trash:

```bash
curl -X DELETE "$API/documents/$DOC" -H "Authorization: Bearer $ENTITYBASE_TOKEN"
curl "$API/documents/trash" -H "Authorization: Bearer $ENTITYBASE_TOKEN"
```

The `id` of a trash entry identifies the deletion. Copy it from the answer to bring back the document with its file:

```bash
export DELETION=paste-id-here
curl -X POST "$API/documents/trash/$DELETION/restore" -H "Authorization: Bearer $ENTITYBASE_TOKEN"
curl "$API/documents/$DOC/files" -H "Authorization: Bearer $ENTITYBASE_TOKEN"
```

Next: [file fields](../../docs/files.md) and [trash rules](../../docs/rules.md#trash).
