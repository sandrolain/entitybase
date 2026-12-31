# Secret fields

A secret field holds a value such as an API token or a password. By default, Entitybase encrypts the value on the server. A field can also use [client mode](#secrets-encrypted-by-the-client), where the writer encrypts the value for its readers, so the server cannot read it. Records, lists, search, expanded relations, sync, webhooks, MCP, logs and the audit log never contain the value. A caller gets it only with a separate `reveal` request, and only when the access rules allow it.

## Define a secret field

Declare secret fields in the `secrets` object of the definition. Each key is a field name. `maxSize` sets the largest allowed value, such as `16KB`; the default and the largest allowed size are both `64KB`. A secret field name must not appear in `schema`, `relations` or `files`. A field in client mode also takes `mode` and `recovery`; see [Secrets encrypted by the client](#secrets-encrypted-by-the-client).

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
- Publishing a definition with server-mode fields needs the server key. See [Server key](#server-key). Client-mode fields do not need it.
- With [trash](definitions.md#top-level-keys) enabled, the values of a trashed record come back when it is restored, and they are deleted for good when it is purged.

## Set and read a value with curl

The examples in this part are for server-mode fields. Set client-mode values with the `entitybase secrets` commands; see [Secrets encrypted by the client](#secrets-encrypted-by-the-client).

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

The table describes server mode. For client mode, see [Secrets encrypted by the client](#secrets-encrypted-by-the-client).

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
- Changing a field from server mode to client mode keeps its stored values in server mode. [Validation](api.md#admin-routes) lists them in `secret_modes`. Convert them with `entitybase secrets seal`, as shown in [Secrets encrypted by the client](#secrets-encrypted-by-the-client).

## Secrets encrypted by the client

In client mode, the person who writes a value encrypts it on their own computer, for the public keys of the readers. The server stores the sealed value. It has no key that opens it. Use client mode when the server, or its key file, must not be able to read the values.

Declare such a field with `"mode": "client"` and a `recovery` key. The walk-through below shows the full definition.

### Server mode or client mode

| | Server mode (default) | Client mode |
|---|---|---|
| Who encrypts the value | The server, with its key file | The writer, on their own computer |
| Who can read the value | Callers with the `reveal` rule, through the API | Only readers, with their own keys. A caller with `reveal` gets the sealed value, but cannot open it. |
| If the server is stolen with its key file | Every value can be read | The values stay sealed |
| If the key file is lost | The values cannot be recovered | Not affected. The readers keep their keys. |
| Server key file needed | Yes | No |
| `recovery` key | Not allowed | Required |
| How the value is set | The API, or `entitybase secrets set` | `entitybase secrets set` with `--recipients` and `--sign-key` |

### How client mode protects a value

- The writer encrypts the value once, with a random key. It seals that key for each reader with HPKE, using ML-KEM-768 and X25519 together. This post-quantum hybrid stays secure while either algorithm is secure. HPKE with ML-KEM is still a standards draft, so its details may change.
- The writer signs the sealed value with an Ed25519 key. A reader accepts a value only when the signer is listed in the reader's writers file.
- Every value includes the recovery key. If every reader loses their key, the recovery key still opens the value.
- A value has at most 20 recipients. The recovery key counts as one of them.
- The sealed value is bound to its tenant, entity, record ID, field and record name. A reader's command refuses a value that was moved to another record, or that was sealed for another name.

### Keys

- Each reader has an **identity**: a key file with secret keys. Keep it private. Never send it to the server or to other people.
- A reader shares the public part of the identity with the writers. Writers use it to seal values for that reader.
- A writer has a **signing key**. Its public part goes into the readers' writers file.
- Each public key has a fingerprint: `hpke:` or `ed25519:`, followed by 32 hexadecimal digits. Before you trust a new public key, compare its fingerprint with its owner, through another channel such as a phone call.
- Keep the identity of the recovery key offline, away from the server and the backups.

### Walk-through

The steps use placeholder names: `alice` is a reader, `writer.key` belongs to a writer, and `github-token` is a record.

1. Create the keys. Each reader creates an identity, and each writer creates a signing key:

   ```bash
   entitybase secrets keygen --client alice.key
   entitybase secrets keygen --sign writer.key
   ```

2. Exchange public keys. Each reader runs `public-key` on their identity and sends the result to the writer. The command prints the public key on the first line and its fingerprint on the second. The writer collects the first lines in two files, one key per line. `readers.pub` holds the public keys of all readers, and `writers.pub` holds the public signing keys of all writers:

   ```bash
   entitybase secrets public-key alice.key
   ```

   ```text
   readers.pub
   <public key line of alice>
   <public key line of bob>

   writers.pub
   <public key line of writer>
   ```

3. Compare the fingerprints of every new key with its owner, as described in [Keys](#keys).

4. Create the recovery key, and keep its identity offline. Put the fingerprint of its public key, which starts with `hpke:`, in the definition. Add the public key of the recovery key to `readers.pub`:

   ```bash
   entitybase secrets keygen --client recovery.key
   ```

5. Define the field. The `readers` array names the subjects that the rules allow. It is separate from the keys: a reader also needs a key in `readers.pub` to open the value.

   ```json
   {
     "name": "service_secrets",
     "schema": {
       "type": "object",
       "required": ["name"],
       "properties": {
         "name": { "type": "string", "minLength": 1 },
         "readers": { "type": "array", "items": { "type": "string" } }
       }
     },
     "indexes": ["name"],
     "unique": [["name"]],
     "secrets": {
       "value": {
         "mode": "client",
         "recovery": "hpke:<32 hexadecimal digits>",
         "maxSize": "16KB"
       }
     },
     "rules": {
       "read": "readers contains $auth.sub",
       "create": "readers contains $auth.sub",
       "update": "readers contains $auth.sub",
       "reveal": "readers contains $auth.sub"
     }
   }
   ```

   Publish it with `entitybase apply -f service_secrets.json`.

6. Create the record, with its name and its readers:

   ```bash
   curl -X PUT "$API/service_secrets/01980000-0000-7000-8000-000000000060" \
     -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
     -H 'Content-Type: application/json' \
     -d '{"name":"github-token","readers":["deployer"]}'
   ```

7. Set the value. The writer runs the command, pastes the value, and presses Control-D, as in [Use values in a program](#use-values-in-a-program):

   ```bash
   entitybase secrets set github-token --entity service_secrets --field value \
     --recipients readers.pub --sign-key writer.key
   ```

   `--recipients` lists every reader key, the recovery key included. `--sign-key` signs the sealed value. If the entity is divided by tenant, add `--tenant` with the tenant of the record to every command. The commands refuse a record of a tenant that you did not name.

8. Start a service. A reader runs `exec` with their identity. The command opens the value, and it refuses a value that a signer outside `writers.pub` has signed:

   ```bash
   entitybase secrets exec --identity alice.key --writers writers.pub \
     --entity service_secrets --field value --env GITHUB_TOKEN=github-token \
     -- docker compose -f compose.yaml up -d
   ```

   The token for the data API comes from `ENTITYBASE_TOKEN`, or from client credentials, as for server mode.

9. Add a reader. A current reader runs `recipients` with the new list. The list names every reader who keeps access, the recovery key included. The value itself does not change:

   ```bash
   entitybase secrets recipients github-token --entity service_secrets --field value \
     --identity alice.key --writers writers.pub --recipients readers-new.pub
   ```

10. Remove a reader. Run the same command with `--sign-key` and a list without that reader. Then change the token at its provider, and store the new value with `set`. The removed reader may have kept the old value.

    ```bash
    entitybase secrets recipients github-token --entity service_secrets --field value \
      --identity alice.key --writers writers.pub \
      --recipients readers-without-bob.pub --sign-key writer.key
    ```

11. Convert old values. Values that are still stored in server mode after a change of mode can be converted with `seal`. Give one or more record names:

    ```bash
    entitybase secrets seal github-token --entity service_secrets --field value \
      --recipients readers.pub --sign-key writer.key
    ```

12. Test the recovery key. Bring the recovery key onto a trusted computer, and run:

    ```bash
    entitybase secrets recover-test github-token --entity service_secrets --field value \
      --identity recovery.key --writers writers.pub
    ```

    The command checks that the recovery key opens the value. It prints no value. Keep the recovery key offline again afterwards. Run this test after each change of readers, and from time to time on all your records. The list of readers is not signed, so this test is how you notice a recovery key that was removed or replaced.

### Use the commands safely

- **Always pass the client-mode options.** With `--recipients` and `--sign-key`, `set` never sends a readable value. Without them it follows what the server says about the field, so a dishonest server could ask for a plain value. The same applies to `exec` with `--identity` and `--writers`. Put the full commands in a script, so that nobody forgets an option.
- **Take the writers and readers files from people, not from the server.** They are what protects you if the server is dishonest.

### Change the recovery key

Do it in this order, so that no value is left without a working recovery key:

1. Create the new key and add its public key to your readers file. Keep the old recovery key in the file.
2. Run `secrets recipients` on each record with that file.
3. Publish the definition with the fingerprint of the new key in `recovery`.
4. Run `secrets recipients` again without the old key, with `--sign-key`.
5. Run `secrets recover-test` with the new key.

If stored values lack the new key, `validate` lists them in `secret_recovery`, and publishing answers `409`. `force` publishes anyway: those values stay readable by their readers, but the new recovery key cannot open them.

### Limits

- **A sealed value has a size limit.** A request to set a value can be at most 512 KiB.
- **A removed reader may have kept the old value.** Change the token at its provider after you remove a reader.
- **Old copies stay.** Backups keep the sealed values that they had. Change the value at its provider when it may have leaked.
- **Some facts are not secret.** Record names, sizes, dates and the fingerprints of readers and writers are visible to anyone who can read the database or a backup. The record name is also stored in clear in the sealed value.
- **The server cannot check which record a value belongs to.** It checks the form of the value, its size and the recovery key. The readers' commands check the binding, and refuse a value that was moved.
- **A rename breaks the value.** The record name is part of the protection. After you rename a record, set its secret again.
- **Lost keys lose the value.** If every reader key and the recovery key are lost, nobody can open the value.
- **Rotating the server key does not touch client values.** `secrets rewrap` skips them.
- **The dashboard shows only their state.** It shows whether a value is set, and which keys can open it. It can remove a value, but it cannot show or set one. Use the `entitybase secrets` commands for that.
- **`reveal` still matters.** A caller with `reveal` can fetch the sealed value. Give `reveal` only to the services and people who need it.

## Docker Compose

The [Docker Compose example](../examples/docker-secrets/README.md) starts a container with a token from a secret field. Entitybase passes the token to Compose only when the stack starts.
