# Connect an agent (MCP)

Entitybase includes a [Model Context Protocol](https://modelcontextprotocol.io/) server. An agent can discover your entities, read their schema, and work on records, with the same access rules, tenant limits, and validation as the REST API. It is off by default.

## Try it locally

This uses a server without authentication, so the agent sees every record. Run the commands from the repository root; if the server of [Getting started](getting-started.md) is running, stop it first.

Start the server with MCP and its write tools enabled:

```bash
ENTITYBASE_AUTH_DISABLED=true ENTITYBASE_DATA_DIR=./data/examples ENTITYBASE_MCP_ENABLED=true ENTITYBASE_MCP_WRITES=true go run ./cmd/entitybase serve
```

In a second terminal, publish an entity to work on:

```bash
go run ./cmd/entitybase apply -f examples/notes/entities
```

Connect your client to `http://127.0.0.1:8080/mcp`. For example, with Claude Code:

```bash
claude mcp add --transport http entitybase http://127.0.0.1:8080/mcp
```

Then ask it something like "What entities are in Entitybase? Create a draft note with the shopping list, then list my drafts".

To check the endpoint without an agent, call a tool with `curl`:

```bash
curl http://127.0.0.1:8080/mcp \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"query","arguments":{"entity":"notes","limit":5}}}'
```

## Tools

| Tool | Arguments | Result |
|---|---|---|
| `list_entities` | none | Names of the entities the caller can use. |
| `describe_entity` | `entity` | JSON Schema, relations, and search fields. |
| `query` | `entity`; optional `filter`, `sort`, `fields`, `limit`, `cursor`, `count`, `expand`, `search`, `match` | A page of readable records. The arguments work as in the [list parameters](api.md#list-parameters). |
| `get` | `entity`, `id`; optional `expand` | One record. |
| `create` | `entity`, `data`; optional `id` | The new record. With an `id`, a canonical UUIDv7, the call can be repeated safely. |
| `update` | `entity`, `id`, `data`; optional `revision` | The changed record. `data` is a JSON Merge Patch. |
| `delete` | `entity`, `id`; optional `revision` | Confirmation. Relations with `cascade` delete related records too. |

`create`, `update`, and `delete` exist only when `mcp.writes` is true. With `revision`, a change is refused if the record has changed since the agent read it.

Limits: 20 records per page by default and 50 at most, three `expand` paths, and 256 KiB per result. A larger result is refused with a suggestion to ask for less.

There are no tools for definitions, administration, files, trash, or sync.

## Turn it on in production

```yaml
mcp:
  enabled: true
  audience: entitybase-mcp
  writes: false
```

The matching variables are `ENTITYBASE_MCP_ENABLED`, `ENTITYBASE_MCP_AUDIENCE`, and `ENTITYBASE_MCP_WRITES`; see [configuration.md](configuration.md).

Your Identity Provider must issue access tokens for the audience in `mcp.audience`. It must differ from the REST audience in `auth.audience`: a token issued only for one is refused by the other. The issuer, the keys, and the claims for subject, roles, and tenant are the same.

The endpoint is `/mcp` on the data listener. Publish it over HTTPS like the rest of the [data API](operations.md#listeners-and-exposure).

## Connect a remote client

The transport is Streamable HTTP, and every request needs a bearer token. Many clients accept settings like these; check the documentation of yours for the exact form:

```json
{
  "mcpServers": {
    "entitybase": {
      "type": "http",
      "url": "https://api.example.com/mcp",
      "headers": { "Authorization": "Bearer ${ENTITYBASE_MCP_TOKEN}" }
    }
  }
}
```

Entitybase does not start a sign-in for the client: obtain the token from your provider, and replace it when it expires. A client that runs in a browser also needs its origin in `cors.allowed_origins`.

## Use standard input and output

`entitybase mcp` serves one local client that starts the command itself. It reads the same configuration as the server, with MCP enabled, and the token from `ENTITYBASE_MCP_TOKEN`:

```bash
entitybase mcp --config ./entitybase.yaml
```

The command opens the data directory directly, so it cannot run while a server uses the same directory. When a server is running, connect over HTTP instead. It also needs a valid token: with authentication disabled its tools answer "authentication failed", so use HTTP for a trial without users.

## Give an agent the right access

- **Choose the identity.** With the token of a person, the agent can do what that person can do. For an agent that works on its own, use a service account and name it in the rules, for example `$auth.sub = "report-agent"`; see [Users and services](rules.md#users-and-services).
- **Keep writes off** unless the agent needs them. `mcp.writes` applies to every MCP client; to limit a single agent, use the rules.
- **Treat records as data.** A record can contain text written by anyone, including instructions meant to mislead a model. The tool descriptions warn the agent about this, but that is not a guarantee: the access rules are what limits the damage.
- **Turn on the [trash](definitions.md#common-additions)** for entities an agent can delete from, so that records can be restored.

Requests count toward the same [rate limits](configuration.md#cors-and-rate-limits) as the REST API and are covered by the same [audit](operations.md#audit).
