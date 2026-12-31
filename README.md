<picture>
  <source media="(prefers-color-scheme: dark)" srcset="ui/src/assets/logo-dark.svg">
  <img src="ui/src/assets/logo-light.svg" alt="" width="96">
</picture>

# Entitybase

A single-binary backend on SQLite for applications **and AI agents**, for people who already have an Identity Provider. You describe your entities in JSON; Entitybase serves them through a REST API and a built-in [MCP](https://modelcontextprotocol.io/) server, with validation and per-record access rules.

**[Get started](docs/getting-started.md)** · **[Connect an agent](docs/mcp.md)** · **[Examples](examples/README.md)** · **[Documentation](docs/README.md)**

![The admin console editing the fields of an entity](docs/assets/console.jpg)

## Built for agents, with your rules

Turn MCP on, publish an entity, and any MCP client can use it: there is no server to write and no tool to describe. The agent discovers the entities, reads their schema, and works on the records through the same checks as every other client.

- **The agent is a user, not an administrator.** Each call carries a token of your Identity Provider, and sees only the records the access rules allow to that user and tenant.
- **Read-only until you decide.** Reading and searching come first; creating, updating and deleting need a separate setting.
- **Separate tokens.** MCP has its own audience: a token issued only for MCP does not open the REST API, and the reverse.
- **Validated writes.** What an agent sends must match the JSON Schema, the unique values and the rules, or it is refused with the reason.
- **Definitions stay out of reach.** No tool changes schemas, rules or settings.

| Tool | What the agent can do |
|---|---|
| `list_entities`, `describe_entity` | Discover the data and its schema |
| `query`, `get` | Filter, sort, search, and follow relations |
| `create`, `update`, `delete` | Change records, only when writes are enabled |

It works over HTTP for remote agents, and over standard input and output for a local one. [Connect an agent](docs/mcp.md) in a few minutes.

## Is it for you?

Entitybase fits when:

- you already have an Identity Provider that issues JWTs, such as Authelia, Keycloak, Auth0, or Entra ID;
- you want an API, for people and agents, over structured records without writing a backend for each entity;
- one server with a local disk is enough.

Look elsewhere when you need built-in user accounts, several servers writing to the same data, or free-form SQL and server-side business logic.

**Status:** ready to [download](docs/getting-started.md#download) for macOS and Linux, or as a container image. Versions follow [compatibility rules](docs/operations.md#versions-and-compatibility), and the [changelog](CHANGELOG.md) lists what each one contains.

## Features

- **Entities defined at runtime:** JSON Schema validation, versioned definitions, compatibility checks against existing data.
- **Access rules per record:** deny by default, evaluated against the JWT claims, with optional tenant isolation.
- **REST API:** CRUD, filtering, sorting, cursor pagination, relations and expansion, substring and full-text search.
- **Client support:** incremental sync, trash and restore, idempotent creation with client-chosen IDs.
- **Several records at once:** up to 100 changes saved together or not at all, and [import and export](docs/import-export.md) of records as a file.
- **MCP server:** the same data and rules for agents, read-only by default.
- **Attachments and webhooks:** files stored on disk, signed webhooks through an outbox.
- **Secret fields:** encrypted values that only the callers you choose can read, for people and for services such as Docker Compose stacks. The server can encrypt them, or the writer's computer can, so that the server cannot read them.
- **Admin console:** an optional web page to inspect definitions, invalid records and webhook deliveries, and to edit and publish definitions when you allow it.
- **Content dashboard:** an optional web page for signed-in people. They search, edit and restore the records that the rules allow, with files and secrets.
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

Once published, each user sees and edits only their own notes, from an application:

```bash
curl -X POST http://127.0.0.1:8080/api/v1/entities/notes \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"title":"Hello"}'
```

and an agent acting for that user finds the same notes with the `query` tool.

## License

[Apache License 2.0](LICENSE).
