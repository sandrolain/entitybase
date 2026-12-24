# Compose

Solo sviluppo locale: tutte le credenziali di questa cartella sono pubbliche.

1. Copia `.env.example` in `.env`.
2. `task compose:up` (genera chiavi e certificato in `.secrets/`, non versionati, e avvia i servizi).

Un gateway Caddy espone tutto in HTTPS su `*.eb.localhost`. Chrome, Firefox e `curl` risolvono questi nomi da soli: non serve modificare `/etc/hosts`.

| Servizio | Indirizzo |
|---|---|
| SPA di prova | `https://app.eb.localhost:8443` |
| Entitybase (dati) | `https://api.eb.localhost:8443`, oppure `http://127.0.0.1:8080` |
| Entitybase (admin) | `http://127.0.0.1:8081` (non passa dal gateway) |
| Authelia | `https://auth.eb.localhost:8443` |
| OpenObserve | `http://127.0.0.1:5080` |

## Certificato

Il certificato è autofirmato. Perché il browser lo accetti, su macOS rendilo attendibile una volta (dalla radice del progetto):

```bash
security add-trusted-cert -r trustRoot -p ssl -k ~/Library/Keychains/login.keychain-db deploy/compose/.secrets/tls.crt
```

Vale solo per `*.eb.localhost` e non può firmare altri certificati. Per rimuoverlo usa `security remove-trusted-cert deploy/compose/.secrets/tls.crt`. Se rigeneri il certificato, ripeti l'operazione.

Utenti: `anna` (gruppo `admin`) e `luca`, password `Dev-Passw0rd!local`.

## Token

Utente, con login dal browser:

```bash
task compose:token
```

Servizio dei promemoria (`client_credentials`):

```bash
curl --cacert .secrets/tls.crt -u reminders:dev-reminders-secret-not-for-production --data grant_type=client_credentials --data audience=entitybase --data scope=entitybase https://auth.eb.localhost:8443/api/oidc/token
```

Il token di un servizio non contiene gruppi: nelle regole va indicato con `$auth.sub = "reminders"`.

Per applicare definizioni esporta `ENTITYBASE_TOKEN` con il token di `anna` e usa `entitybase apply`.

Ferma i servizi con `task compose:down`.

## Login da una SPA

La pagina in [`spa/`](spa/app.js) esegue Authorization Code + PKCE S256 con il client pubblico `entitybase-spa`, rinnova il token e chiama l'API dati.

1. Applica l'entità di prova, con `ENTITYBASE_TOKEN` impostato al token di `anna`:

```bash
curl -H "Authorization: Bearer $ENTITYBASE_TOKEN" -H 'Content-Type: application/json' --data @deploy/compose/spa/note.json http://127.0.0.1:8081/_admin/v1/entities
```

2. Apri `https://app.eb.localhost:8443`, premi «Accedi», entra e accetta il consenso.
3. Usa i pulsanti per creare ed elencare le note e per rinnovare il token.

Per una SPA tua in sviluppo sono ammessi anche l'origine `http://localhost:5173` e il redirect `http://localhost:5173/callback`.

La pagina è illustrativa: gestire errori e scadenza, e conservare access e refresh token solo per la durata necessaria. `sessionStorage` limita la persistenza alla scheda ma resta leggibile da JavaScript: per applicazioni reali preferire un backend BFF con cookie `HttpOnly`, `Secure`, `SameSite` e protezione CSRF. Se la SPA deve mantenere direttamente il refresh token, usare memoria quando basta; evitare `localStorage` e cifrature con chiavi accessibili alla stessa SPA, perché non proteggono da XSS. Per logout/revoca si può inviare il refresh token all'endpoint `/api/oidc/revocation` con `client_id=entitybase-spa`.
