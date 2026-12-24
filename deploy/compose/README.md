# Compose

Solo sviluppo locale: tutte le credenziali di questa cartella sono pubbliche.

1. Aggiungi `127.0.0.1 auth.entitybase.test` a `/etc/hosts` (serve al login dal browser).
2. Copia `.env.example` in `.env`.
3. `task compose:up` (genera chiavi e certificato in `.secrets/`, non versionati, e avvia i servizi).

| Servizio | Indirizzo |
|---|---|
| Entitybase (dati) | `http://127.0.0.1:8080` |
| Entitybase (admin) | `http://127.0.0.1:8081` |
| Authelia | `https://auth.entitybase.test:9091` (certificato autofirmato) |
| OpenObserve | `http://127.0.0.1:5080` |

Utenti: `anna` (gruppo `admin`) e `luca`, password `Dev-Passw0rd!local`.

## Token

Utente, con login dal browser:

```bash
task compose:token
```

Servizio dei promemoria (`client_credentials`):

```bash
curl --cacert .secrets/tls.crt -u reminders:dev-reminders-secret-not-for-production --data grant_type=client_credentials --data audience=entitybase --data scope=entitybase https://auth.entitybase.test:9091/api/oidc/token
```

Il token di un servizio non contiene gruppi: nelle regole va indicato con `$auth.sub = "reminders"`.

Per applicare definizioni esporta `ENTITYBASE_TOKEN` con il token di `anna` e usa `entitybase apply`.

Ferma i servizi con `task compose:down`.

## Login da una SPA

Prima di aprire la SPA, fai visitare al browser `https://auth.entitybase.test:9091` e accetta il certificato autofirmato di Authelia. Il browser deve fidarsi del certificato prima che la SPA possa contattare l'issuer OIDC.

La configurazione espone il client pubblico `entitybase-spa` per `http://localhost:5173/callback`, con Authorization Code + PKCE S256. La SPA usa `http://localhost:5173` come origine CORS per Entitybase; le richieste API inviano il bearer token nell'header `Authorization`.

Questo esempio usa Web Crypto per creare verifier/challenge, conserva temporaneamente `state` e verifier in `sessionStorage` per completare il redirect, scambia il codice e rinnova l'access token:

```js
const issuer = "https://auth.entitybase.test:9091";
const clientId = "entitybase-spa";
const redirectUri = "http://localhost:5173/callback";
const random = (n = 32) => {
  const bytes = crypto.getRandomValues(new Uint8Array(n));
  return btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
};
const challengeFor = async (verifier) => {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier));
  return btoa(String.fromCharCode(...new Uint8Array(digest)))
    .replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
};

// Da un'azione esplicita dell'utente, avvia il login.
async function login() {
  const verifier = random(48);
  const state = random();
  sessionStorage.setItem("pkce_verifier", verifier);
  sessionStorage.setItem("oidc_state", state);
  const url = new URL(`${issuer}/api/oidc/authorization`);
  url.search = new URLSearchParams({
    client_id: clientId,
    redirect_uri: redirectUri,
    response_type: "code",
    scope: "openid groups offline_access",
    audience: "entitybase",
    state,
    code_challenge: await challengeFor(verifier),
    code_challenge_method: "S256",
  });
  location.assign(url);
}

async function tokenRequest(params) {
  const response = await fetch(`${issuer}/api/oidc/token`, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams(params),
  });
  if (!response.ok) throw new Error(`Token endpoint: ${response.status}`);
  return response.json();
}

// Nella pagina /callback, prima di rimuovere i parametri dall'URL.
async function finishLogin() {
  const query = new URLSearchParams(location.search);
  if (query.get("state") !== sessionStorage.getItem("oidc_state")) throw new Error("Invalid state");
  const tokens = await tokenRequest({
    grant_type: "authorization_code",
    client_id: clientId,
    redirect_uri: redirectUri,
    code: query.get("code"),
    code_verifier: sessionStorage.getItem("pkce_verifier"),
  });
  sessionStorage.removeItem("pkce_verifier");
  sessionStorage.removeItem("oidc_state");
  return tokens; // access_token, refresh_token, expires_in
}

async function refresh(refreshToken) {
  return tokenRequest({
    grant_type: "refresh_token",
    client_id: clientId,
    refresh_token: refreshToken,
  });
}
```

Il codice è illustrativo: gestire errori e scadenza, e conservare access e refresh token solo per la durata necessaria. `sessionStorage` limita la persistenza alla scheda ma resta leggibile da JavaScript: per applicazioni reali preferire un backend BFF con cookie `HttpOnly`, `Secure`, `SameSite` e protezione CSRF. Se la SPA deve mantenere direttamente il refresh token, usare memoria quando basta; evitare `localStorage` e cifrature con chiavi accessibili alla stessa SPA, perché non proteggono da XSS. Per logout/revoca si può inviare il refresh token all'endpoint `/api/oidc/revocation` con `client_id=entitybase-spa`.
