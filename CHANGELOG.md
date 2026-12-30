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

### Performance

- Indexes are created in the order of the definition. Before, the order was random, so the same query could be a few times slower in one database than in another. Existing indexes are not rebuilt.

### Upgrading

- The first start adds two tables to the database. As with every upgrade, make a backup first: earlier versions cannot open the updated data.

## 1.1.0 - 2026-12-30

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
