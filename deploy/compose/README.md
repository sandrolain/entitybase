# Docker Compose example

This Compose setup is for local development. The credentials in this directory are public and must not be used in production.

1. Copy `.env.example` to `.env`.
2. From the repository root, run `task compose:up`. This generates keys and a certificate under `deploy/compose/.secrets/` (not tracked by Git) and starts the services.

Caddy provides HTTPS on `*.eb.localhost:8443`. Browsers and `curl` resolve these names without changes to `/etc/hosts`.

| Service | Address |
|---|---|
| Example SPA | `https://app.eb.localhost:8443` |
| Entitybase data API | `https://api.eb.localhost:8443` or `http://127.0.0.1:8080` |
| Entitybase admin API | `http://127.0.0.1:8081` (not routed through Caddy) |
| Entitybase admin console | `http://127.0.0.1:8081/ui/` |
| Content dashboard | `http://127.0.0.1:8080/app/` |
| Authelia | `https://auth.eb.localhost:8443` |
| OpenObserve | `http://127.0.0.1:5080` |

Entitybase uses Authelia as its issuer and reads signing keys from Authelia's JWKS endpoint. Caddy routes the browser-facing API and identity provider traffic. Both Entitybase host ports and the OpenObserve port are bound to loopback.

## Development certificate

The certificate is self-signed. To trust it in the macOS login keychain, run this once from the repository root:

```sh
security add-trusted-cert -r trustRoot -p ssl -k ~/Library/Keychains/login.keychain-db deploy/compose/.secrets/tls.crt
```

It is valid for `*.eb.localhost` only. If the certificate is regenerated, trust the new certificate again. Remove the trust entry with:

```sh
security remove-trusted-cert deploy/compose/.secrets/tls.crt
```

## Users and tokens

The configured users are `anna` (member of the `admin` group) and `luca` (member of the `editors` group). Their development password is `Dev-Passw0rd!local`. After three wrong passwords Authelia blocks the user for five minutes and refuses the right password too, with the same message.

Get a user token by completing the browser login:

```sh
task compose:token
```

The `reminders` service uses the OAuth client credentials flow:

```sh
curl --cacert deploy/compose/.secrets/tls.crt \
  -u reminders:dev-reminders-secret-not-for-production \
  --data grant_type=client_credentials \
  --data audience=entitybase \
  --data scope=entitybase \
  https://auth.eb.localhost:8443/api/oidc/token
```

Service tokens do not contain groups. In entity rules, identify this service with `$auth.sub = "reminders"`.

Run these commands from the repository root. To publish definitions, set `ENTITYBASE_TOKEN` to Anna's token and run `entitybase apply`. Stop the services with `task compose:down`.

## Admin console

Open `http://127.0.0.1:8081/ui/` and sign in as `anna` to browse entities, or to edit and publish their definitions. `luca` can sign in at Authelia, but the console reports that access is denied. Trust the development certificate described above so the console can reach Authelia over HTTPS. For other identity providers, see the [admin console guide](../../docs/ui.md).

## Content dashboard

Open `http://127.0.0.1:8080/app/` and sign in as `anna` or `luca`. Each one sees only the entities and the actions that the rules allow. See the [content dashboard guide](../../docs/dashboard.md).

## SPA login

The example page in [`spa/`](spa/app.js) is a public client named `entitybase-spa`. It uses Authorization Code with PKCE S256, refreshes the access token, and calls the data API.

1. Set `ENTITYBASE_TOKEN` to Anna's token and publish the example note entity:

   ```sh
   curl -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
     -H 'Content-Type: application/json' \
     --data @deploy/compose/spa/note.json \
     http://127.0.0.1:8081/_admin/v1/entities
   ```

2. Open `https://app.eb.localhost:8443`, choose **Sign in**, log in, and accept the consent request.
3. Use the page controls to create and list notes, or refresh the token.

For a local SPA, the configured CORS origin and identity-provider redirect also allow `http://localhost:5173` and `http://localhost:5173/callback`.

The page is an example. In a real application, handle errors and token expiry and keep access and refresh tokens only as long as needed. `sessionStorage` is limited to the browser tab but remains readable by JavaScript. Prefer a backend-for-frontend with `HttpOnly`, `Secure`, `SameSite` cookies and CSRF protection. If the SPA must hold a refresh token, keep it in memory when practical; `localStorage` or encryption keys accessible to the same SPA do not protect it from XSS. To revoke a refresh token, send it to `/api/oidc/revocation` with `client_id=entitybase-spa`.
