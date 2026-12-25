# Model Context Protocol (MCP)

Entitybase can expose the data API as MCP tools at `POST /mcp` on the data listener. MCP is disabled by default. Enable `mcp.enabled` (or `ENTITYBASE_MCP_ENABLED=true`). When JWT authentication is active, configure `mcp.audience` (or `ENTITYBASE_MCP_AUDIENCE`) to a non-empty audience different from the REST audience. MCP requests use tokens issued for that audience. They use the same entity rules, tenant scope, and auditing as data API requests.

`mcp.writes` (or `ENTITYBASE_MCP_WRITES`) defaults to `false`. With writes disabled, only these read tools are registered:

- `list_entities`: list entities available to the caller.
- `describe_entity`: return an entity schema, relations, and search fields.
- `query`: list readable records; supports filters, sort, field selection, pagination, count, expansion, and search.
- `get`: read one record, with optional relation expansion.

When `mcp.writes` is true, `create`, `update`, and `delete` tools are also registered. `update` uses JSON Merge Patch. These tools still enforce the data API's access rules. MCP query limits are at most 50 records per call; expansion accepts up to three paths and results are bounded to 256 KiB.

## Connect a client

For a remote MCP client, configure the Streamable HTTP endpoint `https://<data-host>/mcp` and send an MCP-audience bearer token. Example client settings (adapt the shape to the client):

```json
{
  "mcpServers": {
    "entitybase": {
      "url": "https://api.example/mcp",
      "headers": { "Authorization": "Bearer ${ENTITYBASE_MCP_TOKEN}" }
    }
  }
}
```

For a local MCP client using stdio, run `entitybase mcp` with `ENTITYBASE_MCP_TOKEN` set to a valid MCP-audience token. The command serves MCP over standard input and output; it also requires MCP to be enabled in the loaded configuration.
