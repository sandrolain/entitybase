# HTTP API

The data API applies the active entity definition and its access rules. The admin API manages definitions and operational tasks. Unless noted, request bodies and successful JSON responses use `application/json`. Errors use `application/problem+json` with `type`, `title`, and `status`; some errors add fields such as validation `errors` or unique constraint `fields`.

## Authentication

Send a bearer access token in the `Authorization` header:

```http
Authorization: Bearer <access-token>
```

The data API checks record rules. The admin API requires the configured admin role. A missing or invalid token returns `401`; an authenticated caller without permission returns `403`. Record access that would reveal a hidden record returns `404`.

## Data routes

`{entity}` is an entity name; `{id}` is a record ID. `read`, `create`, `update`, and `delete` refer to the entity's rules. File and trash routes have additional permissions noted below.

| Method and path | Permission | Result |
|---|---|---|
| `GET /healthz` | none | `204` when the listener is serving requests. |
| `GET /readyz` | none | `204` when the data store responds; otherwise `503`. |
| `GET /api/v1/entities/{entity}` | read | List records. |
| `POST /api/v1/entities/{entity}` | create | Create a record; `201`, `Location`, record JSON and `ETag` when readable. |
| `POST /api/v1/entities/{entity}/query` | read | List records using a JSON request body. |
| `GET /api/v1/entities/{entity}/{id}` | read | Read one record and its `ETag`. |
| `PUT /api/v1/entities/{entity}/{id}` | create | Create with a client chosen canonical UUIDv7; `201`, or `200` for an identical retry. |
| `PATCH /api/v1/entities/{entity}/{id}` | update and read | Apply a JSON Merge Patch; `200` and new `ETag`. |
| `DELETE /api/v1/entities/{entity}/{id}` | delete and read | Delete; `204`. If trash is enabled, moves the record and cascaded records to trash. |
| `GET /api/v1/entities/{entity}/schema` | any permitted entity operation | Return the active schema. Optional `version` selects a positive version number. |
| `GET /api/v1/entities/{entity}/changes` | read | Full or incremental sync; see [sync.md](sync.md). |
| `GET /api/v1/entities/{entity}/trash` | restore, or delete if restore is not defined | List trash groups for entities with trash enabled. |
| `POST /api/v1/entities/{entity}/trash/{id}/restore` | restore, or delete if restore is not defined | Restore a trash group. Returns `200` with the root record if readable, otherwise `204`. |
| `DELETE /api/v1/entities/{entity}/trash/{id}` | restore, or delete if restore is not defined | Permanently remove a trash group; `204`. |
| `GET /api/v1/entities/{entity}/{id}/files` | read | List file metadata. |
| `POST /api/v1/entities/{entity}/{id}/files/{field}` | update and read | Upload one multipart file; `201` and file metadata. |
| `GET /api/v1/entities/{entity}/{id}/files/{field}/{fileId}` | read | Download file content. |
| `DELETE /api/v1/entities/{entity}/{id}/files/{field}/{fileId}` | update and read | Remove file metadata; `204`. |

A record response has `id`, `revision`, `schema_version`, `created_at`, `updated_at`, `data`, and optional `warnings` and `expand`. A mutation can return only metadata when the changed record is not readable afterward.

### Create, update, and delete

Send an object as the body of `POST`. For `PUT`, `{id}` must be a canonical lowercase UUIDv7. Repeating the same create input with the same ID is idempotent and returns the current record; using the ID for different input conflicts. Deleted IDs cannot be reused.

`PATCH` accepts `application/merge-patch+json` (or `application/json`) and an object following JSON Merge Patch behavior: object members merge, `null` removes a member, and arrays replace as a whole. The resulting document is validated against the current schema. `update` rules must pass for the stored and proposed record.

`GET` returns an `ETag` such as `"3"`, the quoted record revision. Send `If-Match: "3"` on `PATCH` or `DELETE` to require that revision. `If-Match: *` requires the record to exist. A mismatch returns `412 Precondition Failed`. `If-Match` is optional. File upload and file deletion also accept `If-Match`; each successful file change increments the record revision.

### List parameters

`GET` takes these values in the query string. `POST .../query` takes them as JSON properties. The response is `{ "items": [...], "next_cursor": "..." }`; when `count` is true it also includes `total`.

| Parameter | Meaning |
|---|---|
| `filter` | Structured filter JSON. A condition is `{ "field":"status", "op":"eq", "value":"open" }`; combine conditions with `and` or `or`. Operators: `eq`, `ne`, `lt`, `lte`, `gt`, `gte`, `in`, `contains`, `prefix`, `ieq`, `iprefix`. Fields and operators must match the entity schema and indexes unless `query.unindexed` is enabled. |
| `sort` | Comma-separated fields; prefix a field with `-` for descending order. Fields need a suitable index. Not allowed with `search`. |
| `fields` | Comma-separated top-level `data` fields to return. |
| `limit` | Page size, 1–200; default 20. |
| `cursor` | Opaque cursor returned by the prior page. |
| `count` | Boolean; when true include `total`. |
| `expand` | Relation paths to include. Repeat the parameter or provide comma-separated paths. |
| `search` | Search configured string fields and order by relevance. Cannot be combined with `sort`. |
| `match` | `words` (default) or `substring`; requires `search`. |

Example:

```bash
curl -G 'http://127.0.0.1:8080/api/v1/entities/tasks' \
  -H "Authorization: Bearer $TOKEN" \
  --data-urlencode 'filter={"field":"status","op":"eq","value":"todo"}' \
  --data-urlencode 'sort=-created_at' --data-urlencode 'limit=20'
```

This works with the `tasks` entity of the [team tasks example](../examples/team-tasks/README.md), which has an index on `status`. A compound index such as `["project_id", "status"]` is not enough to filter by `status` alone: the filter must include its first field.

A `POST .../query` body uses the same names, for example `{"filter":{"field":"status","op":"eq","value":"todo"},"sort":"-created_at","limit":20}`.

### Common status codes

| Status | Meaning |
|---|---|
| `200` | Read, list, patch, or identical `PUT` retry succeeded. |
| `201` | Record or file created. |
| `204` | Delete, purge, health, or readiness succeeded with no body. |
| `400` | Malformed input, invalid query, limit, or cursor. |
| `401` / `403` | Missing/invalid authentication / permission denied. |
| `404` | Entity, record, file, or trash group not found or hidden. |
| `409` | Conflict, including uniqueness, references, disabled entity, or concurrent file update. |
| `410` | Sync cursor is no longer usable. |
| `412` | `If-Match` did not match. |
| `413` | Request body exceeds its configured size limit. |
| `415` | Unsupported content type. |
| `422` | Record validation failed; response includes `errors`. |
| `429` | Rate limit exceeded. |
| `500` | Unexpected server error. |
| `503` | Readiness or JWKS reload failed. |
| `507` | Upload rejected because the file volume is below its configured free-space threshold. |

## Admin routes

Admin requests use the same bearer header and require the configured admin role. Definition bodies are JSON; `PATCH` record correction accepts JSON Merge Patch.

| Method and path | Purpose |
|---|---|
| `GET /healthz`, `GET /readyz` | Listener liveness and datastore readiness (`204` or `503`). |
| `GET /_admin/v1/me` | Return the caller's `subject` and `can_publish`, which tells whether the caller may validate and publish definitions. |
| `GET /_admin/v1/entities` | List entities. |
| `POST /_admin/v1/entities` | Publish an entity (`201`). Global admin role with tenants. |
| `GET /_admin/v1/entities/{name}` | Read definition and state; `ETag` carries the current version. |
| `PUT /_admin/v1/entities/{name}` | Publish or update definition; optional `force` query parameter and `If-Match` header. Global admin role with tenants. |
| `DELETE /_admin/v1/entities/{name}` | Disable an entity (`204`). Global admin role with tenants. |
| `POST /_admin/v1/entities/{name}/enable` | Enable an entity. Global admin role with tenants. |
| `POST /_admin/v1/entities/{name}/validate` | Validate a definition without publishing. Global admin role with tenants. |
| `GET /_admin/v1/entities/{name}/invalid` | List invalid records of the caller's tenant, or all of them without tenant scoping; supports `limit` and `cursor`. |
| `GET /_admin/v1/entities/{name}/explain` | Explain a query; supports `filter` and `sort`. |
| `PATCH /_admin/v1/entities/{name}/records/{id}` | Correct a record administratively. |
| `POST /_admin/v1/apply` | Publish an array of definitions; optional `force`. Global admin role with tenants. |
| `POST /_admin/v1/jwks/reload` | Reload authentication keys. |
| `GET /_admin/v1/deliveries` | List webhook deliveries (`status=failed` or `pending`, default `failed`; `limit` default 100, maximum 200). |
| `POST /_admin/v1/deliveries/{id}/retry` | Retry a failed webhook delivery. |
| `GET /openapi.json` | OpenAPI document for admin routes and active data entities. |

### Publishing safely

`GET`, `POST`, and `PUT` on a definition return its version as an `ETag`, such as `"3"`. Send it back as `If-Match: "3"` on `PUT` to publish only if nobody published in the meantime; otherwise the response is `412 Precondition Failed`. Without `If-Match`, the last publication wins. `POST` on the collection and `apply` ignore the header.

`validate` runs the checks of a publication and changes nothing. A definition that cannot be published gets the same error, such as a relation to a missing entity (`422`) or a cascade to an entity without a trash (`409`). Problems with existing records are reported with `200`:

- `count` and `examples` describe records that would become invalid. Publishing them requires `force`.
- `duplicates` lists values that violate a unique constraint. `force` does not bypass them. While they are present, checks involving other entities and webhook secrets are skipped: resolve the duplicates and validate again.

Send `If-Match` with the version that the definition replaces to get `412` when another version of the entity is already published.

A successful check is not a reservation: records and definitions can change before the publication, which repeats every check. `validate` reads all records of the entity and, like a publication, blocks writes while it checks relations and builds any new indexes, so avoid calling it on every keystroke.

### Effect on running requests

Publishing a definition with `POST`, `PUT` or `apply` reads the records of the entity again and builds new indexes. Until it ends, record requests for **every** entity wait, reads included. The time grows with the number of records: with 100,000 small records on a laptop it took between 4 and 14 seconds. Publish changes to large entities when traffic is low.

Neither listener can answer a request that takes more than 30 seconds. The publication, or a write that was waiting for it, may still have succeeded: read the entity or the record before you try again.

`validate` does not stop reads. It stops writes only while it checks relations and builds new indexes, which takes longest when text search changes.

### Compatibility checks and tenants

Definitions are shared by all tenants, so `validate` and publishing check the records of every tenant. When tenant scoping is active, the response describes only the caller's tenant:

- `count` covers every tenant, while `examples` lists only the caller's records. A positive `count` with empty `examples` means that the problems found belong to other tenants. In `validate`, a record that fails both the schema and a relation check counts twice; a rejected publication reports only the first check that failed.
- `duplicates` lists only the caller's groups. `hidden_duplicates: true` reports that other tenants also have records violating a unique constraint; publication is rejected in that case too.

These totals describe data of other tenants without showing it, and the caller chooses the definition to check: by trying different schemas, a caller could infer values stored by other tenants. For this reason, validating and publishing require the global admin role when tenant scoping is active; see [configuration.md](configuration.md#admin-roles).
