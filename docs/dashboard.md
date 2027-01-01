# Content dashboard

The content dashboard is a web page for the people who use your data. It is served at `/app/` on the **data listener**, next to the API. It is off by default.

The dashboard is separate from the [admin console](ui.md). The admin console stays on the admin listener, for administrators. The dashboard calls the same data API as any other client. It shows only what the rules allow each person.

## Requirements

- A binary that includes the dashboard files. A binary built with `task build`, and the container image, include them. A binary built without them refuses to start when `dashboard.enabled` is true.
- An OpenID Connect identity provider, unless authentication is disabled for local use.
- A page address that is HTTPS or loopback, as for the [admin console](ui.md#requirements).

## Turn it on

```yaml
dashboard:
  enabled: true
  client_id: entitybase-dashboard
  authorization_url: https://identity.example.com/authorize
  token_url: https://identity.example.com/oauth/token
  scopes: [openid, profile]
  audience_parameter: audience
```

- `enabled` turns the dashboard on. The default is `false`.
- `client_id`, `authorization_url` and `token_url` come from your identity provider. The two addresses must use HTTPS, except on loopback.
- `scopes` must include `openid`.
- `audience_parameter` names the login parameter that carries the audience: `audience`, `resource`, or an empty string when your provider sets the audience itself.

The settings are checked when the server starts. A missing client ID or an invalid address stops the start.

The dashboard has its own `dashboard` section. It does not read the `ui` section, and it has no `writes` setting. The matching environment variables are listed in [configuration.md](configuration.md#environment-variables).

Restart the server and open `/app/` on the data listener.

## Set up the identity provider

Register a client for the dashboard. Do not reuse the client of the admin console.

| Setting | Value |
|---|---|
| Client type | Public, without a client secret |
| Flow | Authorization code with PKCE (S256) |
| Redirect URI | The page address with the final slash, for example `https://data.example.com/app/` |
| CORS | The token endpoint must accept requests from the dashboard origin, for example `https://data.example.com` |

`localhost` and `127.0.0.1` are different addresses. Register the one you open in the browser, or both.

The access token must be a JWT that the data API accepts. Its audience must be the one in `auth.audience`. The page asks for it through `audience_parameter`. Entitybase reads the subject and the roles from the access token. The rules use them.

The ID token must have an `iss` that equals `auth.issuer`, and an `aud` that contains the client ID.

The page reads its settings from `/app/config.json`. This file is public, because the page reads it before sign-in. It holds the issuer, the client ID, the two addresses, the scopes and the audience. Do not put secrets in these values.

## Sign in

- The access token stays in the memory of the page. It is not kept in browser storage or in the address.
- Reloading the page signs in again through your identity provider, then returns to the same place. While your provider session is active, this usually needs no action. If it does not work, the page shows the **Sign in** button.
- A new tab shows the **Sign in** button. It usually needs no password while your provider session is active.
- If the provider asks for consent at each sign-in, it also asks after a reload. In Authelia, `consent_mode: implicit` for this client avoids it.
- Tokens are not renewed. When the token expires, or the server rejects it, the page asks you to sign in again.
- **Sign out** removes the token from every open tab. It does not end your session at the identity provider. On a shared computer, sign out there too. The next sign-in asks for the account again, and some providers, such as Authelia, then show a consent page too.

## What people see

The dashboard shows only what the account may use.

- **Entities:** the sidebar lists each active entity that allows at least one operation to the account: read, create, update, delete, restore or reveal. An entity without any allowed operation is not listed. The sidebar shows the label of the entity, as set in [`display`](definitions.md#top-level-keys).
- **Records:** a table with the columns and the title of `display`. Related records show their title when the account may read them.
- **Search, filters and order:** search appears when the entity declares [`search`](definitions.md). Filters and order use the first field of each index, the relations and the dates, as [the API does](api.md#list-parameters). They are part of the page address, so you can save or share it.
- **Trash:** a link next to the title, for accounts that may restore records. It lists the deleted records until they expire. Each one is shown by its title when you may read it, and by its ID otherwise. **Restore** brings a record back. **Delete forever** removes it for good, after a confirmation.

## Edit a record

The form follows the schema of the entity. Each field has a control for its type: text, number, yes or no, list of choices, date, list of values, related records. Fields with a freer structure are edited as JSON. Large numbers keep all their digits. Fields marked `readOnly` cannot be changed, and an account without the update permission sees the whole record as read only.

- **Save changes** sends only what you changed. **Delete record** moves the record to the trash, when the entity has one.
- **When someone else changed the record**, your changes are merged with theirs. If both changed the same field, the page shows the two values and asks which one to keep. Nothing is overwritten without your choice.
- **Files:** upload, download and delete the files of the record. A field for one file replaces the file it has. These actions take effect at once, without **Save changes**.
- **Secrets:** set, replace or remove a value. **Show** needs the `reveal` rule, and the value disappears after a short time or when you leave the page. A field in [client mode](secrets.md#secrets-encrypted-by-the-client) shows only its readers.

## Change several records

People with the update or the delete permission can work on several records of a list at once.

- **Select** records in the list. You can select at most 100 of the records that are loaded on the page.
- **Set a field** on all the selected records. Fields with simple values, choices and single links can be set. Files, secrets, lists and nested objects cannot.
- **Delete** all the selected records. Deleting works as **Delete record** does, so the records go to the trash when the entity has one.

The change is all or nothing. If a record was changed in the meantime, or if you may not change it, nothing changes. The page names that record and keeps the selection, so you can fix the problem and try again. If the answer of the server is lost, the page says that the change may have been applied: reload the list to check.

## What it does not do

- It does not edit records in browsers older than Chrome 114, Firefox 135 or Safari 18.4, because they could change long numbers. They can still show records.
- It does not manage users or groups. Your identity provider does that. Entitybase has no user accounts.
- It does not keep draft versions of records.
- It does not show anonymous visitors only the published items. A `read` rule of `"public"` opens the whole entity to everyone, with every field. For a list of published items, use a service account with a token and a read rule such as `status = "published"`.
- It does not change definitions. Use the [admin console](ui.md) or `entitybase apply` for that.

## Security

> **Warning:** The dashboard is on the data listener. If the data listener can be reached from the Internet, the sign-in page can be reached too. Its files need no token and are not rate limited: if the listener is public, limit the requests in your reverse proxy. Every request to `/api/v1/` still needs a valid token, and the rules decide what it returns.

The admin listener is not affected. The admin console stays there, and it needs the admin role.

With `auth.disabled: true`, the dashboard opens without sign-in. Use this only on loopback, for a local trial. The server then accepts uploads only from its own page, not from other web sites.

A reverse proxy in front of the data listener can ask people to sign in with a session cookie, as [for the admin console](ui.md#behind-a-proxy-that-asks-people-to-sign-in). The dashboard sends that cookie with its requests, and the server ignores it. Such a proxy also stops the clients that send only an access token, so protect the data listener this way only when all its users are browsers.

## Troubleshooting

| Problem | Likely cause |
|---|---|
| The server reports that the dashboard is not included in the binary | The binary was built without the dashboard files. Build it with `task build`. |
| The provider rejects the redirect URI | The registered address differs from the one in the browser. Check the final slash and `localhost` or `127.0.0.1`. |
| Sign-in fails after returning from the provider | The token endpoint does not allow the dashboard origin, or the ID token has a different issuer or client ID. |
| "Session expired" appears right after signing in | The server rejects the access token. Check that it is a JWT, with the audience of `auth.audience`, and a valid signing key. |
| "The server could not be reached" appears while working | The network failed, or the session of a proxy in front of the server expired. Sign in again from another tab, then retry: what you typed stays on the page. |
| The sidebar lists no entities | No rule allows any operation to the account. |
