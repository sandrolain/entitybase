<picture>
  <source media="(prefers-color-scheme: dark)" srcset="ui/src/assets/logo-dark.svg">
  <img src="ui/src/assets/logo-light.svg" alt="" width="96">
</picture>

# Entitybase

A single-binary REST backend on SQLite for people who already have an Identity Provider. You describe your entities in JSON, Entitybase serves them with validation and per-record access rules.

## Features

- **Entities defined at runtime:** JSON Schema validation, versioned definitions, compatibility checks against existing data.
- **Access rules per record:** deny by default, evaluated against the JWT claims, with optional tenant isolation.
- **REST API:** CRUD, filtering, sorting, cursor pagination, relations and expansion, substring and full-text search.
- **Client support:** incremental sync, trash and restore, idempotent creation with client-chosen IDs.
- **Attachments, webhooks and MCP:** files stored on disk, signed webhooks through an outbox, a Model Context Protocol server for agents.
- **Admin console:** an optional web page to inspect definitions, invalid records and webhook deliveries, and to edit and publish definitions when you allow it.
- **Operations:** one static binary with no CGO, backup and restore, OpenTelemetry traces and metrics.

Entitybase does not manage users, passwords or logins: it verifies the tokens issued by your Identity Provider.

## Example

A definition:

```json
{
  "name": "notes",
  "schema": {
    "type": "object",
    "required": ["title"],
    "properties": {
      "title": { "type": "string", "minLength": 1 },
      "owner": { "type": "string", "readOnly": true }
    }
  },
  "defaults": { "owner": "$auth.sub" },
  "indexes": ["owner"],
  "rules": {
    "read": "owner = $auth.sub",
    "create": "owner = $auth.sub",
    "update": "owner = $auth.sub",
    "delete": "owner = $auth.sub"
  }
}
```

Once published, each user sees and edits only their own notes:

```bash
curl -X POST http://127.0.0.1:8080/api/v1/entities/notes -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{"title":"Hello"}'
```

## Get started

[Getting started](docs/getting-started.md) takes you from a clone to a protected entity with Docker Compose and a local Identity Provider.

To build the binary (tool versions are pinned in `.tool-versions`, managed by [mise](https://mise.jdx.dev)):

```bash
mise install
task build
```

## Documentation

See the [documentation index](docs/README.md).

## Development

```bash
task check
task test:integration
```

`task check` runs lint, tests and the vulnerability scans of the server and the admin console; the integration tests need Docker.

`task build` compiles the admin console with [Bun](https://bun.com/) and includes it in `bin/entitybase`. `go build` and `go install` alone produce a server without the console. The tool versions are in [`.tool-versions`](.tool-versions).

## License

[Apache License 2.0](LICENSE).
