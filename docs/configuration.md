# Configuration

Entitybase reads an optional YAML file, then applies `ENTITYBASE_*` environment variables over it. Environment variables take precedence. Unknown YAML fields are rejected.

Run the server with `entitybase serve --config entitybase.yaml`. Without a config file, the defaults below apply. Authentication is enabled by default, so set the required issuer, audience, admin role, and one JWKS source before starting.

## YAML example

```yaml
data_address: 127.0.0.1:8080
admin_address: 127.0.0.1:8081
data_dir: ./data
busy_timeout: 5s
synchronous: NORMAL
read_pool_size: 4
shutdown_timeout: 10s
max_body_size: 10485760

files:
  max_size: 104857600
  min_free: 1073741824

sync:
  tombstone_retention: 720h

auth:
  disabled: false
  issuer: https://identity.example.com
  audience: entitybase
  jwks_url: https://identity.example.com/.well-known/jwks.json
  # jwks_file: ./jwks.json # use instead of jwks_url
  algorithms: [RS256, ES256, EdDSA]
  clock_skew: 30s
  refresh_interval: 15m
  max_stale: 1h
  claims:
    subject: sub
    roles: roles
    tenant: tenant_id
  admin_role: entitybase-admin
  global_admin_role: entitybase-global-admin

cors:
  allowed_origins:
    - https://app.example.com

rate_limit:
  disabled: false
  requests_per_second: 20
  burst: 40

telemetry:
  otlp_endpoint: collector.example.com:4317
  insecure: false
  headers:
    Authorization: Bearer replace-me

mcp:
  enabled: false
  audience: entitybase-mcp
  writes: false
  # resource_url: https://api.example.com/mcp # enables OAuth discovery
  scopes: [openid, offline_access]

ui:
  enabled: false
  writes: false
  client_id: entitybase-admin-ui
  authorization_url: https://identity.example.com/authorize
  token_url: https://identity.example.com/oauth/token
  scopes: [openid]
  audience_parameter: audience

dashboard:
  enabled: false
  client_id: entitybase-dashboard
  authorization_url: https://identity.example.com/authorize
  token_url: https://identity.example.com/oauth/token
  scopes: [openid]
  audience_parameter: audience

secrets:
  # key_file: ./secrets.keys # keys that encrypt secret fields; see Secret keys
```

Remove `telemetry.otlp_endpoint` or leave it empty to disable telemetry export. `auth.jwks_url` and `auth.jwks_file` are mutually exclusive. A JWKS URL must use HTTPS, except an HTTP URL on loopback. `auth.algorithms` accepts RS256/384/512, PS256/384/512, ES256/384/512, and EdDSA. Clock skew must be between zero and two minutes.

## Environment variables

These are the program defaults, before values from a YAML file or environment overrides. “Empty” means an empty string or unset. Variables with an empty default may be required when authentication, MCP, the admin console, or the dashboard is enabled.

| Variable | Default | Purpose |
|---|---:|---|
| `ENTITYBASE_DATA_ADDRESS` | `127.0.0.1:8080` | Data listener address. |
| `ENTITYBASE_ADMIN_ADDRESS` | `127.0.0.1:8081` | Admin listener address. |
| `ENTITYBASE_DATA_DIR` | `./data` | Database and file storage directory. |
| `ENTITYBASE_BUSY_TIMEOUT` | `5s` | SQLite busy timeout. |
| `ENTITYBASE_SYNCHRONOUS` | `NORMAL` | SQLite synchronous mode: `NORMAL` or `FULL`. |
| `ENTITYBASE_READ_POOL_SIZE` | `4` | SQLite read connection pool size. |
| `ENTITYBASE_SHUTDOWN_TIMEOUT` | `10s` | Graceful shutdown timeout. |
| `ENTITYBASE_MAX_BODY_SIZE` | `10485760` | Maximum request body size, in bytes. |
| `ENTITYBASE_FILES_MAX_SIZE` | `104857600` | Maximum size of one uploaded file, in bytes. |
| `ENTITYBASE_FILES_MIN_FREE` | `1073741824` | Minimum free space on the file volume, in bytes; `0` disables the check. |
| `ENTITYBASE_SYNC_TOMBSTONE_RETENTION` | `720h` | Sync tombstone retention (30 days). |
| `ENTITYBASE_AUTH_DISABLED` | `false` | Disable authentication. Both listeners must then bind to loopback. |
| `ENTITYBASE_AUTH_ISSUER` | empty | Required JWT issuer when authentication is enabled. |
| `ENTITYBASE_AUTH_AUDIENCE` | empty | Required REST JWT audience when authentication is enabled. |
| `ENTITYBASE_AUTH_JWKS_URL` | empty | Remote JWKS URL; use this or `AUTH_JWKS_FILE`. |
| `ENTITYBASE_AUTH_JWKS_FILE` | empty | Local JWKS file; use this or `AUTH_JWKS_URL`. |
| `ENTITYBASE_AUTH_ALGORITHMS` | `RS256,ES256,EdDSA` | Comma-separated accepted JWT signing algorithms. |
| `ENTITYBASE_AUTH_CLOCK_SKEW` | `30s` | Allowed clock difference for token validation. |
| `ENTITYBASE_AUTH_REFRESH_INTERVAL` | `15m` | JWKS refresh interval. |
| `ENTITYBASE_AUTH_MAX_STALE` | `1h` | Maximum age of cached JWKS keys when refresh is unavailable. |
| `ENTITYBASE_AUTH_CLAIMS_SUBJECT` | `sub` | Dot-separated JWT claim path for the subject. |
| `ENTITYBASE_AUTH_CLAIMS_ROLES` | `roles` | Dot-separated JWT claim path for roles. |
| `ENTITYBASE_AUTH_CLAIMS_TENANT` | empty | Dot-separated tenant claim path; empty disables tenant scoping. |
| `ENTITYBASE_AUTH_ADMIN_ROLE` | empty | Required admin role when authentication is enabled. |
| `ENTITYBASE_AUTH_GLOBAL_ADMIN_ROLE` | empty | Additional role required to validate and publish definitions, and to enable or disable entities, when tenant scoping is enabled. |
| `ENTITYBASE_CORS_ALLOWED_ORIGINS` | empty | Comma-separated allowed browser origins. |
| `ENTITYBASE_RATE_LIMIT_DISABLED` | `false` | Disable request rate limiting. |
| `ENTITYBASE_RATE_LIMIT_REQUESTS_PER_SECOND` | `20` | Average requests per second per authenticated subject. |
| `ENTITYBASE_RATE_LIMIT_BURST` | `40` | Per-subject burst capacity. |
| `ENTITYBASE_TELEMETRY_OTLP_ENDPOINT` | empty | OTLP gRPC collector endpoint; empty disables export. |
| `ENTITYBASE_TELEMETRY_INSECURE` | `false` | Use an insecure connection to the OTLP collector. |
| `ENTITYBASE_TELEMETRY_HEADERS` | empty | Comma-separated OTLP headers in `name=value` form. |
| `ENTITYBASE_MCP_ENABLED` | `false` | Enable MCP over the data listener. |
| `ENTITYBASE_MCP_AUDIENCE` | empty | MCP token audience; must differ from the REST audience when MCP is enabled. |
| `ENTITYBASE_MCP_WRITES` | `false` | Register MCP create, update, and delete tools. |
| `ENTITYBASE_MCP_RESOURCE_URL` | empty | Public HTTPS URL of the MCP endpoint, ending in `/mcp`, for OAuth discovery. Empty turns discovery off. Plain HTTP is allowed only on loopback. No query or fragment. |
| `ENTITYBASE_MCP_SCOPES` | `openid,offline_access` | Comma-separated scopes named in the OAuth discovery documents. Used only when MCP and authentication are enabled. |
| `ENTITYBASE_UI_ENABLED` | `false` | Serve the [admin console](ui.md) under `/ui/` on the admin listener. |
| `ENTITYBASE_UI_WRITES` | `false` | Show the commands that edit definitions to callers who may publish them. It does not restrict the admin API. |
| `ENTITYBASE_UI_CLIENT_ID` | empty | OIDC client ID of the console; required when the console and authentication are enabled. |
| `ENTITYBASE_UI_AUTHORIZATION_URL` | empty | Authorization endpoint of the identity provider; required like the client ID. |
| `ENTITYBASE_UI_TOKEN_URL` | empty | Token endpoint of the identity provider; required like the client ID. |
| `ENTITYBASE_UI_SCOPES` | `openid` | Comma-separated scopes requested at sign-in; must include `openid`. |
| `ENTITYBASE_UI_AUDIENCE_PARAMETER` | `audience` | Login parameter that carries the audience: `audience`, `resource`, or empty to omit it. |
| `ENTITYBASE_DASHBOARD_ENABLED` | `false` | Serve the [content dashboard](dashboard.md) under `/app/` on the data listener. |
| `ENTITYBASE_DASHBOARD_CLIENT_ID` | empty | OIDC client ID of the dashboard; required when the dashboard and authentication are enabled. |
| `ENTITYBASE_DASHBOARD_AUTHORIZATION_URL` | empty | Authorization endpoint of the identity provider; required like the client ID. |
| `ENTITYBASE_DASHBOARD_TOKEN_URL` | empty | Token endpoint of the identity provider; required like the client ID. |
| `ENTITYBASE_DASHBOARD_SCOPES` | `openid` | Comma-separated scopes requested at sign-in; must include `openid`. |
| `ENTITYBASE_DASHBOARD_AUDIENCE_PARAMETER` | `audience` | Login parameter that carries the audience: `audience`, `resource`, or empty to omit it. |
| `ENTITYBASE_SECRETS_KEY_FILE` | empty | File with the keys that encrypt secret fields. Empty means secrets are not configured. See [Secret keys](#secret-keys). |

Duration values use Go duration syntax, such as `5s`, `15m`, or `720h`. Byte counts are integers. Boolean values use Go boolean syntax. CORS origins are comma-separated and must be exact `http://` or `https://` origins without paths, query strings, or fragments; wildcard and `null` are rejected.

## Authentication and claims

Entitybase verifies JWTs against the configured issuer and audience and keys from either a remote JWKS URL or a local JWKS file. The default accepted algorithms are `RS256`, `ES256`, and `EdDSA`. The JWKS cache refreshes every 15 minutes by default and can use cached keys for up to one hour when refresh fails. With a local JWKS file, sending `SIGHUP` reloads the keys.

`auth.claims.subject` and `auth.claims.roles` are required claim paths. Paths may be nested with dots, for example `realm_access.roles`. The role claim can be a string or a list of strings. The subject identifies the authenticated user and is available to rules as `$auth.sub`; roles are available as `$auth.roles`.

When `auth.claims.tenant` is set, its claim value scopes tenant-owned records and definitions. The tenant value is available to rules as `$auth.tenant`. If no tenant claim path is configured, tenant scoping is off. Choose claim paths that match the token your identity provider issues.

## Admin roles

`auth.admin_role` is required while authentication is enabled. It grants access to the admin API and, without tenant scoping, includes publishing entity definitions.

Definitions are shared by all tenants. When tenant scoping is active, validating and publishing them (including `entitybase apply`), and enabling or disabling any entity, require both the ordinary admin role and `auth.global_admin_role`. If the global role is not configured, nobody can perform these operations and the server logs a warning at startup. A global admin's token still needs a tenant claim, and record details stay limited to that tenant. The number of problems in a check covers all tenants, so somebody who may try any definition can learn from it whether other tenants have records with certain values: give the global role only to people you trust with that. Without tenant scoping, the global role does not change the behavior.

## Secret keys

`secrets.key_file` names a file with the keys that encrypt secret fields. Put one base64 key of 32 bytes on each line. The first key encrypts new values. All keys in the file can decrypt, so keep every key that older values still need. The server reads the file at startup. Without it, definitions with secret fields cannot be published.

Keep a copy of the key file away from your backups. Without the key, the secrets cannot be recovered.

The container image runs as user `65532`, which must be able to read the file that you mount. On a Linux host, `sudo chown 65532 secrets.keys` keeps mode `0600` and gives the file to that user.

## CORS and rate limits

CORS applies to the data listener. List exact browser origins under `cors.allowed_origins`; do not include a path or trailing slash. The admin listener is not wrapped in the CORS handler. CORS is not an access-control mechanism; protect both listeners with authentication and network controls.

Rate limiting is enabled by default and uses a token bucket per authenticated subject, shared by data and admin requests. Requests without a token, and those with an invalid one, count against the IP address of the connection: behind a proxy, all clients share its address. Defaults are 20 requests per second with a burst of 40. `rate_limit.disabled: true` disables it. The configuration still requires positive rate and burst values, even when limiting is disabled.

## Telemetry

With an OTLP endpoint configured, Entitybase exports traces, metrics, and structured logs over OTLP gRPC. `telemetry.insecure` controls TLS use, and `telemetry.headers` supplies collector headers. Export is disabled when the endpoint is empty. The built-in logger writes JSON to stderr in either case.
