# Examples

Each directory holds entity definitions ready to publish and a short guide with commands to copy. Start with `notes`.

| Example | Shows |
|---|---|
| [notes](notes/README.md) | A private entity: schema, rules, identity defaults, filters, conditional updates. |
| [team-tasks](team-tasks/README.md) | Relations, rules that read a related record, expansion, cascading delete. |
| [documents](documents/README.md) | File attachments, text search, trash and restore. |
| [reminders](reminders/README.md) | A scheduled webhook and a receiver that verifies its signature. |
| [docker-secrets](docker-secrets/README.md) | Secret fields, and a token passed to a Docker Compose service when it starts. |
| [multi-tenant](multi-tenant/README.md) | Data separated by organization, roles, unique values per tenant. |
| [catalogue](catalogue/README.md) | Importing records from a file, a relation between two entities, and a public read rule. |

## Start a server

**Without authentication**, to try an example quickly. [Download Entitybase](../docs/getting-started.md#download), which includes these examples; run it from the extracted directory and keep it running:

```bash
ENTITYBASE_AUTH_DISABLED=true ENTITYBASE_DATA_DIR=./data/examples ./entitybase serve
```

In this mode access rules are not applied to requests and there is no user, so fields filled from the identity, such as `owner`, stay empty. The rule tests inside the definitions still run when you publish.

**With users and rules**, start the [Compose environment](../docs/getting-started.md#run-it-with-users-and-access-rules) and set `ENTITYBASE_TOKEN` to a token.

## Run the commands

Open a second terminal in the same directory. The commands in the guides work in both setups:

```bash
export API=http://127.0.0.1:8080/api/v1/entities
```

They send `ENTITYBASE_TOKEN`; a server without authentication ignores it. Records are created with `PUT` and a fixed ID, so repeating a command is safe.

If you work from the source code, run `task build` and write `bin/entitybase` instead of `./entitybase`.

To let an AI agent use the same data, see [Connect an agent](../docs/mcp.md).

The examples are independent, but `team-tasks` uses entity names that also exist in the Compose definitions. Publishing it there creates a new version of those entities.
