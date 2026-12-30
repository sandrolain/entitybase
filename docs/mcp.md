# Connect an agent (MCP)

Entitybase includes a [Model Context Protocol](https://modelcontextprotocol.io/) server. An agent can discover your entities, read their schema, and work on records, with the same access rules, tenant limits, and validation as the REST API. It is off by default.

## Try it locally

This uses a server without authentication, so the agent sees every record. [Download Entitybase](getting-started.md#download) and run the commands from its directory; if the server of that guide is running, stop it first.

Start the server with MCP and its write tools enabled:

```bash
ENTITYBASE_AUTH_DISABLED=true ENTITYBASE_DATA_DIR=./data/examples ENTITYBASE_MCP_ENABLED=true ENTITYBASE_MCP_WRITES=true ./entitybase serve
```

In a second terminal, publish an entity to work on:

```bash
./entitybase apply -f examples/notes/entities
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
| `get` | `entity`, `id`; optional `expand`, `fields` | One record. `fields` is a comma-separated list of top-level `data` fields to return. |
| `create` | `entity`, `data`; optional `id` | The new record. `id` must be a canonical UUIDv7. With an `id`, the call can be repeated safely. |
| `update` | `entity`, `id`, `data`; optional `revision` | The changed record. `data` is a JSON Merge Patch. |
| `delete` | `entity`, `id`; optional `revision` | Confirmation. Relations with `cascade` delete related records too. |

`create`, `update`, and `delete` exist only when `mcp.writes` is true. With `revision`, a change is refused if the record has changed since the agent read it.

Limits: 20 records per page by default and 50 at most, three `expand` paths, and 256 KiB per result. A larger result is refused with a suggestion to ask for less. To read part of a large record, pass `fields` to `get`.

There are no tools for definitions, administration, files, trash, sync, or [secret fields](secrets.md), because a secret value would enter the conversation.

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

With a fixed token like this one, obtain it from your provider and replace it when it expires. A client that can sign in by itself does not need it: see [Connect a client that signs in with OAuth](#connect-a-client-that-signs-in-with-oauth). A client that runs in a browser also needs its origin in `cors.allowed_origins`.

## Connect a client that signs in with OAuth

Some clients, such as ChatGPT, sign the user in with OAuth instead of using a token you paste. Entitybase does not handle the sign-in: it only tells the client where the Identity Provider is. Set up Entitybase and the Identity Provider as described below.

Entitybase settings:

```yaml
mcp:
  enabled: true
  audience: https://api.example.com/mcp
  writes: false
  resource_url: https://api.example.com/mcp
  scopes: [openid, offline_access, groups]
```

- `mcp.resource_url` is the public address of the endpoint. It must use HTTPS and end in `/mcp`; HTTP is allowed only on a loopback address. It must not have a query or a fragment. Empty, the default, turns discovery off.
- `mcp.scopes` is the list of scopes that the discovery documents name. The default is `openid` and `offline_access`.
- Both settings are used only when MCP and authentication are enabled.
- With `mcp.resource_url` set, the server starts only if `auth.issuer` is an HTTPS URL, because clients use it to find the Identity Provider.
- `mcp.audience` must differ from `auth.audience`.

Identity Provider settings:

- **Register the client in advance.** Entitybase does not register clients. Use the callback URL that the client shows you.
- **Issue JWT access tokens whose `aud` is `mcp.audience`.** Clients send the `resource` parameter ([RFC 8707](https://www.rfc-editor.org/rfc/rfc8707)) with the value of `mcp.resource_url`. If your Identity Provider copies that value into `aud`, set `mcp.audience` to the same value as `mcp.resource_url`, as in the example above.
- **Scopes.** `offline_access` lets the client renew its access without a new sign-in. If your rules use roles or groups, add the scope that puts them in the token, often `groups`. Otherwise the token is valid but has no roles.
- **Sign-in frequency.** The refresh token lifetime, set in the Identity Provider, decides how often the user signs in again.
- **Permissions.** The agent acts as the user who signs in, with that user's permissions. To give an agent different permissions, create a separate user or group for it in the Identity Provider and write the rules for it. See [Users and services](rules.md#users-and-services).

Entitybase serves two discovery documents without a token: `/.well-known/oauth-protected-resource` and `/.well-known/oauth-protected-resource/mcp` ([RFC 9728](https://www.rfc-editor.org/rfc/rfc9728)). They name the resource, the Identity Provider from `auth.issuer`, and the scopes. With `mcp.resource_url` set, every `401` response from `/mcp` has a `WWW-Authenticate` header with `resource_metadata` and `scope`, which point the client to these documents. A reverse proxy must forward both discovery paths to the data listener, as well as `/mcp`.

Discovery requests count against the per-IP rate limit. Behind a proxy, all clients share the address of the proxy, so they share this limit.

To check the `401` response, call `/mcp` without a token:

```bash
curl -i -X POST https://api.example.com/mcp \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

The response status is `401`, and its `WWW-Authenticate` header contains `resource_metadata` and `scope`.

## Use standard input and output

`entitybase mcp` serves one local client that starts the command itself. It reads the same configuration as the server, with MCP enabled, and the token from `ENTITYBASE_MCP_TOKEN`:

```bash
entitybase mcp --config ./entitybase.yaml
```

The command opens the data directory directly, so it cannot run while a server uses the same directory. When a server is running, connect over HTTP instead. With `auth.disabled: true` no token is needed, and the client sees every record.

## Give an agent the right access

- **Choose the identity.** With the token of a person, the agent can do what that person can do. For an agent that works on its own, use a service account and name it in the rules, for example `$auth.sub = "report-agent"`; see [Users and services](rules.md#users-and-services).
- **Keep writes off** unless the agent needs them. `mcp.writes` applies to every MCP client; to limit a single agent, use the rules.
- **Treat records as data.** A record can contain text written by anyone, including instructions meant to mislead a model. The tool descriptions warn the agent about this, but that is not a guarantee: the access rules are what limits the damage.
- **Turn on the [trash](definitions.md#common-additions)** for entities an agent can delete from, so that records can be restored.

Requests count toward the same [rate limits](configuration.md#cors-and-rate-limits) as the REST API and are covered by the same [audit](operations.md#audit).
