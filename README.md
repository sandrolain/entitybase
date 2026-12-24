# Entitybase

Entitybase è un server HTTP per definire entità JSON, validarne i record e controllarne l'accesso con regole per utente. Usa SQLite per i dati e separa l'API dati da quella amministrativa.

## Avvio

L'autenticazione è attiva per impostazione predefinita. Per collegare il proprio IdP configura `ENTITYBASE_AUTH_ISSUER`, `ENTITYBASE_AUTH_AUDIENCE`, `ENTITYBASE_AUTH_ADMIN_ROLE` e una sorgente JWKS (`ENTITYBASE_AUTH_JWKS_URL` oppure `ENTITYBASE_AUTH_JWKS_FILE`).

Per una prova solo locale puoi disabilitare l'autenticazione. Il nome esatto dell'opzione è `ENTITYBASE_AUTH_DISABLED`; la configurazione impone che entrambe le API ascoltino su loopback:

```bash
task build
ENTITYBASE_AUTH_DISABLED=true ./bin/entitybase serve
```

Per un IdP e un ambiente di prova locali, segui [deploy/compose/README.md](deploy/compose/README.md). In breve: copia `deploy/compose/.env.example` in `deploy/compose/.env`, poi dalla radice esegui `task compose:up`. Per ottenere il token di sviluppo usa `task compose:token`.

## Definire un'entità

Una definizione JSON dichiara nome, schema e regole. `apply` pubblica un file o tutte le definizioni JSON di una cartella tramite l'API amministrativa; il token può essere passato con `--token` oppure nella variabile `ENTITYBASE_TOKEN`.

```json
{
  "name": "notes",
  "schema": {
    "type": "object",
    "required": ["title", "owner_id"],
    "properties": {
      "title": { "type": "string", "minLength": 1 },
      "body": { "type": "string" },
      "owner_id": { "type": "string", "readOnly": true }
    }
  },
  "defaults": { "owner_id": "$auth.sub" },
  "rules": {
    "read": "owner_id = $auth.sub",
    "create": "owner_id = $auth.sub",
    "update": "owner_id = $auth.sub",
    "delete": "owner_id = $auth.sub"
  }
}
```

Le forme supportate da schema, regole, indici e relazioni sono descritte in [docs/definitions.md](docs/definitions.md) e [docs/rules.md](docs/rules.md).

Pubblica una definizione da `notes.json` e crea un record con l'API dati:

```bash
entitybase apply --file notes.json --server http://127.0.0.1:8081
curl -X POST http://127.0.0.1:8080/api/v1/entities/notes \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"title":"Prima nota","body":"Testo"}'
```

In Compose, puoi pubblicare gli esempi di gestione progetti (projects, tasks e reminders) con `task compose:entities`. Poi crea un progetto con il token di `anna`:

```bash
curl -X POST http://127.0.0.1:8080/api/v1/entities/projects \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"name":"Demo","members":["luca"],"status":"active"}'
```

La risposta contiene il percorso del record nell'header `Location`. Usa quel percorso per leggerlo (`GET`), modificarlo (`PATCH`) o cancellarlo (`DELETE`). Nell'esempio Compose il proprietario gestisce i progetti; i membri possono leggerli e lavorare sulle attività consentite dalle regole. I file sono in [deploy/compose/entities](deploy/compose/entities).

I tre esempi attivano il cestino con retention di 30 giorni. `DELETE` mantiene la stessa forma; il proprietario può elencare i gruppi da `/api/v1/entities/projects/trash` e ripristinare un progetto con `POST /api/v1/entities/projects/trash/{id}/restore`. Le attività e i promemoria cancellati dalla cascata tornano insieme al progetto. Il protocollo di sincronizzazione invia `remove` alla cancellazione e un nuovo `upsert` al ripristino; dettagli e permessi sono in [docs/definitions.md](docs/definitions.md), [docs/rules.md](docs/rules.md) e [docs/sync.md](docs/sync.md).

`members` contiene il claim `sub` degli utenti (in Authelia è un UUID), non il nome di login. Puoi ricavare il valore dal payload del token di accesso:

```bash
TOKEN="$ENTITYBASE_TOKEN"
python3 -c 'import base64,json,sys; p=sys.argv[1].split(".")[1]; print(json.loads(base64.urlsafe_b64decode(p + "=" * (-len(p) % 4)))["sub"])' "$TOKEN"
```

Usa il valore stampato negli array `members`.

## Backup e ripristino

### Binario locale

Con il binario compilato, crea un backup consistente anche mentre il server è attivo:

```bash
./bin/entitybase backup ./backup.db
```

Per ripristinarlo, arresta il server e avvia:

```bash
./bin/entitybase restore ./backup.db
```

Entrambi i comandi accettano `--config <file>`; il ripristino conserva il database precedente nella cartella dati con estensione `.bak`. Vedi anche la sezione backup in [docs/sync.md](docs/sync.md).

### Docker Compose

Il container usa `/data` come volume e l'entrypoint del Dockerfile è `/entitybase` (comando predefinito `serve`). Dalla cartella `deploy/compose`, crea il backup mentre Entitybase è attivo e copialo fuori dal volume:

```bash
docker compose exec entitybase /entitybase backup /data/backup.db
docker compose cp entitybase:/data/backup.db ./backup.db
```

Per ripristinare, ferma prima Entitybase, copia il file nel volume e lancia `restore` in un container temporaneo:

```bash
cp backup.db restore.db && chmod 644 restore.db
docker compose stop entitybase
docker compose cp restore.db entitybase:/data/restore.db
rm restore.db
docker compose run --rm entitybase restore /data/restore.db
docker compose start entitybase
```

Il backup ha permessi `0600`: l'utente non root del container non può leggerlo, perciò si copia nel volume una versione leggibile. Il restore conserva il database precedente in `/data/entitybase.db.bak`.

## Sincronizzazione

L'endpoint incrementale `/api/v1/entities/{entity}/changes` supporta snapshot completi e aggiornamenti tramite cursore. Protocollo, visibilità, `410 Gone` e ripartenza dopo il ripristino sono descritti in [docs/sync.md](docs/sync.md).
