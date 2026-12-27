# Multi-tenant

One server, several organizations, and no way for one to see the data of another. The definition says nothing about tenants: the separation comes from the server configuration, which names the token claim that holds the organization.

- [`entitybase.yaml`](entitybase.yaml) sets `auth.claims.tenant`. Every record then belongs to the tenant of the token that created it, and requests see only the records of their own tenant.
- [`customers.json`](entities/customers.json) adds roles inside the tenant: `staff` work on customers, `manager` can also delete them.
- `unique` on `email` applies within a tenant: two organizations can have the same customer.

## Try the definition

You can publish it on a [server without authentication](../README.md#start-a-server). There is no separation there, but the rule tests run, and unique values are checked:

```bash
go run ./cmd/entitybase apply -f examples/multi-tenant/entities
curl -X PUT "$API/customers/01980000-0000-7000-8000-000000000040" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"Rossi Ltd","email":"info@rossi.example"}'
```

A second customer with the same email is refused with `409`:

```bash
curl -X PUT "$API/customers/01980000-0000-7000-8000-000000000041" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"Rossi Group","email":"info@rossi.example"}'
```

Search by the beginning of the name, ignoring case:

```bash
curl -G "$API/customers" -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  --data-urlencode 'filter={"field":"name","op":"iprefix","value":"rossi"}'
```

## Use it with your provider

The tokens need the subject, the roles, and the tenant claim. Edit the addresses and the claim names in `entitybase.yaml`, then:

```bash
bin/entitybase serve --config examples/multi-tenant/entitybase.yaml
```

Definitions are shared by all tenants, so publishing needs both admin roles, and the token of the administrator needs a tenant claim too. See [admin roles](../../docs/configuration.md#admin-roles).
