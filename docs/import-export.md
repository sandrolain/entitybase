# Import and export

Export and import move records between servers. They can also start a list of records from a file. Both use the `entitybase records` commands, and both follow the access rules of the server.

## Choose the right tool

- **Backup and restore** copy the whole database: every record, the trash, the secrets and the definitions, whatever the access rules. Use them to recover a server or to copy it. See [Backup and restore](operations.md#backup-and-restore).
- **Export and import** copy the records that one caller can read. Use them to move records to another server, to edit many records in a text editor, or to start a list from a file.
- **Sync** keeps a program's local copy up to date. See [Sync records to a client](sync.md).

To copy a whole server, use backup and restore, not export.

## Connect to the server

The commands take the same connection settings as the `secrets` commands. See [Use values in a program](secrets.md#use-values-in-a-program).

- `--server` sets the address of the data API. The default is `http://127.0.0.1:8080`.
- The token comes from `ENTITYBASE_TOKEN`. Instead, use client credentials with `--token-url`, `--client-id`, `--client-secret-file`, and optionally `--audience` and `--scope`.

## Export records

Name one or more entities. The command writes the records that the token can read, to a file:

```bash
export ENTITYBASE_TOKEN='paste-token-here'
entitybase records export categories products --output ./catalogue.jsonl
```

The file holds one record per line, after a first line that names the format. See [File format](#file-format).

- The file gets owner-only access. The command never overwrites an existing file, so choose a new name.
- Files, secrets, records in the trash, permissions, definitions, revisions and dates are not included.
- The command prints the number of records of each entity. It warns when files or secrets were left out, and when records do not match the current schema.
- The command keeps one entity in memory at a time.

The copy of one entity shows its records at one moment. If they change all the time, the command says that it could not get such a copy. Several entities are read one after the other. If records of different entities must match exactly, stop the writes while you export.

## File format

The file uses JSON Lines: one JSON object per line. The first line names the format:

```json
{"format":"entitybase-records","version":1}
{"entity":"categories","id":"01a2ce8b-d400-7288-bd01-50cf23b8495e","data":{"name":"Coffee"}}
```

Each record line has three parts:

- `entity` is the name of the entity.
- `id` is the record ID: a UUID version 7 in lowercase. A file written by hand can leave it out. See [Hand-written files](#hand-written-files).
- `data` holds the fields of the record, as the schema defines them.

## Import records

```bash
entitybase records import ./catalogue.jsonl
```

The command creates the records of the file. These rules apply:

- The token needs create permission on every entity in the file.
- The order of the lines does not matter. Records that others refer to are created first.
- Existing records are never updated.
- Imported records belong to the identity that imports them. Their `created_at` and revision start again.
- The fields listed in `assigned` in the [metadata of an entity](api.md#entities-metadata-and-permissions) are removed from the data, because the server sets them. The command prints which fields it removed and how many records lost them.
- Records are sent in groups of up to 100. Each group is saved in full or not at all. Groups sent before a failure stay saved.
- Repeating the same command is safe. Records that were already imported and are unchanged are recognised by their ID.
- When the server asks the client to slow down, the command waits and tries again.
- Before it writes anything, the command stops if records refer to each other in a circle. It lists the records of the circle.

Event webhooks and scheduled hooks run for imported records, as they do for any create. Before a large import, turn the hooks off or point them at a receiver that should get the records. See [Webhooks](webhooks.md).

If a record of the file was deleted on this server, importing it again is refused with `410`, because its ID cannot be used twice. While it is in the trash, restore it. Otherwise give it a new ID in the file, also where other records refer to it, or remove its line.

The import has these flags:

| Flag | Meaning |
|---|---|
| `--check` | Write nothing. Check the format, duplicate IDs, circles, permissions on the entities, and the data against the schema. |
| `--on-existing fail` or `skip` | What to do when a record with the same ID exists with different original data. `fail`, the default, stops the import. `skip` leaves the existing record as it is. |
| `--assign-ids <new file>` | Give an ID to each record that has none. See [Hand-written files](#hand-written-files). |
| `--max-size` | The largest file the command accepts. The default is 256 MiB. |

`--check` does not check the server's rules, and it does not check references to records outside the file. The import checks them. A missing required field gives only a warning, because the definition can have a default for it.

## Hand-written files

A file written by hand can leave out `id`:

```json
{"format":"entitybase-records","version":1}
{"entity":"categories","data":{"name":"Tea"}}
```

Use `--assign-ids` with a new file name. The command first writes a complete copy of the file, with IDs, to that name. Then it imports the copy:

```bash
entitybase records import ./tea.jsonl --assign-ids ./tea-with-ids.jsonl
```

When you repeat the import, use the copy. The original file still has no IDs, so each run would create new records.

## Worked example: move records to another server

This example moves the `categories` and `products` entities from an old server to a new one. The definitions are the ones in the [catalogue example](../examples/catalogue/README.md).

1. Publish the same definitions on the new server first. The import creates records of entities that must already exist there.
2. Export from the old server, with its token:

```bash
ENTITYBASE_TOKEN='token-of-the-old-server' \
  entitybase records export categories products \
  --server https://old.example.com --output ./catalogue-export.jsonl
```

3. Check the file against the new server. The check writes nothing:

```bash
ENTITYBASE_TOKEN='token-of-the-new-server' \
  entitybase records import ./catalogue-export.jsonl --check \
  --server https://new.example.com
```

4. Import the file into the new server:

```bash
ENTITYBASE_TOKEN='token-of-the-new-server' \
  entitybase records import ./catalogue-export.jsonl \
  --server https://new.example.com
```

The imported records get new creation times and revisions on the new server. Files and secrets are not part of the export. Copy them separately, or use backup and restore for the whole database.

## Errors

When an import fails, the command prints the line of the file, the entity, the ID and the reason. It never prints the content of the record. It also prints the counts of records created, already present, skipped and not sent.

Groups saved before the failure stay on the server. Fix the file and run the same command again. The records already imported are recognised, so they are not created twice.

## Troubleshooting

| Problem | Likely cause |
|---|---|
| The import stops and lists records in a circle | Records refer to each other. Remove one reference from the file and import again. Then set the reference later, with the API or the dashboard, if the schema allows it. |
| The import refuses a record with `410` | The record was deleted on this server. Restore it from the trash, or give it a new ID in the file. |
| The import refuses a record with `409` | A record with the same ID was created with different data, or another record already has a unique value. Use `--on-existing skip` to keep the records with the same ID, or correct the value. |
| A record is refused for permission | The token cannot create records of that entity. Give the token create permission, or remove those lines. |
| The export warns that records do not match the schema | The records were stored under a different definition. Run `--check` before you import them elsewhere. |
| The export warns that files or secrets were left out | The file format does not hold files or secrets. Copy them with a backup, or by hand. |
| The import refuses the file because it is too large | Raise `--max-size`, or split the file into several files. |
| The import waits for a long time | The server asked the client to slow down. The command waits and then tries again. |
