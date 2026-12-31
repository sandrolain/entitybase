# Docker Compose and secret fields

A service in Docker Compose reads a GitHub token from `/run/secrets/github_token`. The token is not in the Compose file, the image, or a `.env` file. Entitybase keeps it encrypted, and `entitybase secrets exec` passes it to `docker compose` only when the stack starts.

The service prints the size of the file in bytes. It never prints the value.

- [`entities/service_secrets.json`](entities/service_secrets.json): records with a name, a list of readers, and a secret `value` of up to 16KB.
- [`compose.yaml`](compose.yaml): one service that gets the token as a secret file.

Read [Secret fields](../../docs/secrets.md) first for the concepts. Run the commands from the directory of the Entitybase download, where `./entitybase` and `examples/` are.

## Prerequisites

- Docker with a recent Compose. This example was tested with Compose 5.8.1.
- A server with a key file. Create the key file once, and keep it away from the backups:

  ```bash
  ./entitybase secrets keygen secrets.keys
  ```

- The server, started with the key file and one of the two setups below.

**Without authentication**, for a local trial. Every rule is skipped, and every local caller can reveal values:

```bash
ENTITYBASE_AUTH_DISABLED=true ENTITYBASE_SECRETS_KEY_FILE=./secrets.keys ENTITYBASE_DATA_DIR=./data/examples ./entitybase serve
```

**With authentication**, start the server with your issuer, audience, and roles settings, plus `ENTITYBASE_SECRETS_KEY_FILE=./secrets.keys`. Then set `ENTITYBASE_TOKEN` to a token with these permissions:

- The `ops` role, to publish, create, and set values. Publishing uses the admin API, so it also needs the admin role.
- Your subject (`sub`) in `readers`, to reveal the value when you start the stack.

The commands below work in both setups. The examples in this guide use `deployer` as the subject, so replace it with your own subject when you use a token. The rule that matters for the stack is `reveal`: `readers contains $auth.sub`. Without authentication, no subject is checked.

Set the API address in a second terminal:

```bash
export API=http://127.0.0.1:8080/api/v1/entities
```

## 1. Publish the definition

```bash
./entitybase apply -f examples/docker-secrets/entities
```

## 2. Create the record

```bash
curl -X PUT "$API/service_secrets/01980000-0000-7000-8000-000000000040" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"github-token","readers":["deployer"]}'
```

The `readers` list names the subjects that may reveal the value. Put your own subject there when you use a token.

## 3. Set the token

```bash
./entitybase secrets set github-token --entity service_secrets --field value
```

Paste the token, press Enter, then press Control-D. The command removes the final newline, and the typed text is not written to the shell history.

The command finds the record named `github-token`, then replaces its `value`. It needs the `update` rule (`ops` role) and the `read` rule.

## 4. Start the stack

```bash
./entitybase secrets exec --entity service_secrets --field value \
  --env GITHUB_TOKEN=github-token -- docker compose -f examples/docker-secrets/compose.yaml up -d
```

The command reveals the value once, sets `GITHUB_TOKEN` for `docker compose`, and starts Compose. It starts Compose only when the value is returned. This is the step that uses the `reveal` rule.

Check that the service received the file. The log shows its size in bytes:

```bash
docker compose -f examples/docker-secrets/compose.yaml logs app
```

## 5. Replace the token

Set a new value, then recreate the container. Compose compares the configuration, not the token, so it keeps the running container unless you force a new one:

```bash
./entitybase secrets set github-token --entity service_secrets --field value
./entitybase secrets exec --entity service_secrets --field value \
  --env GITHUB_TOKEN=github-token -- docker compose -f examples/docker-secrets/compose.yaml up -d --force-recreate
```

Replacing the value here does not revoke the old token at GitHub. Revoke it there too.

## 6. Stop the stack

```bash
docker compose -f examples/docker-secrets/compose.yaml down
```

## When Entitybase is stopped

- The running container keeps the value that it received when the stack started. Restarting the container does not call Entitybase.
- `secrets exec` stops before it starts Compose when Entitybase cannot be reached or a value is missing. Starting or recreating the stack needs Entitybase.

## Security notes

- The value is in the environment of `docker compose` while it runs. The same user and root on the host can read it from there.
- Anyone who can run commands in the container can read the file. Limit access to the container and its host.
- Each reveal is written to the audit log. Start the stack when you need the value, not for each request.
- Do not copy the token into the image, the Compose file, or a `.env` file.
- The busybox image is pinned to a version. Update the tag on purpose.
- To let `exec` get its own token from the identity provider instead of `ENTITYBASE_TOKEN`, use the client credentials options. See [command line](../../docs/secrets.md#use-values-in-a-program).

## Keep the token unreadable for the server

In this example the server encrypts the token, and it can also open it. With client mode, the token is encrypted on your computer and only the readers' keys open it. The Compose file stays the same: only the definition, and the options of `secrets set` and `secrets exec`, change. See [Secrets encrypted by the client](../../docs/secrets.md#secrets-encrypted-by-the-client).

Next: [Secret fields](../../docs/secrets.md).
