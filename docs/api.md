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
| `GET /.well-known/oauth-protected-resource` | none | OAuth metadata for the MCP endpoint. Only when `mcp.resource_url` is set; see [OAuth sign-in](mcp.md#connect-a-client-that-signs-in-with-oauth). |
| `GET /.well-known/oauth-protected-resource/mcp` | none | The same metadata, for the `/mcp` resource. Only when `mcp.resource_url` is set. |
| `GET /api/v1/entities` | none | List the entities that the caller can use, with the operations allowed. Without a token, only entities with a public rule. See [Entities, metadata and permissions](#entities-metadata-and-permissions). |
| `GET /api/v1/entities/{entity}` | read | List records. |
| `POST /api/v1/entities/{entity}` | create | Create a record; `201`, `Location`, record JSON and `ETag` when readable. |
| `POST /api/v1/entities/{entity}/query` | read | List records using a JSON request body. |
| `GET /api/v1/entities/{entity}/{id}` | read | Read one record and its `ETag`. Optional `fields` limits `data`. |
| `PUT /api/v1/entities/{entity}/{id}` | create | Create with a client chosen canonical UUIDv7; `201`, or `200` for an identical retry. |
| `PATCH /api/v1/entities/{entity}/{id}` | update and read | Apply a JSON Merge Patch or a JSON Patch; `200` and new `ETag`. See [Partial updates with JSON Patch](#partial-updates-with-json-patch). |
| `DELETE /api/v1/entities/{entity}/{id}` | delete and read | Delete; `204`. If trash is enabled, moves the record and cascaded records to trash. |
| `POST /api/v1/batch` | create, update and delete, for each operation | Run up to 100 operations, on one or more entities, in one transaction; `200` with a result for each. See [Write several records together](#write-several-records-together). |
| `GET /api/v1/entities/{entity}/schema` | any permitted entity operation | Return the active schema. Optional `version` selects a positive version number. |
| `GET /api/v1/entities/{entity}/metadata` | any permitted entity operation | Describe the entity for clients: schema, display names, relations, files, secrets, and the caller's operations. |
| `GET /api/v1/entities/{entity}/{id}/permissions` | read | Say which operations the caller may perform on one record. |
| `GET /api/v1/entities/{entity}/changes` | read | Full or incremental sync; see [sync.md](sync.md). |
| `GET /api/v1/entities/{entity}/trash` | restore, or delete if restore is not defined | List trash groups for entities with trash enabled. |
| `POST /api/v1/entities/{entity}/trash/{id}/restore` | restore, or delete if restore is not defined | Restore a trash group. Returns `200` with the root record if readable, otherwise `204`. |
| `DELETE /api/v1/entities/{entity}/trash/{id}` | restore, or delete if restore is not defined | Permanently remove a trash group; `204`. |
| `GET /api/v1/entities/{entity}/{id}/files` | read | List file metadata. |
| `POST /api/v1/entities/{entity}/{id}/files/{field}` | update and read | Upload one multipart file; `201` and file metadata. |
| `GET /api/v1/entities/{entity}/{id}/files/{field}/{fileId}` | read | Download file content. |
| `DELETE /api/v1/entities/{entity}/{id}/files/{field}/{fileId}` | update and read | Remove file metadata; `204`. |
| `GET /api/v1/entities/{entity}/{id}/secrets` | read | List secret fields with their mode and state. Values are not returned. |
| `PUT /api/v1/entities/{entity}/{id}/secrets/{field}` | read and update | Set or replace a value: `{"value":"..."}`, or `{"sealed":{...}}` for a client-mode field; `204` and a new `ETag`. Accepts `If-Match`. |
| `DELETE /api/v1/entities/{entity}/{id}/secrets/{field}` | read and update | Remove a value; `204` and a new `ETag`, or `404` when it is not set. Accepts `If-Match`. |
| `POST /api/v1/entities/{entity}/{id}/secrets/{field}/reveal` | read and reveal | Return `{"value":"..."}`, or `{"sealed":{...},"tenant":"..."}` for a client-mode field, with `Cache-Control: no-store`. |
| `POST /api/v1/entities/{entity}/secrets/reveal` | read and reveal | Reveal 1 to 50 values in one request; see [Secret fields](#secret-fields). |

A record response has `id`, `revision`, `schema_version`, `created_at`, `updated_at`, `data`, and optional `warnings` and `expand`. A mutation can return only metadata when the changed record is not readable afterward.

An item of the trash list can have a `title`: the value of the `display.title` field of the deleted record. It is included only when the caller may also read the record, and it has at most 200 characters. See [`display`](definitions.md#top-level-keys).

On a single-record `GET`, `fields` takes the same comma-separated top-level `data` names as the list parameter below. Unknown names are ignored. Without `fields`, or with an empty value, every field is returned. `fields` reduces only `data`: `expand` still works for a relation that is left out of `fields`, and `ETag` is still the revision of the whole record.

### Entities, metadata and permissions

`GET /api/v1/entities` lists the active entities that the caller can use. Each item has a `name`, a `label` and the `operations` that the caller may perform. An entity without any allowed operation is left out.

```json
{ "items": [{ "name": "notes", "label": "Notes", "operations": ["read", "create", "update", "delete"] }] }
```

`GET /api/v1/entities/{entity}/metadata` describes one entity for a client. The answer has `name`, `version`, `label`, `schema`, `display`, `relations`, `files`, `secrets`, `search`, `indexes`, `unindexed`, `trash`, `assigned`, and the caller's `operations`.

- `display` has `label`, `title`, `columns` and `order`, as set in the definition. A value that the definition does not set is `null`, or an empty list.
- Each item of `relations` has an `accessible` flag. It tells whether the caller may use the related entity. When it is `false`, `entity` is empty.
- Each item of `secrets` has the `field`, the `mode` (`server` or `client`) and the `max_size` in bytes.
- `assigned` lists the fields that a create request must not contain, because they are read-only or taken from the access token.
- The answer is `403` when the caller may perform no operation on the entity.

`GET /api/v1/entities/{entity}/{id}/permissions` tells what the caller may do with one record:

```json
{ "operations": { "read": true, "update": true, "delete": false, "reveal": false } }
```

The answer is `404` when the caller cannot see the record. For a visible record, each value applies the rules to that record, so the answers can differ from one record to another. `reveal` is `false` for an entity without secret fields.

### Create, update, and delete

Send an object as the body of `POST`. For `PUT`, `{id}` must be a canonical lowercase UUIDv7. Repeating the same create input with the same ID is idempotent and returns the current record; using the ID for different input conflicts. Deleted IDs cannot be reused.

`PATCH` accepts `application/merge-patch+json` (or `application/json`) and an object following JSON Merge Patch behavior: object members merge, `null` removes a member, and arrays replace as a whole. To send a list of operations instead, use `application/json-patch+json`, described in [Partial updates with JSON Patch](#partial-updates-with-json-patch). The resulting document is validated against the current schema. `update` rules must pass for the stored and proposed record.

`GET` returns an `ETag` such as `"3"`, the quoted record revision. Send `If-Match: "3"` on `PATCH` or `DELETE` to require that revision. `If-Match: *` requires the record to exist. A mismatch returns `412 Precondition Failed`. `If-Match` is optional. File upload and file deletion also accept `If-Match`; each successful file change increments the record revision.

### Write several records together

`POST /api/v1/batch` runs several creates, updates and deletes in one request. The body is `{"operations":[...]}`, with 1 to 100 operations. The operations can be for one entity or for several. The server runs them in the order given, as one transaction: either all of them are saved, or none is. Each operation sees the operations before it, so a parent can come before its child.

Each operation has these members:

- `create`: `op` set to `create`, `entity` and `data`, and optionally `id`. The `id` is a UUID version 7 chosen by the client. Sending the same create again answers `200` instead of `201`, and writes nothing.
- `update`: `op` set to `update`, `entity` and `id`, exactly one of `merge` (a JSON Merge Patch object) or `json_patch` (a JSON Patch array), and optionally `if_match`, the revision that the record must have.
- `delete`: `op` set to `delete`, `entity` and `id`, and optionally `if_match`.

```bash
curl -X POST "http://127.0.0.1:8080/api/v1/batch" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"operations":[
    {"op":"create","entity":"categories","id":"01a2ce8b-d400-7288-bd01-50cf23b8495e","data":{"name":"Coffee"}},
    {"op":"create","entity":"products","id":"01a2ce8b-dfb8-771b-a9a3-2985cef93977","data":{"name":"Espresso beans, 1 kg","category_id":"01a2ce8b-d400-7288-bd01-50cf23b8495e","price":18.5}},
    {"op":"update","entity":"products","id":"01a2ce8b-e3a0-73ee-86cc-406c74e93052","if_match":1,"merge":{"price":6.5}}
  ]}'
```

A successful batch answers `200` with one result for each operation, in the order of the request:

```json
{
  "results": [
    { "op": "create", "entity": "categories", "id": "01a2ce8b-d400-7288-bd01-50cf23b8495e", "revision": 1, "status": 201 },
    { "op": "create", "entity": "products", "id": "01a2ce8b-dfb8-771b-a9a3-2985cef93977", "revision": 1, "status": 201 },
    { "op": "update", "entity": "products", "id": "01a2ce8b-e3a0-73ee-86cc-406c74e93052", "revision": 2, "status": 200 }
  ]
}
```

The status is `201` for a created record, `200` for an updated record or for a create that already existed, and `204` for a deleted record. A deleted record has no revision. The record data is not returned; read the records that you need with `GET`.

If one operation is refused, nothing is saved. The answer is the problem of the refused operation, as for a single request, with two more fields: `index`, the position of the operation counted from 0, and `entity`. A wrong `if_match` returns `412`. A malformed request returns `400`.

A batch follows the same access rules, validation, webhooks and trash as single requests. Files and secrets are not part of a batch; use their routes for them. A batch may check at most 1000 references and delete at most 10000 records, including the records that cascades remove. The records that it updates can hold at most 32 MiB in total, counted before and after the change; a larger batch returns `413`. The request body has the normal size limit. A batch counts as one request for the rate limit.

### Partial updates with JSON Patch

Send `Content-Type: application/json-patch+json` on `PATCH` to change a record with a list of operations, as defined by [RFC 6902](https://www.rfc-editor.org/rfc/rfc6902). Use it when several clients may change the same list. A merge patch replaces the whole list, so one of two additions made at the same time can be lost. Each JSON Patch operation is applied to the current record, so both additions remain, also without `If-Match`.

- Supported operations are `add`, `remove`, `replace`, and `test`. `move` and `copy` are refused.
- A request can contain at most 100 operations.
- A path is a JSON Pointer, such as `/tags/0`. `/tags/-` means the end of a list and works only with `add`. Write `~1` for `/` and `~0` for `~` inside a path.
- `add` on an existing object member replaces it. The parent must exist. `remove` and `replace` need an existing target.
- An operation on the whole record, with an empty path, is refused.
- All operations apply, or none do. The result passes the same checks as with a merge patch.
- A read-only field cannot change, also not through its parent object. A merge patch that includes a read-only field is refused even if the value stays the same; JSON Patch is refused only when the value changes, and `1` and `1.0` count as different. The admin correction is exempt from this check.
- `null` is stored if the schema allows it. Use `remove` to delete a field.

Add a tag to a record, in an entity `articles` with a list field `tags`:

```bash
curl -X PATCH "http://127.0.0.1:8080/api/v1/entities/articles/$RECORD_ID" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json-patch+json' \
  --data '[{"op":"add","path":"/tags/-","value":"urgent"}]'
```

Remove the second tag, but only if it is still `urgent`:

```json
[
  { "op": "test", "path": "/tags/1", "value": "urgent" },
  { "op": "remove", "path": "/tags/1" }
]
```

Errors: `400` for invalid JSON; `422` for a malformed or unsupported operation, or a path that does not exist, with the path in `errors`; `409` when a `test` does not match. A failed request changes nothing.

Three cases need care:

- If a response is lost and you repeat an `add` at the end of a list, the element can be added twice. Check the record before you retry.
- `remove` by position removes whatever is at that position now. If the list may have changed, put a `test` on the same position before the `remove`, or send `If-Match`.
- Many small additions can make a record very large. Set `maxItems` in the schema of the list.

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
| `409` | Conflict, including uniqueness, references, disabled entity, concurrent file update, stored secrets that a publication would delete, or a JSON Patch `test` that does not match. |
| `410` | Sync cursor is no longer usable. |
| `412` | `If-Match` did not match. |
| `413` | Request body exceeds its configured size limit. |
| `415` | Unsupported content type, such as `application/json-patch+json` on `POST` or `PUT`. |
| `422` | Record validation failed, or a JSON Patch operation is malformed, unsupported, or points to a missing path; response includes `errors`. |
| `429` | Rate limit exceeded. |
| `500` | Unexpected server error. |
| `503` | Readiness or JWKS reload failed, or the key of a secret value is not available. |
| `507` | Upload rejected because the file volume is below its configured free-space threshold. |

## Secret fields

A `PUT` sends a body such as `{"value":"example"}`. The value must be non-empty UTF-8 text. `PUT` and `DELETE` raise the record revision, so the answer has a new `ETag`. Clients that use [sync](sync.md) or [webhooks](webhooks.md) see that the record changed, without the value.

A field in client mode takes `{"sealed":{...}}` instead. The body must contain only that member. The `sealed` object comes from the `entitybase secrets` commands. The server checks its form, its size and that it includes the recovery key of the field. The server cannot open the value, so it cannot check that the value belongs to this record. The readers' commands do that. See [Secrets encrypted by the client](secrets.md#secrets-encrypted-by-the-client).

The batch reveal sends a body such as `{"items":[{"id":"ID","field":"value"}]}`, with 1 to 50 items. It returns each item with its `value`, or with `sealed` and `tenant` for a client-mode field. Either all items are returned or none is.

The secret list shows the `field`, the `mode` and `set` for each field. A set field also shows `updated_at`, `stored_mode` (the mode in which the value is stored) and `recipients`, the IDs of the keys that can open the value. A client-mode field shows its `recovery` key. The answer also has the `tenant` of the record, which is part of the protection of a sealed value.

Errors on secret routes:

- `403`: the record is readable, but the caller lacks the permission of the route.
- `404`: the record is hidden, the field is not declared, or the value is not set.
- `413`: the value is larger than the field's `maxSize`.
- `422`: the value is invalid, or the sealed value is malformed or lacks the recovery key.
- `503`: the server does not have the key of the value, or has no key at all.

Values never appear in the record, list, query, sync or webhook responses. See [Secret fields](secrets.md) for the rules, the commands, and what is protected.

## Admin routes

Admin requests use the same bearer header and require the configured admin role. Definition bodies are JSON; `PATCH` record correction accepts JSON Merge Patch or JSON Patch; see [Partial updates with JSON Patch](#partial-updates-with-json-patch).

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
| `GET /_admin/v1/entities/{name}/permissions` | Describe what each operation allows. See [Permissions of an entity](#permissions-of-an-entity). |
| `POST /_admin/v1/entities/{name}/permissions/test` | Test the operations for a list of groups, sent as `{"roles":["editors"]}`. |
| `PATCH /_admin/v1/entities/{name}/records/{id}` | Correct a record administratively. Accepts JSON Merge Patch or JSON Patch. |
| `POST /_admin/v1/apply` | Publish an array of definitions; optional `force`. Global admin role with tenants. |
| `POST /_admin/v1/jwks/reload` | Reload authentication keys. |
| `GET /_admin/v1/deliveries` | List webhook deliveries (`status=failed` or `pending`, default `failed`; `limit` default 100, maximum 200). |
| `POST /_admin/v1/deliveries/{id}/retry` | Retry a failed webhook delivery. |
| `GET /openapi.json` | OpenAPI document for admin routes and active data entities. |

### Publishing safely

`GET`, `POST`, and `PUT` on a definition return its version as an `ETag`, such as `"3"`. Send it back as `If-Match: "3"` on `PUT` to publish only if nobody published in the meantime; otherwise the response is `412 Precondition Failed`. Without `If-Match`, the last publication wins. `POST` on the collection and `apply` ignore the header.

`validate` runs the checks of a publication and changes nothing. A definition that cannot be published gets the same error, such as a relation to a missing entity (`422`) or a cascade to an entity without a trash (`409`). Problems with existing records are reported with `200`:

- `count` and `examples` describe records that would become invalid. Publishing them requires `force`.
- `removed_secrets` lists the [secret fields](secrets.md) that the new definition drops, with the number of stored values. Publishing answers `409` with the same list in `secrets`; with `force` it deletes those values for good.
- `secret_data` describes records, also in the trash, that already hold a new secret field as a plain value. `force` does not bypass it: remove the field from the records first.
- `secret_modes` lists the stored values of a secret field whose mode differs from the new mode of the field, with `field`, `stored_mode` and `count`. Publishing still works. The values keep their stored mode until they are converted; see [Secrets encrypted by the client](secrets.md#secrets-encrypted-by-the-client).
- `secret_recovery` lists the client-mode fields with stored values that the new recovery key cannot open, with `field` and `count`. Publishing answers `409` unless you use `force`. See [Change the recovery key](secrets.md#change-the-recovery-key).
- `duplicates` lists values that violate a unique constraint. `force` does not bypass them. While they are present, checks involving other entities and webhook secrets are skipped: resolve the duplicates and validate again.

Send `If-Match` with the version that the definition replaces to get `412` when another version of the entity is already published.

A successful check is not a reservation: records and definitions can change before the publication, which repeats every check. `validate` reads all records of the entity and, like a publication, blocks writes while it checks relations and builds any new indexes, so avoid calling it on every keystroke.

### Permissions of an entity

`GET /_admin/v1/entities/{name}/permissions` returns one item for each operation of the entity, with its `operation` and `kind`:

- `none`: nobody may perform the operation.
- `public`: anyone may, without a token. With tenant scoping, a public rule never allows access.
- `roles`: the groups listed in `roles` may perform it.
- `complex`: another rule. Its text is in `rule`.

`restore` has `inherited_from: "delete"` when the definition has no restore rule. `reveal` appears only for an entity with secret fields, and `restore` only for an entity with trash. The answer also has the `version` and the `known_roles`, which are the groups named in the rules of all entities.

`POST .../permissions/test` tells, for each operation, whether the groups in `roles` may perform it. Send at most 50 different group names, each one not empty and at most 200 bytes long. Each result has `operation`, `result` and `depends_on`. The `result` is `yes`, `no` or `depends`. For `depends`, `depends_on` names what the answer needs: `record`, `subject` or `tenant`. Update, delete, restore and reveal also need the read rule, so their result includes it.

```bash
curl -X POST "http://127.0.0.1:8081/_admin/v1/entities/notes/permissions/test" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"roles":["editors"]}'
```

Both routes need the admin role, as the other admin routes do.

### Effect on running requests

Publishing a definition with `POST`, `PUT` or `apply` reads the records of the entity again and builds new indexes. Until it ends, record requests for **every** entity wait, reads included. The time grows with the number of records: with 100,000 small records on a laptop it took between 4 and 14 seconds. Publish changes to large entities when traffic is low.

Neither listener can answer a request that takes more than 30 seconds. The publication, or a write that was waiting for it, may still have succeeded: read the entity or the record before you try again.

`validate` does not stop reads. It stops writes only while it checks relations and builds new indexes, which takes longest when text search changes.

### Compatibility checks and tenants

Definitions are shared by all tenants, so `validate` and publishing check the records of every tenant. When tenant scoping is active, the response describes only the caller's tenant:

- `count` covers every tenant, while `examples` lists only the caller's records. A positive `count` with empty `examples` means that the problems found belong to other tenants. In `validate`, a record that fails both the schema and a relation check counts twice; a rejected publication reports only the first check that failed.
- `removed_secrets` and the `count` of `secret_data` cover every tenant.
- `duplicates` lists only the caller's groups. `hidden_duplicates: true` reports that other tenants also have records violating a unique constraint; publication is rejected in that case too.

These totals describe data of other tenants without showing it, and the caller chooses the definition to check: by trying different schemas, a caller could infer values stored by other tenants. For this reason, validating and publishing require the global admin role when tenant scoping is active; see [configuration.md](configuration.md#admin-roles).
