# Getting started

This guide starts Entitybase with Docker Compose, Authelia, and a protected example entity. The Compose credentials are for local development only.

## Prerequisites

Install Docker with Compose, Go, and [Task](https://taskfile.dev/). Run the commands below from the repository root. Set up Compose's local environment file:

```bash
cp deploy/compose/.env.example deploy/compose/.env
```

## Start and trust the development certificate

Start the services:

```bash
task compose:up
```

Compose serves the browser endpoints over HTTPS using a self-signed certificate. On macOS, trust it in your login keychain:

```bash
security add-trusted-cert -r trustRoot -p ssl -k ~/Library/Keychains/login.keychain-db deploy/compose/.secrets/tls.crt
```

Remove that trust entry with:

```bash
security remove-trusted-cert deploy/compose/.secrets/tls.crt
```

If the certificate is regenerated, trust the new certificate again. Local Authelia users are `anna` (in the `admin` group) and `luca`; both use password `Dev-Passw0rd!local`.

## Get a token and publish the example entities

Run the token task and follow its browser login flow as `anna`:

```bash
task compose:token
```

Export the printed access token, then publish the bundled `projects`, `tasks`, and `reminders` definitions:

```bash
export ENTITYBASE_TOKEN='paste-token-here'
task compose:entities
```

The data API is at `https://api.eb.localhost:8443`. The admin API used by `task compose:entities` is at `http://127.0.0.1:8081`.

## Create and list a project

The published `projects` entity sets `owner_id` from the authenticated subject. Create a project with the data API:

```bash
curl --cacert deploy/compose/.secrets/tls.crt \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"name":"First project","members":[],"status":"active"}' \
  https://api.eb.localhost:8443/api/v1/entities/projects
```

List the projects visible to `anna`:

```bash
curl --cacert deploy/compose/.secrets/tls.crt \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  https://api.eb.localhost:8443/api/v1/entities/projects
```

The `projects` definition restricts reads and writes to the owner or members. See [api.md](api.md) for request options and responses.

Stop the Compose services when finished:

```bash
task compose:down
```

## Use your own identity provider

Configure Entitybase with your provider's issuer, audience, and JWKS endpoint, and map the provider's role claim if needed. Configure an admin role for definition publishing and, if you use tenant claims, a global admin role as well. See [configuration.md](configuration.md) for the supported settings and [rules.md](rules.md) for using subjects, roles, and tenant claims in access rules.

## Run a local trial without authentication

For a local, loopback-only trial, set `ENTITYBASE_AUTH_DISABLED=true` when running the server:

```bash
ENTITYBASE_AUTH_DISABLED=true task run
```

Authentication-disabled mode requires both data and admin listeners to use loopback addresses. Use it only for local testing. See [configuration.md](configuration.md) for listener settings and constraints.
