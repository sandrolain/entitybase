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
