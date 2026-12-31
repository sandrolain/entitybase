# Entity definitions

An entity definition describes the JSON records Entitybase stores and the rules and capabilities available for them. Publish definitions with `entitybase apply`; the CLI validates the definition and applies the set of files as one change.

## Minimal definition

```json
{
  "name": "notes",
  "schema": {
    "type": "object",
    "required": ["title"],
    "properties": {
      "title": { "type": "string", "minLength": 1 },
      "body": { "type": "string" },
      "owner": { "type": "string", "readOnly": true }
    }
  },
  "indexes": ["title"],
  "rules": {
    "read": "owner = $auth.sub",
    "create": "owner = $auth.sub",
    "update": "owner = $auth.sub",
    "delete": "owner = $auth.sub"
  },
  "defaults": { "owner": "$auth.sub" }
}
```

`name` is a lowercase identifier beginning with a letter; it may contain lowercase letters, digits, and underscores, up to 63 characters. `schema` must be a JSON Schema object with at least one property. As in JSON Schema, records may contain fields that the schema does not declare; add `"additionalProperties": false` to the schema to reject them. The default for an omitted optional field is absent unless `defaults` supplies it.

## Top-level keys

Only the keys below are accepted. Unknown keys make the definition invalid.

- **`name`** (required): entity name. `schema`, `system`, and `admin` are reserved.
- **`schema`** (required): JSON Schema Draft 2020-12 object schema. It defines field types, required fields, validation constraints, and `readOnly` fields. External schema references are not accepted.
- **`defaults`**: object of values assigned when creating a record. A default may be an identity expression such as `"$auth.sub"` or `"$auth.tenant"`. Fields with an identity expression are controlled by the server and clients cannot supply them; other defaults apply only when the client omits the field.
- **`indexes`**: query indexes. An entry can be a field name, a compound ordered list of 2–5 distinct fields, or an object `{ "fields": ["title"], "fold": true }`. Indexed fields must be declared scalar fields, except that arrays of scalars can have a single-field index for `contains`. Compound indexes support filters and sorting beginning with their first field. Nested object properties can be indexed up to four levels, such as `address.city`. A `fold` index is for one string field and enables case-insensitive `ieq` and `iprefix`; it does not remove accents. Relations of kind `many` receive an index automatically. When a query can use several indexes that look equally good, SQLite uses the one created last, so list the field that narrows the results most as the last one. Changing the order in a later version does not rebuild existing indexes.
- **`search`**: up to 10 declared string fields, including nested fields, searched by the text search API. Search behavior and options are documented in [api.md](api.md).
- **`relations`**: map relation field names to `{ "entity": "projects", "kind": "one" }` or `kind: "many"`. A `one` field is a string (nullable is allowed); a `many` field is an array of strings. `onDelete` is `restrict` by default or `cascade`; cascade is allowed only for `one`. The target entities must be published and active. Relationship expansion is covered in [api.md](api.md).
- **`unique`**: up to 10 unique constraints, each a list of 1–5 distinct scalar fields. For tenant-scoped entities the tenant is part of the unique key. Missing or null values do not collide. Numeric fields in a unique constraint are limited to absolute values of `9007199254740991` on writes. Existing duplicate values prevent publication, including with `force=true`.
- **`query`**: `{ "unindexed": true }` allows filters on fields without a suitable index. The default is false. It does not create an index.
- **`rules`**: access rules for `read`, `create`, `update`, `delete`, and `restore`. Missing or null rules deny the operation. See [rules.md](rules.md).
- **`tests`**: rule test cases evaluated whenever a definition is published. A failing test rejects publication even with `force=true`. See [rules.md](rules.md) for the case format.
- **`trash`**: enables the trash for the entity. `{ "retention": "30d" }` sets the retention; the default is 30 days. Positive Go durations and a `d` day suffix are accepted. See [api.md](api.md) for trash endpoints and [sync.md](sync.md) for tombstone retention.
- **`files`**: maps file field names to options: `multiple` (default false), `maxSize` (a positive integer followed by `B`, `KB`, `MB`, or `GB`), and `types` (up to 20 MIME types or type wildcards). If `maxSize` is omitted, the global file size limit applies. A file field cannot also be a schema property or relation. See [files.md](files.md).
- **`display`**: optional names and lists for clients. `label` (1 to 100 characters, without control characters) is the name shown for the entity. `title` names a top-level string field. `columns` (up to 10) and `order` (up to 100) name top-level fields. Each field must be declared in `schema`, and cannot be a file or secret field. The [content dashboard](dashboard.md) uses them, and the server returns them with the [metadata](api.md#entities-metadata-and-permissions) of the entity. Unknown keys make `display` invalid.
- **`secrets`**: up to 10 fields whose values are encrypted and never returned with records. Each one is declared as `{ "maxSize": "16KB" }`, or in client mode with `mode` and `recovery`, and its name must not be in `schema`. A `reveal` rule is needed to read the values. See [secret fields](secrets.md).
- **`webhooks`**: up to 10 named subscriptions. An event webhook has `name`, `url`, `secretEnv`, and one or more `events` (`create`, `update`, or `delete`). A scheduled webhook uses `schedule` with an indexed date-time `field` and optional rule `filter` instead of `events`. `url` must be an absolute HTTP or HTTPS URL without user information or a fragment. `secretEnv` names the environment variable holding the signing secret. See [webhooks.md](webhooks.md).

## Common additions

Each fragment is a top-level key to add to a definition. The fields it names must be in the `schema`, except file and secret fields. The [examples](../examples/README.md) show them in complete definitions.

Fast filters and sorting: one field, two fields together, and a text field compared without regard to case:

```json
"indexes": ["status", ["project_id", "status"], { "fields": ["name"], "fold": true }]
```

A value that is encrypted, stored apart from the record, and revealed only to callers with the `reveal` rule:

```json
"secrets": { "token": { "maxSize": "16KB" } }
```

A value that the writer encrypts for its readers, so that the server cannot open it. `recovery` is required, and holds the fingerprint of the recovery key, which starts with `hpke:` and has 32 hexadecimal digits:

```json
"secrets": {
  "token": {
    "mode": "client",
    "recovery": "hpke:<32 hexadecimal digits>",
    "maxSize": "16KB"
  }
}
```

`mode` is `server` (the default) or `client`. A server-mode field does not accept `recovery`. See [Secrets encrypted by the client](secrets.md#secrets-encrypted-by-the-client).

A label and a few top-level fields for clients:

```json
"display": { "label": "Notes", "title": "title", "columns": ["title", "owner"] }
```

A reference to a record of another entity, deleted together with it:

```json
"relations": { "project_id": { "entity": "projects", "kind": "one", "onDelete": "cascade" } }
```

No two records with the same email, and no repeated number within the same year:

```json
"unique": [["email"], ["year", "number"]]
```

Text search on two fields, and deleted records kept for 30 days:

```json
"search": ["title", "summary"],
"trash": { "retention": "30d" }
```

Attachments, limited by size and type:

```json
"files": { "attachments": { "multiple": true, "maxSize": "5MB", "types": ["application/pdf", "image/*"] } }
```

A signed call to another service when a record is created:

```json
"webhooks": [
  {
    "name": "new_order",
    "events": ["create"],
    "url": "https://hooks.example/orders",
    "secretEnv": "ENTITYBASE_WEBHOOK_SECRET"
  }
]
```

## Publish a definition

The `entitybase apply` command publishes one JSON definition or all `*.json` files in a directory. For example:

```bash
entitybase apply -f definitions --server http://127.0.0.1:8081
```

The admin API requires an authorized admin token; set `ENTITYBASE_TOKEN` for the CLI. In the Compose setup, `task compose:entities` applies the bundled definitions to the local admin API. See [getting-started.md](getting-started.md).

You can also edit, check, and publish definitions in the [admin console](ui.md#edit-definitions).

While a definition is published, record requests for every entity wait. This matters for entities with many records: see [api.md](api.md#effect-on-running-requests).

## Change a definition

Entitybase checks the proposed definition against existing records and dependent definitions before publishing. A change that makes existing records invalid is rejected unless it can be published with `force`. The CLI `--force` flag sends `force=true`; nonconforming existing records are marked with the version that invalidated them. Force does not bypass unique-constraint violations or failing rule tests. Compatibility requirements for relations and fields referenced by rules still apply. The admin validate endpoint can check a proposed definition without publishing it. See [operations.md](operations.md) for administration details.

## Client-chosen IDs

Use `PUT /api/v1/entities/{entity}/{id}` to create a record with a client-chosen canonical lowercase UUIDv7. The request uses the entity's normal create rules, defaults, read-only fields, and unique constraints. Repeating the same canonical JSON input as the same identity returns the existing result; using the ID for different input or an ID already used by another creation returns a conflict. Deleted IDs cannot be reused. See [api.md](api.md) and [sync.md](sync.md).
