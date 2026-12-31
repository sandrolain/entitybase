# Documentation

## Start here

- [Getting started](getting-started.md): a quick trial, then users and access rules.
- [Examples](../examples/README.md): notes, shared tasks, documents, reminders, and multi-tenant data.
- [Connect an agent](mcp.md): give an AI agent access to your data through MCP.
- [Content dashboard](dashboard.md): an optional web page for signed-in people, on the data listener.

## Model your data

- [Entity definitions](definitions.md): schema, indexes, relations and every other key.
- [Access rules](rules.md): who can read and write each record.
- [Secret fields](secrets.md): encrypted values, revealed only to callers with the `reveal` rule. The server or the writer can do the encryption.

## Build a client

- [HTTP API](api.md): routes, queries and errors.
- [Incremental sync](sync.md): keeping a local copy up to date.
- [Files](files.md): attachments.
- [Webhooks](webhooks.md): events and scheduled notifications.

## Run it

- [Configuration](configuration.md): settings and environment variables.
- [Admin console](ui.md): a web page for administrators, with an optional editor for definitions.
- [Operations](operations.md): deployment, backup, upgrades, compatibility, metrics and limits.
- [Import and export](import-export.md): move or edit the records that you can read, as a file, with the `entitybase records` commands.
- [Changelog](../CHANGELOG.md): what each version contains.
- [Compose environment](../deploy/compose/README.md): the local development setup.

## Contribute

- [Development](development.md): building from source, checks, and the layout of the repository.
