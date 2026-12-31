# Access rules

Rules live in an entity's `rules` object. They decide whether an identity can read, create, update, delete, restore, or reveal records. An omitted or `null` rule denies the operation. The string `"public"` allows the operation for anonymous callers; public rules are not allowed when tenant claims are configured.

## Grammar

```text
rule       = and { "||" and }
and        = term { "&&" term }
term       = "(" rule ")" | comparison
comparison = operand ("=" | "!=" | "<" | "<=" | ">" | ">=" | "contains") operand
operand    = field | related_field | "$old." field
           | "$auth.sub" | "$auth.tenant" | "$auth.roles"
           | string | number | true | false | null
related_field = relation "." field
```

Strings use JSON double-quoted string escapes. There are no functions or unary negation. A comparison must include a record field, except `$auth.roles contains "role"`, and `$auth.sub` or `$auth.tenant` compared with a string using `=` or `!=`. `contains` takes an array field or `$auth.roles` on the left. `$old.field` is available only in `update` rules. Rules are limited to 2048 bytes, 10 parenthesis levels, and 30 comparisons; numbers with absolute value at least 2^63 are rejected.

## Semantics

- Different JSON types are not equal. `1` and `1.0` are equal. A missing field has value `null`.
- If the identity has no `sub` or `tenant`, comparisons against that claim are false, including `!=`.
- An update rule must pass for both the stored record and the proposed record. Use `$old.field` to compare with the prior value.
- Updating or deleting a record also requires read access. An unreadable record is reported as not found; a readable but unauthorized operation is forbidden.
- Admin access to the data API follows the same record rules.
- With a tenant claim configured, callers must be authenticated and records are visible only within their tenant.

## Users and services

`$auth.sub` is the authenticated subject. `$auth.roles` is the configured list of role claims. A user token may include roles; an Authelia `client_credentials` token has no groups, so match the service subject directly when needed:

```json
"read": "owner = $auth.sub || members contains $auth.sub || $auth.sub = \"reminders\""
```

## Identity defaults

Use `defaults` to fill server-controlled fields from the authenticated identity. The client cannot provide these fields. They must be declared in the schema, so reserved names such as `tenant_id` are not available:

```json
"defaults": {
  "owner": "$auth.sub",
  "organization": "$auth.tenant"
}
```

## Related fields

Rules can read a field from a related record through a declared `one` relation. Each operand can follow one relation hop:

```json
"read": "project_id.owner_id = $auth.sub || project_id.members contains $auth.sub"
```

The related record must exist, match the reference ID, and belong to the same tenant as the record being checked. A missing, invalid, or cross-tenant reference makes the comparison false, even for `!=` or `= null`. Reading a related field in a rule does not require separate read permission on the related record. The related field must exist and retain a compatible type while used by a rule.

## Trash

`restore` authorizes listing, restoring, and permanently deleting trash groups. If `restore` is omitted, `delete` is used. Setting it to `null` hides the group's trash entries and denies those operations. The rule is evaluated on the deleted root record with the current definition. Tenant filtering also applies. The `read` rule controls whether a restored root record is included in the response.

## Reveal

The `reveal` rule decides who can read the values of [secret fields](secrets.md). The caller also needs `read`. An omitted rule denies reveal, and `"public"` is refused. An entity can have a `reveal` rule only when it declares secret fields.

```json
"reveal": "owner = $auth.sub"
```

## Rule tests

The [examples](../examples/README.md) contain complete definitions with tests.

Each test specifies an identity (`as`), a record, and expected operation results. Use `as: null` for an anonymous caller; otherwise provide `sub` and optional `roles` and `tenant`. For `create`, `record` is the input the client would send; for other operations it is the existing record. For update tests, `changes` is the proposed change. `record_tenant` can set a different tenant for the record. `related` supplies related records for one-hop checks; keys must be declared `one` relations. Related fixtures are temporary and do not create database records.

```json
"tests": [
  {
    "name": "another user cannot read the record",
    "as": { "sub": "luca" },
    "record": { "owner": "anna" },
    "expect": { "read": false, "delete": false }
  },
  {
    "name": "project member can read a task",
    "as": { "sub": "anna", "tenant": "t1" },
    "record": { "project_id": "p1" },
    "related": { "project_id": { "members": ["anna"] } },
    "expect": { "read": true }
  }
]
```

Tests run on every publication. Any failing expectation rejects the definition, even when using `force=true`.

## Common examples

Owner only:

```json
"read": "owner = $auth.sub",
"update": "owner = $auth.sub",
"delete": "owner = $auth.sub"
```

Owner or member:

```json
"read": "owner = $auth.sub || members contains $auth.sub"
```

Keep a field unchanged on update:

```json
"update": "owner = $auth.sub && owner = $old.owner"
```

Allow anonymous reads but require ownership for writes:

```json
"read": "public",
"create": "owner = $auth.sub",
"update": "owner = $auth.sub",
"delete": "owner = $auth.sub"
```
