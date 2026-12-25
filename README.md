# Entitybase

Entitybase è un server HTTP per definire entità JSON, validarne i record e controllarne l'accesso con regole per utente. Usa SQLite per i dati e separa l'API dati da quella amministrativa.

## Avvio

L'autenticazione è attiva per impostazione predefinita. Per collegare il proprio IdP configura `ENTITYBASE_AUTH_ISSUER`, `ENTITYBASE_AUTH_AUDIENCE`, `ENTITYBASE_AUTH_ADMIN_ROLE` e una sorgente JWKS (`ENTITYBASE_AUTH_JWKS_URL` oppure `ENTITYBASE_AUTH_JWKS_FILE`).

Il limite globale dichiarativo per la dimensione dei file è configurabile in byte con `ENTITYBASE_FILES_MAX_SIZE` (default: 104857600).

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

## File

Un'entità può dichiarare campi file nella proprietà `files`. Ogni campo supporta `multiple` (più file, predefinito `false`), `maxSize` (limite in byte, per esempio `"5MB"`) e `types` (lista di MIME type consentiti, anche wildcard come `image/*`). Il limite globale è configurabile con `ENTITYBASE_FILES_MAX_SIZE`.

I file si elencano con `GET /api/v1/entities/{entità}/{id}/files`, si caricano con `POST /api/v1/entities/{entità}/{id}/files/{campo}` come multipart con una parte `file`, e si scaricano o rimuovono con `GET` o `DELETE /api/v1/entities/{entità}/{id}/files/{campo}/{fileId}`. Per esempio:

```bash
curl -X POST "http://127.0.0.1:8080/api/v1/entities/notes/$RECORD_ID/files/attachments" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -F "file=@allegato.pdf"
```

La regola `read` consente di scaricare e vedere i metadati; `update` consente di caricare e rimuovere file. Il tipo MIME viene rilevato dal contenuto, quindi i formati Office possono risultare `application/zip`. Un file rimosso o sostituito viene cancellato subito. I file di un record nel cestino restano e tornano con il ripristino. Quelli dei record eliminati definitivamente, o rimasti da un upload interrotto, li cancella la pulizia oraria quando hanno più di 24 ore. `entitybase backup` copia solo il database: dopo aver copiato il database, copia separatamente anche la cartella `<data_dir>/files`.

## Webhook

Le entità possono definire webhook a eventi (`events`: `create`, `update` o `delete`) oppure pianificati (`schedule.field`, un campo `date-time` indicizzato, con filtro facoltativo). Ogni webhook ha un `name`, un URL `url` e `secretEnv`, il nome della variabile d'ambiente che contiene il segreto. In pubblicazione la variabile deve essere presente e non vuota.

Con l'autenticazione multi-tenant, le definizioni dei webhook sono globali. Per questo la creazione, modifica o rimozione dei webhook richiede il ruolo `auth.global_admin_role` oltre al ruolo admin ordinario (`auth.admin_role`). Se il ruolo globale non è configurato, gli admin dei tenant possono pubblicare definizioni che lasciano invariati i webhook, ma non possono cambiarli. L'impostazione è facoltativa e si può configurare anche con `ENTITYBASE_AUTH_GLOBAL_ADMIN_ROLE`. Senza tenant richiesto o con autenticazione disabilitata il comportamento resta invariato.

Esempio pianificato per `reminders` (aggiungilo alla definizione dell'entità e configura `REMINDERS_HOOK_SECRET` nell'ambiente del server):

```json
"webhooks": [{
  "name": "remind",
  "schedule": { "field": "remind_at" },
  "url": "https://example.test/hooks/reminders",
  "secretEnv": "REMINDERS_HOOK_SECRET"
}]
```

Il server invia `POST` con `Content-Type: application/json`. Il payload contiene `id`, `event`, `entity`, `record_id`, `tenant`, `revision`, `occurred_at` e `record`. Gli header `X-Entitybase-Event-Id`, `X-Entitybase-Timestamp` e `X-Entitybase-Signature` portano rispettivamente l'ID stabile della consegna, il timestamp Unix e la firma `v1=<hex>`. Per verificarla, calcola HMAC-SHA256 usando il segreto e i byte esatti del corpo preceduti dal timestamp, un punto e `.`: `timestamp + "." + corpo`; confronta i valori in tempo costante. Applica anche una finestra temporale al timestamp secondo le esigenze del ricevente.

La consegna è almeno una volta: una stessa consegna può arrivare più volte, quindi deduplica usando l'ID in `X-Entitybase-Event-Id`. L'ordine non è garantito. Dopo un errore il server riprova dopo 10 secondi, raddoppia l'attesa fino a un'ora e interrompe dopo 10 tentativi; le consegne `failed` vengono conservate per 7 giorni. I redirect HTTP non vengono seguiti. Per un webhook pianificato, l'aggiunta alla definizione non emette date già passate. Il ripristino di un record produce un evento `create`; il caricamento di un file produce `update`.

Le consegne sono consultabili dall'API admin con `GET /_admin/v1/deliveries?status=failed|pending&limit=...` (default `failed`, massimo 200). Una consegna fallita può essere rimessa in coda con `POST /_admin/v1/deliveries/{id}/retry` senza corpo.

## Server MCP

Un agente può leggere i dati tramite il Model Context Protocol, con le stesse regole, lo stesso tenant, lo stesso audit e lo stesso rate limit delle API REST. È disattivato finché non lo si abilita:

```yaml
mcp:
  enabled: true
  audience: entitybase-mcp   # aud dei token MCP, diverso da auth.audience
  writes: false              # true registra create, update e delete
```

Le variabili d'ambiente equivalenti sono `ENTITYBASE_MCP_ENABLED`, `ENTITYBASE_MCP_AUDIENCE` e `ENTITYBASE_MCP_WRITES`.

- **HTTP:** `POST /mcp` sull'indirizzo dati, trasporto Streamable HTTP senza sessioni. Il token è sempre obbligatorio, anche per entità con lettura `public`, e un token emesso per le API REST è rifiutato. Le richieste con un `Origin` devono provenire da `cors.allowed_origins`. L'IdP deve saper emettere token con quell'`aud`.
- **stdio, per lo sviluppo locale:** `entitybase mcp --config file.yaml`, con il token in `ENTITYBASE_MCP_TOKEN`. Apre direttamente la directory dei dati, quindi il server non deve essere in esecuzione su di essa.

Strumenti di lettura: `list_entities`, `describe_entity`, `query`, `get`. `query` restituisce al massimo 50 record, `expand` al massimo 3 percorsi e ogni risultato al massimo 256 KiB. Non ci sono strumenti di amministrazione.

Il contenuto dei record è testo scritto da altri e può contenere istruzioni rivolte all'agente, che agisce con i permessi del suo token: abilitare `writes` solo se serve. Il server non pubblica i metadati OAuth della risorsa protetta, quindi il client deve ricevere il token già pronto.

## Sincronizzazione

L'endpoint incrementale `/api/v1/entities/{entity}/changes` supporta snapshot completi e aggiornamenti tramite cursore. Protocollo, visibilità, `410 Gone` e ripartenza dopo il ripristino sono descritti in [docs/sync.md](docs/sync.md).
