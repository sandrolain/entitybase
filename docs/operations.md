# Operations

## Run the server

Run the binary with an optional YAML configuration file:

```sh
entitybase serve --config ./entitybase.yaml
```

Without `--config`, the built-in defaults apply. The process handles interrupt and termination signals and shuts down listeners within `shutdown_timeout`. Keep the data directory on persistent storage and allow only one Entitybase process to use it at a time; the process locks the directory.

## Listeners and exposure

Entitybase starts two HTTP listeners:

- The **data listener** serves the REST API, file API, and optional MCP endpoint.
- The **admin listener** serves the control API, including definition publishing and JWKS reload, and the optional [admin console](ui.md).

Both default to loopback: data on `127.0.0.1:8080`, admin on `127.0.0.1:8081`. The admin listener has its own authentication and rate limiting, but should remain private. Expose only the data listener through a trusted reverse proxy or private network, and use TLS at the proxy. Do not expose the admin listener publicly, even to reach the admin console: use a tunnel or a private TLS proxy, as described in [ui.md](ui.md#open-it-from-another-computer). If authentication is disabled, both listener addresses must be loopback; the server also checks the actual bound addresses.

The built-in `GET /healthz` probe is available on both listeners and returns `204` when the HTTP server is responding. `GET /readyz`, also on both, returns `204` when SQLite responds to a ping, or `503` when it does not. Neither needs a token.

## Run the container

The image runs `/entitybase serve` as a non-root user and stores data under `/data`. Mount persistent storage at `/data`. The container exposes ports 8080 and 8081; map or route only the data port to clients, and keep the admin port private. The Compose example binds both host mappings to `127.0.0.1` for local use.

The image is `ghcr.io/sandrolain/entitybase`, for amd64 and arm64. Name an exact version, so that an upgrade happens only when you decide: `latest` and `1.0` move to newer versions.

Example with a config file and persistent volume:

```sh
docker run --rm \
  -p 127.0.0.1:8080:8080 \
  -p 127.0.0.1:8081:8081 \
  -e ENTITYBASE_ADMIN_ADDRESS=0.0.0.0:8081 \
  -v entitybase-data:/data \
  -v "$PWD/entitybase.yaml:/config/entitybase.yaml:ro" \
  ghcr.io/sandrolain/entitybase:1.0.0 serve --config /config/entitybase.yaml
```

Inside a container, a listener on `127.0.0.1` cannot be reached from the host. The image already sets the data listener to `0.0.0.0:8080`; the example does the same for the admin listener, which you need to publish definitions, and exposes it only on the loopback address of the host. Other containers on the same Docker network can still reach it, where it requires an admin token. Configure a valid issuer, audience, JWKS source, and admin role before deployment.

The licenses of the included libraries are in `/licenses`.

## Verify a download

`SHA256SUMS` tells whether a file is complete. To also confirm that GitHub built it from this repository, use the [GitHub CLI](https://cli.github.com/) with the archive or the image:

```sh
gh attestation verify entitybase_1.0.0_linux_amd64.tar.gz --repo sandrolain/entitybase
gh attestation verify oci://ghcr.io/sandrolain/entitybase:1.0.0 --repo sandrolain/entitybase
```

## Backup and restore

Backups can run while the server is active. The database backup is a consistent SQLite snapshot. If the snapshot references file blobs, Entitybase also creates a sibling directory named by appending `.files` to the backup filename. Preserve both items together. The destination database and `.files` path must not already exist. If there are no referenced blobs, no `.files` directory is created.

### Binary

With the server running and the same config used by the server:

```sh
entitybase backup --config ./entitybase.yaml ./backup.db
```

Stop the server before restoring. Restore copies referenced blobs into the configured data directory, validates the database, and replaces the active database:

```sh
entitybase restore --config ./entitybase.yaml ./backup.db
entitybase serve --config ./entitybase.yaml
```

Restore refuses a file that is damaged, that comes from a newer version, or that contains tables, views or triggers that Entitybase does not create. The current data then stays as it is.

A restore preserves the previous database as `<data_dir>/entitybase.db.bak`. This `.bak` file is a database snapshot; it does not have a matching `.files` directory. File cleanup keeps blobs referenced by the active database and this `.bak` file. Remove the `.bak` file only when you no longer need that previous database or its referenced blobs.

### Docker Compose

From `deploy/compose`, run backup inside the container, then copy both outputs out. The following uses a local filename; choose a path that does not already exist:

```sh
docker compose exec entitybase /entitybase backup /data/backup.db
docker compose cp entitybase:/data/backup.db ./backup.db
docker compose cp entitybase:/data/backup.db.files ./backup.db.files
```

Skip the `.files` copy if Entitybase did not create that directory. To restore, stop Entitybase, copy the backup into the mounted data volume, restore, then start the service:

```sh
docker compose stop entitybase
docker compose cp ./backup.db entitybase:/data/restore.db
docker compose cp ./backup.db.files entitybase:/data/restore.db.files
docker compose run --rm entitybase restore /data/restore.db
docker compose start entitybase
```

Skip the `.files` copy if it does not exist. The backup output is created with restrictive permissions (`0600` file and `0700` directories), while the container runs as a non-root user. If the copied files are inaccessible to that user, make a readable working copy before `docker compose cp` (for example, `chmod 644` on the database and `chmod -R a+rX` on the `.files` tree). The restore source must be readable by the container.

If backup is interrupted after the file directory is published but before the database snapshot is published, only the `.files` directory may remain at the destination. Remove or move that incomplete output before retrying. Do not treat it as a valid backup.

To move the records that one caller can read to another server, or to edit them as a file, use [export and import](import-export.md) instead. Export does not include files, secrets, the trash or the definitions, so it does not replace a backup.

## Secret keys

Secret values are encrypted with the keys in the file named by `secrets.key_file`. Back up that file separately from the database. A backup holds only encrypted secret values, so a restored backup can be read only with the keys that its values use. Keep those key lines until you no longer need the backup.

The server does not start when the key file is invalid. To change the key, see [Rotate the key](secrets.md#rotate-the-key); for the other key rules, see [Server key](secrets.md#server-key).

## Upgrades

1. Read the [changelog](../CHANGELOG.md) for the versions between yours and the new one.
2. Create a [backup](#backup-and-restore), together with its `.files` directory if there is one.
3. Stop the server, replace the binary, and start it again.

Entitybase migrates the database when it opens the data directory. A backup taken by an older version is migrated when you restore it.

**Migrations only go forward.** An older version refuses to open a database that a newer one has migrated. To go back, restore the backup taken before the upgrade with the older binary; records written after that backup are lost.

## Versions and compatibility

Versions are numbered `MAJOR.MINOR.PATCH`. From 1.0.0, upgrading to a later version with the same major number keeps these working:

| Area | What stays compatible |
|---|---|
| REST and admin API | Existing paths, parameters, response fields and status codes. New optional ones may appear, so clients must ignore fields they do not know. |
| Definitions | A published definition keeps its meaning. |
| MCP | Tool names and their existing arguments. Descriptions may change. |
| Webhooks | Existing payload fields, headers and the signature. |
| Configuration | Existing keys, environment variables and commands. Defaults may change only in a minor version, and the changelog says so. |
| Data | A later version opens the data and the backups of an earlier one. |

These are not covered: the layout of the database and of the data directory, log messages, the text of errors, the look of the console, and the Go packages, which are all internal.

A security fix may break one of these promises when there is no other way. The changelog then says what to do.

## Metrics

When OTLP export is configured, Entitybase exports these metrics:

| Metric | Type and attributes |
|---|---|
| `entitybase.query.duration` | Histogram in seconds; `entity`, `search`. |
| `entitybase.auth.jwks.unknown_kid_refresh` | Counter; `result` (`ok` or `error`). |
| `entitybase.access.denied` | Counter; `entity`, `operation`, `status` (401, 403, or 404). |
| `entitybase.registry.swap.duration` | Histogram in seconds. |
| `entitybase.webhook.deliveries` | Counter; `entity`, `result` (`success`, `retry`, or `failed`). |
| `entitybase.webhook.pending` | Gauge of deliveries waiting for delivery. |

The 404 access-denied count includes missing records, which are intentionally indistinguishable from records hidden by access rules. The pending webhook gauge is refreshed at most once per minute.

## Audit

Audit entries are stored in the Entitybase database. They record access denials and applicable data or admin actions with actor, method, path, status, and time; request bodies are not included. Audit writes are asynchronous. Access-denial events are capped at 1,000 per minute and can be dropped if the in-memory queue is full; dropped counts are logged. Other accepted audit events are treated as critical and drained during shutdown, subject to the shutdown timeout. The code does not expose a public audit query endpoint, so preserve the database for audit retention.

## Limits and known limitations

- Request bodies are limited by `max_body_size` (10 MiB by default). File uploads have a separate per-file limit (`files.max_size`, 100 MiB by default) and a free-space check (`files.min_free`, 1 GiB by default).
- Rate limiting is per authenticated subject, or per connection IP address for requests without a valid token, with defaults of 20 requests per second and burst 40. It is in-memory and local to one process.
- Large indexed arrays can make queries slow. Rules that use `contains` can also be slow.
- An interrupted backup can leave only the `.files` directory; remove or move it before retrying.
- Only one server process may use a data directory at a time.
