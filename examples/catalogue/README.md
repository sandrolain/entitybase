# Catalogue

A public list of products in categories. Anyone can read it; only editors change it. Products refer to their category, so a category that products still use cannot be deleted.

The file `catalogue.jsonl` holds three categories and six products, and a product can come before its category in the file. The import does not depend on the order: records that others refer to are created first.

[Start a server](../README.md#start-a-server) first. The commands send `ENTITYBASE_TOKEN` when it is set. Add `--server` when the server is not at `http://127.0.0.1:8080`.

Publish both definitions as one change:

```bash
./entitybase apply -f examples/catalogue/entities
```

Check the file. The check writes nothing, but it reads the format, the duplicate IDs and the data against the schema:

```bash
./entitybase records import examples/catalogue/catalogue.jsonl --check
```

Import the records:

```bash
./entitybase records import examples/catalogue/catalogue.jsonl
```

Run the import again. The records are recognised by their IDs, so nothing is created twice.

List the products with their category, without a token:

```bash
curl -G 'http://127.0.0.1:8080/api/v1/entities/products' \
  --data-urlencode 'sort=name' \
  --data-urlencode 'expand=category_id'
```

With Compose, a user in the `editors` group, such as `luca`, can import and change the records. Visitors without a token can only read them.

Next: [Import and export](../../docs/import-export.md) for the file format and all the flags.
