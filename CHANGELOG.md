# Changelog

Changes that matter to people who run Entitybase or build on it. Version numbers follow [Semantic Versioning](https://semver.org/); [Versions and compatibility](docs/operations.md#versions-and-compatibility) explains what they cover.

## 1.2.0 - unreleased

### Secret fields

- A definition can declare `secrets`: fields for tokens and passwords, encrypted by the server and stored apart from the record. The value never appears in records, lists, search, sync, webhooks, MCP or logs. See [Secret fields](docs/secrets.md).
- A new access rule, `reveal`, decides who can read the values. It is denied by default. Each reading is written to the audit log.
- New API requests list, set, delete and reveal the values, one at a time or up to 50 together.
- New setting `secrets.key_file`, needed only by definitions with secret fields.
- New commands: `entitybase secrets keygen` creates a key, `secrets rewrap` completes a change of key, `secrets set` stores a value from standard input, and `secrets exec` runs a program, such as `docker compose`, with secrets in its environment.
- A new [example](examples/docker-secrets/README.md) gives a token to a Docker Compose service without a `.env` file.
- A secret field can use `"mode": "client"` with a `recovery` key. The writer encrypts the value on their own computer, for the public keys of the readers, so the server cannot open it. See [Secrets encrypted by the client](docs/secrets.md#secrets-encrypted-by-the-client).
- The API takes and returns client-mode values as `sealed` objects. The list of secret fields shows the mode, the stored mode, the recovery key and the readers of each value.
- New client-mode commands: `secrets keygen --client` and `--sign` create keys, `secrets public-key` prints the public part of a key, `secrets set` and `secrets seal` take `--recipients` and `--sign-key`, `secrets exec` takes `--identity` and `--writers`, `secrets recipients` changes the readers of a value, and `secrets recover-test` checks the recovery key.
- `validate` reports the stored values whose mode differs from the new mode of their field, as `secret_modes`, and the values that a new recovery key could not open, as `secret_recovery`.

### Content dashboard

- A new optional web page at `/app/` on the data listener, for signed-in people. It is off by default and has its own settings under `dashboard`. People search, filter, create and edit the records that the rules allow them, with their files, secrets and trash. When two people change the same record, the page merges the changes and asks only about the fields that both changed. See [Content dashboard](docs/dashboard.md).

### Definitions and permissions

- A definition can declare `display`, with a label, a title, and lists of top-level fields. The server returns it with the metadata of the entity.
- New data routes: `GET /api/v1/entities` lists the entities that a caller can use, `GET /api/v1/entities/{entity}/metadata` describes one entity for clients, and `GET /api/v1/entities/{entity}/{id}/permissions` tells what a caller may do with one record. See [Entities, metadata and permissions](docs/api.md#entities-metadata-and-permissions).
- New admin routes show the permissions of an entity and test them for groups of users.
- The admin console has a Permissions section on the entity page. It shows who is allowed each operation, tests access for groups, and turns a change into a draft to review and publish. See [Permissions](docs/ui.md#permissions).

- The Docker Compose example includes the dashboard, and its user `luca` is now in the `editors` group.

### Import, export and changes to several records

- New commands `entitybase records export` and `entitybase records import` move the records that a caller can read between servers, or start a list of records from a file. See [Import and export](docs/import-export.md).
- New `POST /api/v1/batch` runs up to 100 creates, updates and deletes, on one or more entities, in one transaction. See [Write several records together](docs/api.md#write-several-records-together).
- The content dashboard can select up to 100 records of a list, then set one field on all of them or delete them. See [Change several records](docs/dashboard.md#change-several-records).
- Items of the trash list can have a `title`: the value of the `display.title` field, when the caller may also read the record. The dashboard trash shows this title instead of the ID. See [Data routes](docs/api.md#data-routes).
- The metadata of an entity lists `assigned`, the fields that a create request must not contain, because they are read-only or taken from the access token. See [Entities, metadata and permissions](docs/api.md#entities-metadata-and-permissions).

### Sign-in

- Reloading the admin console or the dashboard signs in again on its own and returns to the same place, while the session at the identity provider is active. Before, the page showed the **Sign in** button. The access token is still kept only in memory.

### Performance

- Indexes are created in the order of the definition. Before, the order was random, so the same query could be a few times slower in one database than in another. Existing indexes are not rebuilt.

### Upgrading

- The first start adds two tables to the database. As with every upgrade, make a backup first: earlier versions cannot open the updated data.

## 1.1.1 - 2026-12-31

### Administration

- The admin console works behind a reverse proxy that signs people in with a session cookie, such as Caddy with Authelia. It used to stop with "Configuration could not be loaded". The server still accepts only its own access tokens and ignores cookies. See [Behind a proxy that asks people to sign in](docs/ui.md#behind-a-proxy-that-asks-people-to-sign-in).
- When the server gives no answer, the console suggests reloading the page, because the session of the proxy may have expired.

## 1.1.0 - 2026-12-31

### Data and rules

- Reading one record accepts `fields`, as lists do, to return only some top-level data fields. A client that sent `fields` on a single record used to get the whole record; it now gets only the fields it names.
- The MCP `get` tool accepts `fields`, so an agent can read part of a record that is too large for one result.
- `PATCH` on a record accepts JSON Patch (`application/json-patch+json`), a list of operations applied to the current record. Two clients that add to the same list at the same time no longer lose one of the additions. JSON Merge Patch still works as before. See [Partial updates with JSON Patch](docs/api.md#partial-updates-with-json-patch).
- The admin correction `PATCH` for a record also accepts JSON Patch.
- A `PUT` body with a number whose exponent has millions of digits no longer keeps the server busy for seconds.

### Access

- The MCP endpoint can publish OAuth discovery information, so that clients which sign in with OAuth can find the Identity Provider. It is off by default. See [Connect a client that signs in with OAuth](docs/mcp.md#connect-a-client-that-signs-in-with-oauth).
- New settings `mcp.resource_url` and `mcp.scopes`.
- With discovery on, unauthorized responses from the MCP endpoint point to it in their `WWW-Authenticate` header.
- Browser clients on allowed origins can read the `WWW-Authenticate` header.
- The description of the MCP `create` tool states that `id` must be a UUIDv7.

## 1.0.0 - 2026-12-27

The first published version.

### Data and rules

- Entities defined at runtime with JSON Schema, versioned, and checked against the existing records before publication.
- Access rules per record, denied by default and evaluated against the token claims, with optional tenant isolation and tests inside the definition.
- Relations with expansion, unique values, indexes, substring and full-text search, trash with retention.
- File attachments stored on disk.

### Access

- REST API with filters, sorting, cursor pagination, incremental sync, and idempotent creation.
- MCP server for AI agents, over HTTP or standard input and output. It is off by default, and read-only until writes are enabled.
- Signed webhooks with retries and scheduled reminders.
- Tokens verified against the keys of an external Identity Provider. Entitybase has no user accounts of its own.

### Administration

- Admin API on a separate listener, and an optional web console to inspect entities, invalid records and webhook deliveries, and to edit and publish definitions when allowed.
- Backup and restore commands. Restore checks the backup before it replaces the data.
- OpenTelemetry traces and metrics, audit log, and rate limits.

### If you built the earlier `v1.0.0` tag

A `v1.0.0` tag existed from 26 December 2026, before this release, without published files. The storage format is the same. Check these points before you replace that build:

- **With tenant scoping active, set `auth.global_admin_role`.** Validating and publishing definitions, and enabling or disabling entities, now require that role in addition to the admin role. If it is not configured, nobody can perform these operations. See [Admin roles](docs/configuration.md#admin-roles).
- Backups failed with "database disk image is malformed" when an entity had an index with `"fold": true`. The data was not damaged. Take the backup before the upgrade with the new program: `entitybase backup` does not change the database.
- With tenant scoping active, validation, publication and invalid-record responses show only the records of the caller's tenant.
- Definition responses carry an `ETag`, and `PUT` honors `If-Match`, so that two administrators do not overwrite each other.
- `validate` runs every check of a publication, and refuses definitions that it accepted before but that could not be published.
