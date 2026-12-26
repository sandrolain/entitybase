# Admin console

The admin console is a read-only web page for administrators. It shows entity definitions and their versions, records that do not match the current definition, and webhook deliveries that failed or are waiting. To change anything, use the [admin API](api.md) or the CLI.

The console is served under `/ui/` on the **admin listener**. It is off by default, and it uses the same tokens, roles and tenant limits as the admin API.

## Requirements

- A binary that includes the console: one built with `task build`, or the container image. `go build` and `go install` alone produce a binary without it, and that binary refuses to start when `ui.enabled` is true.
- An OpenID Connect identity provider, unless authentication is disabled for local use.
- A page address that is HTTPS or loopback. Browsers do not offer the functions needed to sign in on other plain HTTP addresses.

## Set up the identity provider

Register a client for the console with these settings:

| Setting | Value |
|---|---|
| Client type | Public, without a client secret |
| Flow | Authorization code with PKCE (S256) |
| Redirect URI | The exact console address, including the final slash, for example `http://127.0.0.1:8081/ui/` |
| CORS | The token endpoint must accept requests from the console origin, for example `http://127.0.0.1:8081` |

`localhost` and `127.0.0.1` are different addresses: register the one you open in the browser, or both.

The provider must issue two tokens:

- **Access token:** a JWT that Entitybase accepts. It needs the issuer in `auth.issuer`, the audience in `auth.audience`, the subject claim and the roles claim, with the role in `auth.admin_role`. When tenant scoping is on, it also needs the tenant claim. An opaque access token does not work.
- **ID token:** its `iss` must equal `auth.issuer`, and its `aud` must contain the client ID of the console.

Roles in the ID token or in the user info endpoint are not enough: Entitybase reads only the access token.

## Turn it on

```yaml
ui:
  enabled: true
  client_id: entitybase-admin-ui
  authorization_url: https://identity.example.com/authorize
  token_url: https://identity.example.com/oauth/token
  scopes: [openid, profile]
  audience_parameter: audience
```

- `authorization_url` and `token_url` are the endpoints published by your provider. They must use HTTPS, except on loopback.
- `scopes` must include `openid`. Add the scopes your provider needs to put the roles in the access token.
- `audience_parameter` is the name of the login parameter that carries `auth.audience`: `audience` or `resource`. Set it to an empty string when your provider assigns the audience on its own.

The matching environment variables are listed in [configuration.md](configuration.md).

Restart the server and open `/ui/` on the admin listener. For a setup that already works, see the [Compose environment](../deploy/compose/README.md).

`/ui/config.json` is public, because the page needs it before sign-in. It contains the issuer, the client ID, the two addresses, the scopes and the audience. Do not put secrets in these values, including in the query string of the addresses.

## Open it from another computer

Keep the admin listener private. There are two ways to reach the console remotely:

- **SSH tunnel:** forward the port and keep a loopback address in the browser. The redirect URI does not change.

  ```sh
  ssh -L 8081:127.0.0.1:8081 server.example.com
  ```

- **Private TLS proxy:** publish the admin listener on an internal network only. Register the HTTPS address of the proxy as redirect URI and CORS origin. Keep the `/ui/` and `/_admin/` paths unchanged on the same origin.

An admin listener bound to loopback accepts only loopback names in the `Host` header and answers `421` to any other. A proxy on the same machine must therefore send a loopback `Host`, such as `127.0.0.1:8081`.

## Sign-in and security

- The access token stays in the memory of the page. Reloading the page or opening another tab signs in again, usually without asking for the password while the provider session is active.
- Tokens are not renewed. When the token expires, the console asks to sign in again.
- **Sign out** removes the token and the loaded data from every open tab of the console, and the next sign-in asks the provider for the credentials again. It does not end the session at the identity provider: on a shared computer, sign out there too.
- If the server refuses a request because the admin role is missing, the console removes the loaded data and shows "Access denied".
- The files of the console are public to anyone who reaches the admin listener. Data is not: every request to `/_admin/v1/` needs a valid admin token.
- The licenses of the packages in the page are at `/ui/licenses.txt`, linked from the overview.
- A content security policy limits the page to its own files and to the origin of `token_url`.

With `auth.disabled: true` the console opens without sign-in and shows a notice. This works only on loopback.

## Limits

- The console cannot change data. Use the API to retry a delivery or publish a definition.
- With tenant scoping, invalid records and deliveries are limited to the tenant in the token. Definitions are shared by all tenants.
- The deliveries page shows at most 200 items for each status, starting from the oldest.
- Lists do not update on their own.

## Troubleshooting

| Problem | Likely cause |
|---|---|
| The server reports that the admin UI is not included in the binary | The binary was built without `task build`. |
| The provider rejects the redirect URI | The registered address differs from the one in the browser, often in the final slash or in `localhost` instead of `127.0.0.1`. |
| Sign-in fails after returning from the provider | The token endpoint does not allow the console origin, or the ID token has a different issuer or client ID. |
| "Access denied" appears after signing in | The access token has no admin role, or no tenant claim when tenants are on. |
| "Session expired" appears right after signing in | Entitybase rejects the access token: check that it is a JWT, and check its issuer, audience and signing key. |
| `421 Misdirected Request` | The proxy sends its public name to a listener bound to loopback. |
