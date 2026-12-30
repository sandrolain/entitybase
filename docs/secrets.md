# Secret fields

A secret field holds a value such as an API token or a password. Entitybase encrypts the value on the server. Records, lists, search, expanded relations, sync, webhooks, MCP, logs and the audit log never contain the value. A caller gets it only with a separate `reveal` request, and only when the access rules allow it.

## Define a secret field

Declare secret fields in the `secrets` object of the definition. Each key is a field name. `maxSize` sets the largest allowed value, such as `16KB`; the default and the largest allowed size are both `64KB`. A secret field name must not appear in `schema`, `relations` or `files`.

This definition keeps a personal list of secrets. Members can read the record, and only the owner can reveal the value:

```json
{
  "name": "personal_secrets",
  "schema": {
    "type": "object",
    "required": ["name"],
    "properties": {
      "name": { "type": "string", "minLength": 1 },
      "owner": { "type": "string", "readOnly": true },
      "members": { "type": "array", "items": { "type": "string" } }
    }
  },
  "defaults": { "owner": "$auth.sub" },
  "indexes": ["name"],
  "secrets": { "value": { "maxSize": "16KB" } },
  "rules": {
    "read": "owner = $auth.sub || members contains $auth.sub",
    "create": "owner = $auth.sub",
    "update": "owner = $auth.sub",
    "delete": "owner = $auth.sub",
    "reveal": "owner = $auth.sub"
  }
}
```

For values that a service or a team reads, list the subjects in a `readers` array and allow `reveal` to them. The [Docker Compose example](../examples/docker-secrets/README.md) uses this design.

Keep in mind:

- A definition with secret fields needs a `reveal` rule. Without it nobody can reveal the values. The value `"public"` is refused.
- A rule test cannot send a secret value in `record` or `changes`. A test can expect `reveal`.
- Publishing needs the server key. See [Server key](#server-key).
- With [trash](definitions.md#top-level-keys) enabled, the values of a trashed record come back when it is restored, and they are deleted for good when it is purged.

## Set and read a value with curl

Set `API` and `ENTITYBASE_TOKEN` as described in [Run the commands](../examples/README.md#run-the-commands). Create a record first, with a fixed ID:

```bash
curl -X PUT "$API/personal_secrets/01980000-0000-7000-8000-000000000050" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"email-api"}'
```

Set the value. This example uses a placeholder. For a real value, use the [command line](#use-values-in-a-program), which keeps the value out of your shell history:

```bash
curl -X PUT "$API/personal_secrets/01980000-0000-7000-8000-000000000050/secrets/value" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"value":"example-value"}'
```

The answer is `204` with a new `ETag`. List the secret fields of the record. The answer shows whether each field is set, and never its value:

```bash
curl "$API/personal_secrets/01980000-0000-7000-8000-000000000050/secrets" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN"
```

```json
{ "items": [{ "field": "value", "set": true, "updated_at": "2026-12-30T10:00:00Z" }] }
```

Reveal the value:

```bash
curl -X POST "$API/personal_secrets/01980000-0000-7000-8000-000000000050/secrets/value/reveal" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN"
```

The answer is `{"value":"example-value"}`, sent with `Cache-Control: no-store`. To reveal several values in one request, send up to 50 items to `POST $API/personal_secrets/secrets/reveal`, each with an `id` and a `field`. The answer repeats each item and adds its `value`. The request succeeds only if every item can be revealed.

Delete a value with `DELETE` on the same path as the `PUT`. The answer is `204` with a new `ETag`, or `404` when the value is not set. All routes are listed in the [HTTP API](api.md#secret-fields).

## Use values in a program

The `entitybase secrets` command sets values and runs programs with them. It finds the record by its name, so declare the name field in both `indexes` and `unique`. With a tenant claim, the name is unique within the tenant.

`entitybase secrets set <name>` reads the value from standard input. It removes one final newline, so an `Enter` at the end of what you type is not part of the value. Use `--keep-newline` to keep it. Values are limited to 64 KiB.

```bash
entitybase secrets set email-api --entity personal_secrets --field value
```

`entitybase secrets exec` reads the values and runs a command with them in its environment:

```bash
entitybase secrets exec --entity personal_secrets --field value \
  --env API_TOKEN=email-api -- ./send-report
```

Each `--env VARIABLE=name` sets one variable from the value of the record with that name. The command starts only if every value is returned. The variable `ENTITYBASE_TOKEN` is removed from the environment of the command.

The command gets its token from `ENTITYBASE_TOKEN`, or from client credentials with `--token-url`, `--client-id`, `--client-secret-file`, and optionally `--audience` and `--scope`. Use `--name-field` when the name is not in a field called `name`. `--server` sets the data API address and defaults to `http://127.0.0.1:8080`.

Each reveal writes an audit entry. Reveal values when a service starts, not for each request. While the command runs, the values in its environment can be read by the same user and by root on the host.

## Who can read

| Action | Needs | Denied with |
|---|---|---|
| List secret fields | `read` | `404` when the record is hidden |
| Set or replace a value | `read` and `update` | `403` without `update` |
| Delete a value | `read` and `update` | `403` without `update` |
| Reveal a value (`reveal` routes and `exec`) | `read` and `reveal` | `403` when the record is readable but `reveal` is denied |

Someone with `update` but without `reveal` can replace a value without reading it. This suits a person who rotates a token but must not read it.

## What is protected

| Risk | Protected | Details |
|---|---|---|
| A stolen database or backup, without the server key | Yes | Values are encrypted with AES-256-GCM. |
| A user without `reveal` | Yes | Such a user can still list the fields and replace a value if `update` allows it. |
| A value copied to another record in the database | Yes | The copy does not decrypt for the other record. |
| Someone who controls the server or reads the key file | No | They can decrypt every value. |
| An administrator who can publish rules | No | They can grant `reveal`. The change stays in the audit log. |
| An older encrypted value of the same field put back in the database | No | Restoring it makes the old secret readable again. |
| A reader who copied the value | No | After you revoke access, change the value at its provider too. |
| Someone who can edit the fields used by the `reveal` rule, such as `readers` | No | Editing those fields grants access. |
| The length of the value | No | The encrypted size shows the length. |
| Authentication disabled (`auth.disabled`) | No | Every local caller can reveal. Use this only for local trials; see [configuration](configuration.md). |

## Server key

Set `secrets.key_file` or `ENTITYBASE_SECRETS_KEY_FILE` to the key file. See [Secret keys](configuration.md#secret-keys) for the settings. Create the file once:

```bash
entitybase secrets keygen ./secrets.keys
```

The file gets mode `0600`. The command refuses to overwrite an existing file.

- The first key in the file encrypts new values. Every key in the file can decrypt.
- The server does not start if the key file is invalid.
- Publishing a definition with secret fields fails with `422` when no key is loaded.
- If a key for stored values is missing, the server logs a warning at startup. Those values return `503`. Other values work.
- Without the key, the values cannot be recovered. Keep a copy of the key file away from your backups.

### Rotate the key

1. Create a new key file with `entitybase secrets keygen new.keys`. Put its line at the top of your key file, above the old line. Keep the old line.
2. Restart the server. New values use the first key.
3. Stop the server and run `entitybase secrets rewrap --config entitybase.yaml`. The command fails while the server runs. It updates the stored values so that they use the first key.
4. Remove the old line only when no backup that you may restore needs it.

### Backups

A backup contains encrypted values but never the key. To restore a backup, the key file must still contain the keys that its values use. Keep the key file apart from the backups, and keep the old key lines until the backups that need them are gone.

## Change a definition

- Removing a secret field from a definition fails with `409`, and the answer gives the number of stored values. With `force`, the values are deleted for good.
- Declaring a secret field fails with `409` when records, also in the trash, already hold a plain value under that name. `force` does not help. Remove the field from the records and purge the trash first.
- Such a plain value can remain in old backups, in webhook deliveries that are still queued, and in unused space of the database file. Change the value at its provider too.
- [Validation](api.md#admin-routes) reports both cases before you publish, in `removed_secrets` and `secret_data`.

## Docker Compose

The [Docker Compose example](../examples/docker-secrets/README.md) starts a container with a token from a secret field. Entitybase passes the token to Compose only when the stack starts.
