# File fields

## Declare a file field

Declare file fields in the entity definition's `files` map. A file field cannot also be a schema property or relation.

```json
"files": {
  "attachments": {
    "multiple": true,
    "maxSize": "5MB",
    "types": ["image/*", "application/pdf"]
  }
}
```

`multiple` defaults to `false`. `maxSize` is a positive integer followed by `B`, `KB`, `MB`, or `GB`; if omitted, the global file size limit applies. `types` is optional and accepts MIME types or type wildcards. The content type is detected from file bytes. A multiple field allows up to 100 files.

Global upload size is configured with `files.max_size` or `ENTITYBASE_FILES_MAX_SIZE` (default 100 MiB). `files.min_free` or `ENTITYBASE_FILES_MIN_FREE` sets the minimum free space on the file volume (default 1 GiB); zero disables the check. Uploads return `507 Insufficient Storage` when free space is below the threshold before or after writing.

## Upload, list, download, delete

The record must be readable, and the caller needs `update` permission to upload or delete a file. An upload has exactly one multipart part named `file`. Use the current record ETag in `If-Match` to guard an upload or delete against concurrent changes.

```bash
# Upload
curl -i -X POST "$BASE/api/v1/entities/notes/$RECORD_ID/files/attachments" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'If-Match: "2"' \
  -F 'file=@./report.pdf'

# List metadata
curl -i "$BASE/api/v1/entities/notes/$RECORD_ID/files" \
  -H "Authorization: Bearer $TOKEN"

# Download (save response body)
curl -f "$BASE/api/v1/entities/notes/$RECORD_ID/files/attachments/$FILE_ID" \
  -H "Authorization: Bearer $TOKEN" -o report.pdf

# Delete a file
curl -i -X DELETE "$BASE/api/v1/entities/notes/$RECORD_ID/files/attachments/$FILE_ID" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'If-Match: "3"'
```

Upload returns `201` and metadata: `id`, `field`, `name`, `content_type`, `size`, `sha256`, and `created_at`. Listing returns `{ "items": [...] }` with the same metadata fields. Download uses an attachment content disposition and `nosniff`. A successful upload or delete increments the record revision and returns the new ETag (delete has no response body).

A single-file field replaces its existing file when a new one is uploaded. Removed or replaced blobs are retained for 24 hours before the hourly cleanup removes them. Files for records in trash remain available and return with the record when restored. Files for permanently deleted records are cleaned up after the same grace period. Incomplete upload blobs are also eligible for cleanup.
