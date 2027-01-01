# Admin console

The admin console is a web page for administrators. It shows entity definitions and their versions, records that do not match the current definition, and webhook deliveries that failed or are waiting. When you allow it, it can also [edit and publish definitions](#edit-definitions). To change anything else, use the [admin API](api.md) or the CLI.

The console is served under `/ui/` on the **admin listener**. It is off by default, and it uses the same tokens, roles and tenant limits as the admin API.

## Requirements

- A binary that includes the console: a published one, one built with `task build`, or the container image. `go build` and `go install` alone produce a binary without it, and that binary refuses to start when `ui.enabled` is true.
- An OpenID Connect identity provider, unless authentication is disabled for local use.
- A page address that is HTTPS or loopback. Browsers do not offer the functions needed to sign in on other plain HTTP addresses.

## Set up the identity provider

Register a client for the console with these settings:

| Setting | Value |
|---|---|
| Client type | Public, without a client secret |
| Flow | Authorization code with PKCE (S256) |
| Redirect URI | The exact console address, including the final slash, for example `http://127.0.0.1:8081/ui/` |
| CORS | The token endpoint must accept requests from the console origin, for example `http://127.0.0.1:8081` |

`localhost` and `127.0.0.1` are different addresses: register the one you open in the browser, or both.

The provider must issue two tokens:

- **Access token:** a JWT that Entitybase accepts. It needs the issuer in `auth.issuer`, the audience in `auth.audience`, the subject claim and the roles claim, with the role in `auth.admin_role`. When tenant scoping is on, it also needs the tenant claim. An opaque access token does not work.
- **ID token:** its `iss` must equal `auth.issuer`, and its `aud` must contain the client ID of the console.

Roles in the ID token or in the user info endpoint are not enough: Entitybase reads only the access token.

## Turn it on

```yaml
ui:
  enabled: true
  client_id: entitybase-admin-ui
  authorization_url: https://identity.example.com/authorize
  token_url: https://identity.example.com/oauth/token
  scopes: [openid, profile]
  audience_parameter: audience
```

- `authorization_url` and `token_url` are the endpoints published by your provider. They must use HTTPS, except on loopback.
- `scopes` must include `openid`. Add the scopes your provider needs to put the roles in the access token.
- `audience_parameter` is the name of the login parameter that carries `auth.audience`: `audience` or `resource`. Set it to an empty string when your provider assigns the audience on its own.

The matching environment variables are listed in [configuration.md](configuration.md).

Restart the server and open `/ui/` on the admin listener. For a setup that already works, see the [Compose environment](../deploy/compose/README.md).

`/ui/config.json` is public, because the page needs it before sign-in. It contains the issuer, the client ID, the two addresses, the scopes and the audience. Do not put secrets in these values, including in the query string of the addresses.

## Open it from another computer

Keep the admin listener private. There are two ways to reach the console remotely:

- **SSH tunnel:** forward the port and keep a loopback address in the browser. The redirect URI does not change.

  ```sh
  ssh -L 8081:127.0.0.1:8081 server.example.com
  ```

- **Private TLS proxy:** publish the admin listener on an internal network only. Register the HTTPS address of the proxy as redirect URI and CORS origin. Keep the `/ui/` and `/_admin/` paths unchanged on the same origin.

### Behind a proxy that asks people to sign in

The proxy can also ask for its own sign-in before it lets anyone reach the console, for example with the forward authentication of Authelia. The console sends the session cookie of the proxy with every request to its own address, so both checks work together:

- **The proxy** decides who can reach the console.
- **Entitybase** still requires its own access token for every admin request. It ignores cookies: a request with only a cookie receives `401`.

Protect the whole address with the proxy, with `/ui/` and `/_admin/` on the same origin. The proxy must pass the `Authorization` header to Entitybase unchanged.

When the session of the proxy expires, the console cannot load data. Reload the page to sign in again.

An admin listener bound to loopback accepts only loopback names in the `Host` header and answers `421` to any other. A proxy on the same machine must therefore send a loopback `Host`, such as `127.0.0.1:8081`.

## Edit definitions

Editing is off by default. Turn it on with:

```yaml
ui:
  enabled: true
  writes: true
```

The commands appear only to those who may publish: every administrator, or only the global admin role when tenant scoping is on (see [configuration.md](configuration.md#admin-roles)). `ui.writes` only shows or hides the commands. It does not change what a token can do through the admin API.

Open an entity and choose **Edit**, or choose **New entity** in the list. The editor has three views of the same definition:

- **Fields** manages fields, relations, default values, indexes, unique values and text search with forms. Settings that the forms do not cover stay as they are and are listed with a link to the JSON.
- **JSON** edits the whole definition, including rules, tests, webhooks, files and trash. The other two views open only when the JSON is valid.
- **Review** shows the changes from the published version, checks them and publishes.

### Rename or delete a field

Renaming a field in the **Fields** view also renames it in relations, default values, indexes, unique values and text search. Deleting it removes the entries that use it, after asking. Rules, tests and webhooks are never changed for you: the editor lists the places that name a missing field, including the rules of other entities.

Renaming or deleting changes the definition, not the records. Existing records keep their value under the old name, and the new field is missing from them until somebody updates them. The check reports this only when the new field is required or the schema has `"additionalProperties": false`.

### Check and publish

**Check** asks the server to try the definition on the existing records, without publishing. It reads every record of the entity and can block writes for a moment, so be careful with large entities. **Publish** appears only after a check of exactly the text on the page.

Publishing a new version stops reads and writes of **all** entities until it ends. With few records this is not noticeable; with many it can take several seconds. See [Effect on running requests](api.md#effect-on-running-requests).

| Result of the check | What you can do |
|---|---|
| No problems | Publish. |
| Invalid definition, or failed rule tests | Correct the definition. |
| Records with the same value where it must be unique | Correct the records first. |
| Records that do not match the definition | Correct the records, or type the entity name to publish anyway. The records stay as they are and are marked as invalid. |

With tenant scoping, the check covers every tenant but shows only the records of yours; problems of other tenants appear as a number.

If somebody else publishes the same entity while you work, your publication is refused and your draft stays intact. The console shows the differences from their version, and you decide whether to replace it. If the answer to a publication is lost, the console reads what is published before it lets you try again.

### Drafts

Unpublished changes are saved as you type in the session storage of the browser tab, and are offered again after a reload or a new sign-in, only to the same user. Closing the tab or signing out deletes them. A draft can contain the same information as a definition, such as rules and webhook addresses, and it is not encrypted.

## Permissions

The entity page has a **Permissions** section below the definition. It shows the rules of the current version. It has three parts: a table of who is allowed, a test of access for groups, and, when you may publish, a way to change the rules.

### Who is allowed

The table has a row for each operation: Read, Create, Update, Delete, Restore and Reveal. Restore appears only for an entity with trash. Reveal appears only for an entity with secret fields. Each row says one of these:

- **Nobody:** no one may do it.
- **Everybody without signing in:** the rule is `"public"`. With tenant scoping, a public rule never allows access, and the access test refuses it.
- **Group names:** members of one of the listed groups may do it.
- **Special rule:** any other rule. The console shows the rule text. It never rewrites such a rule. Use the [JSON editor](#edit-definitions) to change it.

Restore follows the Delete rule when the definition has no restore rule. The console marks a group name that no rule uses, because it may be misspelled.

### Test access

Add one or more groups, then choose **Test access**. For each operation, the result is **Allowed**, **Refused**, or **Depends on** the record, the user or the tenant. Update, delete, restore and reveal also need permission to read, so their result includes the read rule. A depends result means that the answer needs one of these, which the test does not have.

### Edit permissions

The edit controls appear only when [`ui.writes`](configuration.md) is on and your account may publish. For each operation, choose **Nobody**, **Everybody** or **Groups**. Reveal has no Everybody choice. A group rule allows any of its groups, and it can hold up to 30 groups.

**Save draft and review** turns your choices into a draft of the definition, and opens the draft in **Review**. Nothing is published until you publish it there. The save stops with a message in two cases:

- The entity has a new version since the page was loaded. Reload the page.
- An unpublished draft of this entity already exists. Open that draft first.

Rules that are not simple group rules keep their text. Choices for other operations stay as they are.

If you keep your definitions in files, make the same change in the files. `entitybase apply` publishes each file as a new version. A file that is older than the console version replaces the change at the next apply. See [Publish a definition](definitions.md#publish-a-definition).

## Sign-in and security

- The access token stays in the memory of the page. Reloading the page signs in again through the provider and returns to the same place, usually without asking anything while the provider session is active. A new tab shows the **Sign in** button.
- Tokens are not renewed. When the token expires, the console asks to sign in again.
- **Sign out** removes the token and the loaded data from every open tab of the console, and the next sign-in asks the provider for the credentials again. It does not end the session at the identity provider: on a shared computer, sign out there too.
- If the server refuses a request because the admin role is missing, the console removes the loaded data and shows "Access denied".
- The files of the console are public to anyone who reaches the admin listener. Data is not: every request to `/_admin/v1/` needs a valid admin token.
- The licenses of the packages in the page are at `/ui/licenses.txt`, linked from the overview.
- A content security policy limits the page to its own files and to the origin of `token_url`.

With `auth.disabled: true` the console opens without sign-in and shows a notice. This works only on loopback.

## Limits

- The console can change only definitions. Use the API to correct a record, retry a delivery, or disable an entity.
- With tenant scoping, invalid records and deliveries are limited to the tenant in the token. Definitions are shared by all tenants.
- The deliveries page shows at most 200 items for each status, starting from the oldest.
- Lists do not update on their own.

## Troubleshooting

| Problem | Likely cause |
|---|---|
| The server reports that the admin UI is not included in the binary | The binary was built without `task build`. |
| The provider rejects the redirect URI | The registered address differs from the one in the browser, often in the final slash or in `localhost` instead of `127.0.0.1`. |
| Sign-in fails after returning from the provider | The token endpoint does not allow the console origin, or the ID token has a different issuer or client ID. |
| "Access denied" appears after signing in | The access token has no admin role, or no tenant claim when tenants are on. |
| The **Edit** command does not appear | `ui.writes` is off, or tenant scoping is on and the account has no global admin role. |
| "Session expired" appears right after signing in | Entitybase rejects the access token: check that it is a JWT, and check its issuer, audience and signing key. |
| `421 Misdirected Request` | The proxy sends its public name to a listener bound to loopback. |
