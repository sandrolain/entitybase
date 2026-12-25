# Entitybase

Entitybase è un server HTTP per definire entità JSON, validarne i record e controllarne l'accesso con regole per utente. Usa SQLite per i dati e separa l'API dati da quella amministrativa.

## Avvio con Compose e Authelia

Il repository specifica tramite mise Go 1.27.5 e Task 3.55.0 in `.tool-versions`. Servono inoltre Docker Compose, OpenSSL e Python 3 (usato dal comando per leggere il claim `sub`). Dalla radice del repository:

```bash
mise install
cp deploy/compose/.env.example deploy/compose/.env
task compose:up
task compose:token
```

`task compose:up` genera certificato e chiavi locali e avvia Compose. Il certificato è autofirmato: prima del login rendilo attendibile, su macOS con il comando seguente, poi chiudi e riapri il browser. Come rimuoverlo è spiegato in [deploy/compose/README.md](deploy/compose/README.md#certificato).

```bash
security add-trusted-cert -r trustRoot -p ssl -k ~/Library/Keychains/login.keychain-db deploy/compose/.secrets/tls.crt
```

`task compose:token` apre il login Authelia nel browser: accedi come `anna` con password `Dev-Passw0rd!local`, quindi accetta il consenso. Copia il token stampato e impostalo nella shell:

```bash
export ENTITYBASE_TOKEN='incolla-qui-il-token'
task compose:entities
```

`compose:entities` applica le definizioni `projects`, `tasks` e `reminders` all'API admin. Per verificare l'API dati con una prima richiesta protetta:

```bash
curl -i 'http://127.0.0.1:8080/api/v1/entities/projects?limit=5' \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN"
```

Per creare un progetto:

```bash
curl -i -X POST http://127.0.0.1:8080/api/v1/entities/projects \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"name":"Demo","members":[],"status":"active"}'
```

La risposta di creazione include `Location`. Gli URL HTTPS del gateway, il certificato autofirmato e le credenziali di sviluppo sono documentati in [deploy/compose/README.md](deploy/compose/README.md). Arresta l'ambiente con `task compose:down`.

Per un IdP proprio servono issuer, audience, ruolo admin e una sola sorgente JWKS (`ENTITYBASE_AUTH_JWKS_URL` o `ENTITYBASE_AUTH_JWKS_FILE`). Per lo sviluppo senza autenticazione si può usare `ENTITYBASE_AUTH_DISABLED=true`; in tal caso entrambe le API devono ascoltare su loopback. Consulta la tabella delle variabili qui sotto.

## Rotte HTTP

Le rotte dati sono sotto `/api/v1/entities/{entity}` e applicano le regole definite dall'entità. `{id}` identifica un record; `{field}` un campo file; `{fileId}` un file.

| Metodo e percorso | Operazione richiesta | Uso |
|---|---|---|
| `GET /healthz` | nessuna | Liveness; risponde `204` se il processo serve richieste. |
| `GET /readyz` | nessuna | Readiness; risponde `204` se il database risponde. |
| `GET /api/v1/entities/{entity}` | `read` | Elenco con filtri e paginazione. |
| `POST /api/v1/entities/{entity}` | `create` | Crea un record; risposta `201` e `Location`. |
| `POST /api/v1/entities/{entity}/query` | `read` | Elenco con parametri nel JSON, utile per filtri strutturati. |
| `GET /api/v1/entities/{entity}/{id}` | `read` | Legge un record. |
| `PUT /api/v1/entities/{entity}/{id}` | `create` | Crea con UUIDv7 scelto dal client; supporta retry idempotente. |
| `PATCH /api/v1/entities/{entity}/{id}` | `update` | Modifica parziale; `update` deve valere prima e dopo. |
| `DELETE /api/v1/entities/{entity}/{id}` | `delete` | Elimina o sposta nel cestino configurato. |
| `GET /api/v1/entities/{entity}/schema` | visibilità schema | Restituisce lo schema attivo se il chiamante può accedere all'entità. |
| `GET /api/v1/entities/{entity}/changes` | `read` | Sync completo o incrementale; vedi [docs/sync.md](docs/sync.md). |
| `GET /api/v1/entities/{entity}/trash` | `restore` (o `delete` se assente) | Elenca gruppi eliminati; solo con `trash`. |
| `POST /api/v1/entities/{entity}/trash/{id}/restore` | `restore` (o `delete` se assente) | Ripristina il gruppo. |
| `DELETE /api/v1/entities/{entity}/trash/{id}` | `restore` (o `delete` se assente) | Elimina definitivamente il gruppo. |
| `GET /api/v1/entities/{entity}/{id}/files` | `read` | Elenca metadati dei file dichiarati. |
| `POST /api/v1/entities/{entity}/{id}/files/{field}` | `update` | Carica multipart con parte `file`. |
| `GET /api/v1/entities/{entity}/{id}/files/{field}/{fileId}` | `read` | Scarica il contenuto. |
| `DELETE /api/v1/entities/{entity}/{id}/files/{field}/{fileId}` | `update` | Rimuove un file. |

La query supporta `filter`, `sort`, `fields`, `limit`, `cursor`, `count`, `expand`, `search` e `match`; `GET` li riceve come query string e `POST .../query` in JSON. Esempio filtro con `POST /api/v1/entities/projects/query`: `{"filter":{"field":"status","op":"eq","value":"active"},"sort":"-created_at","limit":10}`. Gli operatori ammessi sono `eq`, `ne`, `lt`, `lte`, `gt`, `gte`, `in`, `contains`, `prefix`, `ieq` e `iprefix`; sintassi e indici in [docs/definitions.md](docs/definitions.md). `search` ordina per rilevanza e non ammette `sort`.

| Metodo e percorso admin | Operazione richiesta | Uso |
|---|---|---|
| `GET /healthz` | nessuna | Liveness; risponde `204` se il processo serve richieste. |
| `GET /readyz` | nessuna | Readiness; risponde `204` se il database risponde. |
| `POST /_admin/v1/entities` | ruolo admin | Pubblica una definizione nuova. |
| `GET /_admin/v1/entities` | ruolo admin | Elenca entità. |
| `GET /_admin/v1/entities/{entity}` | ruolo admin | Legge definizione e stato. |
| `PUT /_admin/v1/entities/{entity}` | ruolo admin | Pubblica o aggiorna una definizione. |
| `DELETE /_admin/v1/entities/{entity}` | ruolo admin | Disabilita un'entità. |
| `POST /_admin/v1/entities/{entity}/enable` | ruolo admin | Riabilita un'entità. |
| `POST /_admin/v1/entities/{entity}/validate` | ruolo admin | Valida una definizione senza pubblicarla. |
| `GET /_admin/v1/entities/{entity}/invalid` | ruolo admin | Elenca record non validi. |
| `GET /_admin/v1/entities/{entity}/explain` | ruolo admin | Esamina il piano query con gli stessi parametri di lista; esempio `...?sort=-created_at&limit=10`. |
| `PATCH /_admin/v1/entities/{entity}/records/{id}` | ruolo admin | Corregge un record amministrativamente. |
| `POST /_admin/v1/apply` | ruolo admin | Pubblica un array di definizioni in un'unica operazione. |
| `POST /_admin/v1/jwks/reload` | ruolo admin | Ricarica le chiavi JWKS. |
| `GET /_admin/v1/deliveries` | ruolo admin | Elenca consegne webhook; `status=failed|pending`, `limit` fino a 200. |
| `POST /_admin/v1/deliveries/{id}/retry` | ruolo admin | Rimette in coda una consegna fallita. |
| `GET /openapi.json` | endpoint admin | Specifica OpenAPI; non è una rotta di modifica. |

## Chiavi della definizione

apply accetta solo le chiavi elencate qui; ogni altra chiave al livello principale è rifiutata. schema è JSON Schema e deve descrivere un oggetto con proprietà.

| Chiave | Significato ed esempio minimo |
|---|---|
| name | Nome univoco, per esempio la stringa JSON "notes" (lettera minuscola iniziale, poi minuscole, cifre o underscore). |
| schema | Schema JSON dei record; esempio minimo: {"type":"object","properties":{"title":{"type":"string"}}}. |
| defaults | Valori impostati dal server alla creazione: {"owner":"$auth.sub"}; supporta $auth.sub e $auth.tenant. |
| indexes | Indici singoli o composti: ["owner",["status","priority"],{"fields":["title"],"fold":true}]. Gli array composti contengono da 2 a 5 campi; un campo array indicizzato singolarmente supporta contains. fold richiede un campo stringa singolo. |
| search | Fino a 10 percorsi stringa, anche annidati: ["title","details.note"]. Vedi [docs/definitions.md](docs/definitions.md). |
| relations | Mappa campo a relazione: {"project_id":{"entity":"projects","kind":"one","onDelete":"restrict"}}. kind è one o many; onDelete è restrict (default) o cascade (solo one). |
| unique | Vincoli di campi scalari distinti: [["tenant_code"],["category","external_id"]]; massimo 10 vincoli, 1–5 campi ciascuno. |
| query | Opzioni query: {"unindexed":true} consente filtri e ordinamenti senza indice. Default false. |
| rules | Regole read, create, update, delete e restore; esempio {"read":"owner = $auth.sub","create":"owner = $auth.sub"}. Assente o null nega; public consente accesso anonimo per l'operazione. Sintassi in [docs/rules.md](docs/rules.md). |
| tests | Casi eseguiti durante la pubblicazione: {"as":{"sub":"anna"},"record":{"owner":"anna"},"expect":{"read":true}}. Ogni caso richiede as, record ed expect; può includere name, related, record_tenant e changes. |
| trash | Abilita il cestino: {"retention":"30d"}. Retention predefinita 30 giorni. Dettagli in [docs/definitions.md](docs/definitions.md). |
| files | Mappa campo file a multiple, maxSize e types: {"attachments":{"multiple":true,"maxSize":"5MB","types":["image/*"]}}. multiple default false; dettagli nella sezione [File](#file). |
| webhooks | Lista di webhook a eventi o pianificati: {"name":"changed","events":["update"],"url":"https://example.test/hook","secretEnv":"HOOK_SECRET"}. Uno pianificato usa schedule con field e filter facoltativo. Dettagli nella sezione [Webhook](#webhook). |

I percorsi annidati sono ammessi fino a quattro livelli per indici, unique, filtri, ordinamenti e regole; per esempio address.city. Le forme di indici, filtri e relazioni inverse o dirette per expand sono spiegate in docs/definitions.md. Le query supportano expand=project_id.owner_id o tasks.project_id, fino a 10 percorsi e due livelli.

## Variabili d'ambiente

Questi sono i default del programma senza configurazione YAML. Un YAML può impostare altri valori; le variabili presenti sovrascrivono il file.

| Variabile | Default | Significato |
|---|---:|---|
| `ENTITYBASE_DATA_ADDRESS` | `127.0.0.1:8080` | Ascolto API dati. |
| `ENTITYBASE_ADMIN_ADDRESS` | `127.0.0.1:8081` | Ascolto API admin. |
| `ENTITYBASE_DATA_DIR` | `./data` | Directory dati. |
| `ENTITYBASE_BUSY_TIMEOUT` | `5s` | Attesa SQLite. |
| `ENTITYBASE_SYNCHRONOUS` | `NORMAL` | Modalità SQLite (`NORMAL` o `FULL`). |
| `ENTITYBASE_READ_POOL_SIZE` | `4` | Dimensione pool di lettura. |
| `ENTITYBASE_SHUTDOWN_TIMEOUT` | `10s` | Timeout di arresto. |
| `ENTITYBASE_MAX_BODY_SIZE` | `10485760` | Dimensione massima del corpo HTTP in byte. |
| `ENTITYBASE_FILES_MAX_SIZE` | `104857600` | Limite globale file in byte. |
| `ENTITYBASE_FILES_MIN_FREE` | `1073741824` | Spazio libero minimo sul volume dei file, in byte; `0` disattiva il controllo. |
| `ENTITYBASE_TELEMETRY_OTLP_ENDPOINT` | vuoto | Endpoint OTLP; vuoto disabilita esportazione. |
| `ENTITYBASE_TELEMETRY_INSECURE` | `false` | Connessione OTLP senza TLS. |
| `ENTITYBASE_TELEMETRY_HEADERS` | vuoto | Header OTLP separati da virgola, forma `nome=valore`. |
| `ENTITYBASE_AUTH_DISABLED` | `false` | Disabilita autenticazione; richiede entrambi gli ascolti loopback. |
| `ENTITYBASE_AUTH_ISSUER` | vuoto | Issuer JWT; richiesto se auth attiva. |
| `ENTITYBASE_AUTH_AUDIENCE` | vuoto | Audience JWT; richiesta se auth attiva. |
| `ENTITYBASE_AUTH_JWKS_URL` | vuoto | URL JWKS; alternativa al file. |
| `ENTITYBASE_AUTH_JWKS_FILE` | vuoto | File JWKS; alternativa all'URL. |
| `ENTITYBASE_AUTH_ALGORITHMS` | `RS256,ES256,EdDSA` | Algoritmi JWT accettati. |
| `ENTITYBASE_AUTH_CLOCK_SKEW` | `30s` | Scarto temporale ammesso. |
| `ENTITYBASE_AUTH_REFRESH_INTERVAL` | `15m` | Intervallo aggiornamento JWKS. |
| `ENTITYBASE_AUTH_MAX_STALE` | `1h` | Età massima della cache JWKS senza refresh. |
| `ENTITYBASE_AUTH_CLAIMS_SUBJECT` | `sub` | Percorso claim subject. |
| `ENTITYBASE_AUTH_CLAIMS_ROLES` | `roles` | Percorso claim ruoli. |
| `ENTITYBASE_AUTH_CLAIMS_TENANT` | vuoto | Percorso claim tenant; vuoto disabilita tenant scoping. |
| `ENTITYBASE_AUTH_ADMIN_ROLE` | vuoto | Ruolo admin richiesto con auth attiva. |
| `ENTITYBASE_AUTH_GLOBAL_ADMIN_ROLE` | vuoto | Ruolo globale richiesto per cambiare webhook con tenant attivo. |
| `ENTITYBASE_RATE_LIMIT_DISABLED` | `false` | Disabilita rate limit. |
| `ENTITYBASE_RATE_LIMIT_REQUESTS_PER_SECOND` | `20` | Tasso medio. |
| `ENTITYBASE_RATE_LIMIT_BURST` | `40` | Burst massimo. |
| `ENTITYBASE_CORS_ALLOWED_ORIGINS` | vuoto | Origini CORS separate da virgola. |
| `ENTITYBASE_SYNC_TOMBSTONE_RETENTION` | `720h` | Retention tombstone di sync (30 giorni). |
| `ENTITYBASE_MCP_ENABLED` | `false` | Abilita MCP. |
| `ENTITYBASE_MCP_AUDIENCE` | vuoto | Audience token MCP, diversa da quella REST quando MCP è attivo. |
| `ENTITYBASE_MCP_WRITES` | `false` | Registra strumenti MCP di scrittura. |

## Metriche OpenTelemetry

Con un endpoint OTLP configurato, Entitybase esporta `entitybase.query.duration` (secondi, per entità e ricerca), `entitybase.auth.jwks.unknown_kid_refresh` (esito `ok` o `error`), `entitybase.access.denied` (entità, operazione e stato 401/403/404), `entitybase.registry.swap.duration` (secondi), `entitybase.webhook.deliveries` (entità ed esito `success`, `retry` o `failed`) e `entitybase.webhook.pending` (consegne in attesa, senza attributi; aggiornato al massimo una volta al minuto). Un warning viene emesso quando la coda supera 1000 consegne, al massimo una volta all'ora. Senza endpoint l'esportazione è disattivata.
I 404 contano anche i record inesistenti, perché sono indistinguibili da quelli nascosti dalle regole.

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

Il backup include uno snapshot consistente del database e, se citati da `record_files` (anche nel cestino), i blob necessari nella directory `backup.db.files/`. Conserva insieme il file `.db` e la directory `.files`.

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
docker compose cp entitybase:/data/backup.db.files ./backup.db.files
```

Per ripristinare, ferma prima Entitybase, copia il file nel volume e lancia `restore` in un container temporaneo:

```bash
cp backup.db restore.db && cp -R backup.db.files restore.db.files
chmod 644 restore.db && chmod -R a+rX restore.db.files
docker compose stop entitybase
docker compose cp restore.db entitybase:/data/restore.db
docker compose cp restore.db.files entitybase:/data/restore.db.files
rm -r restore.db restore.db.files
docker compose run --rm entitybase restore /data/restore.db
docker compose start entitybase
```

Se non ci sono file allegati la directory `.files` non viene creata: salta i comandi che la riguardano.

Il backup ha permessi `0600` (`0700` le directory): l'utente non root del container non può leggere ciò che viene copiato nel volume, perciò si prepara prima una versione leggibile. Il restore conserva il database precedente in `/data/entitybase.db.bak`.

## File

Un'entità può dichiarare campi file nella proprietà `files`. Ogni campo supporta `multiple` (più file, predefinito `false`), `maxSize` (limite in byte, per esempio `"5MB"`) e `types` (lista di MIME type consentiti, anche wildcard come `image/*`). Il limite globale è configurabile con `ENTITYBASE_FILES_MAX_SIZE`. `ENTITYBASE_FILES_MIN_FREE` imposta lo spazio libero minimo sul volume dei file: sotto la soglia gli upload rispondono con 507; il controllo avviene prima di leggere il corpo e dopo aver scritto il blob. Il valore predefinito è 1 GiB; `0` disattiva il controllo.

I file si elencano con `GET /api/v1/entities/{entità}/{id}/files`, si caricano con `POST /api/v1/entities/{entità}/{id}/files/{campo}` come multipart con una parte `file`, e si scaricano o rimuovono con `GET` o `DELETE /api/v1/entities/{entità}/{id}/files/{campo}/{fileId}`. Per esempio:

```bash
curl -X POST "http://127.0.0.1:8080/api/v1/entities/notes/$RECORD_ID/files/attachments" \
  -H "Authorization: Bearer $ENTITYBASE_TOKEN" \
  -F "file=@allegato.pdf"
```

La regola `read` consente di scaricare e vedere i metadati; `update` consente di caricare e rimuovere file. Il tipo MIME viene rilevato dal contenuto, quindi i formati Office possono risultare `application/zip`. Un file rimosso o sostituito resta disponibile per 24 ore, poi la pulizia oraria lo elimina. I file di un record nel cestino restano e tornano con il ripristino. Anche i blob dei record eliminati definitivamente e quelli rimasti da un upload interrotto vengono eliminati dalla pulizia dopo 24 ore. `entitybase backup` include i blob citati dal database salvato, compresi quelli nel cestino. Dopo un restore, la pulizia conserva anche i blob citati dal database precedente in `entitybase.db.bak`, finché il file `.bak` esiste. Per liberare lo spazio occupato da questi blob, elimina `entitybase.db.bak`.

## Webhook

Le entità possono definire webhook a eventi (`events`: `create`, `update` o `delete`) oppure pianificati (`schedule.field`, un campo `date-time` indicizzato, con filtro facoltativo). Ogni webhook ha un `name`, un URL `url` e `secretEnv`, il nome della variabile d'ambiente che contiene il segreto. In pubblicazione la variabile deve essere presente e non vuota.

Con l'autenticazione multi-tenant, le definizioni dei webhook sono globali. Per questo la creazione, modifica o rimozione dei webhook e l'abilitazione o disabilitazione di un'entità che li configura richiedono il ruolo `auth.global_admin_role` oltre al ruolo admin ordinario (`auth.admin_role`). Se il ruolo globale non è configurato, gli admin dei tenant possono pubblicare definizioni che lasciano invariati i webhook, ma non possono cambiarli né cambiare lo stato di quelle entità. L'impostazione è facoltativa e si può configurare anche con `ENTITYBASE_AUTH_GLOBAL_ADMIN_ROLE`. Senza tenant richiesto o con autenticazione disabilitata il comportamento resta invariato.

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
