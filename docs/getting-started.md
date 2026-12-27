# Getting started

Two ways to start: a quick trial without users, to see how entities and records work, and a complete local environment with sign-in and access rules.

## Try it in five minutes

You need Go, in the version of [`.tool-versions`](../.tool-versions), and a clone of the repository. Run the commands from its root.

Start the server without authentication and keep it running:

```bash
ENTITYBASE_AUTH_DISABLED=true ENTITYBASE_DATA_DIR=./data/examples go run ./cmd/entitybase serve
```

In a second terminal, publish the `notes` entity from the [examples](../examples/notes/README.md):

```bash
go run ./cmd/entitybase apply -f examples/notes/entities
```

Create a note and list what is stored:

```bash
curl -X POST http://127.0.0.1:8080/api/v1/entities/notes \
  -H 'Content-Type: application/json' \
  -d '{"title":"Hello"}'
curl http://127.0.0.1:8080/api/v1/entities/notes
```

A note without a title is refused, and the answer says why:

```bash
curl -X POST http://127.0.0.1:8080/api/v1/entities/notes \
  -H 'Content-Type: application/json' \
  -d '{"body":"No title"}'
```

Edit `examples/notes/entities/notes.json`, for example by adding a property to the schema, and publish again: the server checks the existing records and creates a new version.

### What is different without authentication

- Access rules are not applied to requests: every caller sees and changes every record.
- There is no user. Fields filled from the identity, such as `owner`, stay empty, so a definition that lists them in `required` accepts no records. The Compose definitions do; the [examples](../examples/README.md) do not.
- Both listeners must use loopback addresses.

Use this mode only for local tests.

### Connect an agent

The same server can offer the data to an AI agent through MCP. Follow [Try it locally](mcp.md#try-it-locally): it takes one more setting and one command.

### Add the admin console

The console is a web page included by `task build`, which also needs [Task](https://taskfile.dev/) and [Bun](https://bun.com/). With [mise](https://mise.jdx.dev), `mise install` installs every tool in the right version. Stop the server and run:

```bash
task build
ENTITYBASE_AUTH_DISABLED=true ENTITYBASE_DATA_DIR=./data/examples ENTITYBASE_UI_ENABLED=true ENTITYBASE_UI_WRITES=true bin/entitybase serve
```

Open `http://127.0.0.1:8081/ui/` to browse the entity and edit its definition.

## Run it with users and access rules

This part uses Docker Compose with Authelia as Identity Provider. Its credentials are public and for local development only.

Install Docker with Compose, Go, and [Task](https://taskfile.dev/). Stop the trial server first, because both use ports 8080 and 8081. Run the commands below from the repository root. Set up Compose's local environment file:

```bash
cp deploy/compose/.env.example deploy/compose/.env
```

### Start and trust the development certificate

Start the services:

```bash
task compose:up
```

Compose serves the browser endpoints over HTTPS using a self-signed certificate. On macOS, trust it in your login keychain:

```bash
security add-trusted-cert -r trustRoot -p ssl -k ~/Library/Keychains/login.keychain-db deploy/compose/.secrets/tls.crt
```

If the certificate is regenerated, trust the new certificate again. When you no longer need it, remove the trust entry with:

```bash
security remove-trusted-cert deploy/compose/.secrets/tls.crt
```

On other systems, open `https://auth.eb.localhost:8443` in your browser and accept the warning about this certificate. The `curl` commands below name the certificate explicitly, so they need no change.

Local Authelia users are `anna` (in the `admin` group) and `luca`; both use password `Dev-Passw0rd!local`.

### Get a token and publish the example entities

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

### Create and list a project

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

The `projects` definition restricts reads and writes to the owner or members. Get another token as `luca` and list again: the project is not there. See [api.md](api.md) for request options and responses.

### Open the admin console

Open `http://127.0.0.1:8081/ui/` and sign in as `anna`. Here you can browse the entities, and edit and publish their definitions; see the [admin console guide](ui.md).

### Stop the services

Stop the Compose services when finished. The data stays in a Docker volume:

```bash
task compose:down
```

## Use your own identity provider

The smallest configuration names the issuer, the audience, the keys, and the role of the administrators. Save it as `entitybase.yaml`, with the values of your provider:

```yaml
auth:
  issuer: https://identity.example.com
  audience: entitybase
  jwks_url: https://identity.example.com/.well-known/jwks.json
  claims:
    roles: roles
  admin_role: entitybase-admin
```

Then start the server built by `task build`:

```bash
bin/entitybase serve --config entitybase.yaml
```

`claims.roles` is the claim that lists the roles in the access token, for example `groups` or `realm_access.roles`. If you use tenant claims, configure a global admin role as well. See [configuration.md](configuration.md) for the supported settings and [rules.md](rules.md) for using subjects, roles, and tenant claims in access rules.
