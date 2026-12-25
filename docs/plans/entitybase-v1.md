# entitybase v1: piano di lavoro

## Obiettivo

Un backend in un singolo binario Go con SQLite, alternativa a PocketBase per chi ha già un Identity Provider: entità definite a caldo, REST CRUD, permessi per record, relazioni, file, webhook e un server MCP per i dati.

## Contesto

Deriva dall'[idea iniziale](../initial-idea.md) e dalle decisioni prese in discussione. **Dove differiscono, vale questo piano.**

| Tema | Decisione | Rispetto all'idea iniziale |
| :--- | :--- | :--- |
| Storage | Una tabella per entità, documento JSON e indici su espressione | `storage_mode`/`typed_json` rimossi |
| Utenti | Gestiti dall'IdP, JWT verificati via JWKS | invariato |
| Permessi | Regole per record come espressioni a stringa, convertite in AST; negate di default, valore `"public"`; test nella definizione | claim `perms` rimosso |
| Claim | Mappatura in configurazione (`subject`, `roles`, `tenant`, `admin_role`) | nuovo |
| Tenant | Filtro automatico; token senza tenant rifiutato se il tenant è configurato | più rigido |
| Schema | Uno solo per entità, validato sul documento risultante | `create_schema`/`update_schema` uniti |
| Versioni | L'intera definizione è versionata; pubblicazione rifiutata se i dati non sono compatibili, salvo forzatura | esteso |
| Scritture | `PATCH` con JSON Merge Patch (RFC 7386), `revision`/`ETag`; `PUT` solo per creare con ID scelto dal client | nessuna sostituzione con `PUT` |
| Query | `filter`/`sort` sui campi indicizzati, apribili per entità (`query.unindexed`) | configurabile |
| Relazioni | `one`/`many`, `onDelete` `restrict`/`cascade`, `expand` diretto e inverso | esteso |
| File | Su disco, metadati in SQLite | nuovo |
| Estensioni | Webhook con outbox; niente script né hook Go | nuovo |
| MCP | Server per i soli dati, in sola lettura di default | nuovo |
| OpenAPI | 3.1; `huma` per gli endpoint fissi, sezione delle entità generata dal registry | nuovo |
| Redis | Non usato | rimosso |
| Database | SQLite dietro un'interfaccia `Store` neutra | nuovo |

Ambiente: Go 1.27.5 (`.tool-versions`).

### Dipendenze

| Scopo | Libreria | Versione (23/12/2026) | Confinata in |
| :--- | :--- | :--- | :--- |
| SQLite senza CGO | `modernc.org/sqlite` | v1.64.0 | `store/sqlite` |
| JSON Schema | `santhosh-tekuri/jsonschema/v6` | v6.0.3 | `registry` |
| JWT e JWKS | `lestrrat-go/jwx/v3` | v3.5.2 | `auth` |
| API e OpenAPI | `danielgtaylor/huma/v2` | v2.41.0 | `api`, `admin` |
| MCP | `modelcontextprotocol/go-sdk` | v1.9.1 | `mcp` |
| UUIDv7 | `google/uuid` | v1.6.0 | |
| Merge patch | `evanphx/json-patch/v5` | v5.9.11 | |
| YAML | `goccy/go-yaml` | v1.19.2 | |
| CLI | `spf13/cobra` | v1.10.2 | `cmd` |
| Telemetria | `go.opentelemetry.io/otel`, esportatori OTLP gRPC, bridge `otelslog` | da fissare in fase 1 | `telemetry` |
| Rate limit, single-flight | `golang.org/x/time`, `golang.org/x/sync` | v0.16.0, v0.25.0 | |

### Ambiente di sviluppo

- **mise** gestisce gli strumenti tramite `.tool-versions` (Go, Task, golangci-lint, govulncheck), con versioni fissate.
- **Taskfile** è il punto d'ingresso per i comandi, in locale e in CI.
- **Test:** unitari senza Docker; integrazione con build tag `integration` e `testcontainers-go`.
- **Container:** `Dockerfile` alla radice; `deploy/compose/` come esempio e per le prove locali.

Libreria standard per router, log (`slog`), HMAC e test. Parser delle regole scritto nel progetto. Niente CGO, ORM o query builder.

### Definizione di riferimento di un'entità

```json
{
  "name": "orders",
  "schema": {
    "type": "object",
    "required": ["status"],
    "properties": {
      "status":      { "enum": ["draft", "paid"] },
      "owner_id":    { "type": "string", "readOnly": true },
      "customer_id": { "type": "string" }
    }
  },
  "defaults": { "owner_id": "$auth.sub" },
  "indexes": ["status", "owner_id"],
  "query": { "unindexed": false },
  "relations": { "customer_id": { "entity": "customers", "kind": "one", "onDelete": "restrict" } },
  "files": { "attachments": { "multiple": true, "maxSize": "100MB", "types": ["application/pdf"] } },
  "rules": {
    "read":   "owner_id = $auth.sub || $auth.roles contains \"manager\"",
    "create": "owner_id = $auth.sub",
    "update": "owner_id = $auth.sub && $old.status = \"draft\"",
    "delete": null
  },
  "tests": [
    { "as": { "sub": "anna" }, "record": { "owner_id": "luca", "status": "draft" }, "expect": { "read": false, "update": false } }
  ],
  "webhooks": [{ "events": ["create", "update", "delete"], "url": "https://example.com/hook", "secretEnv": "ORDERS_HOOK_SECRET" }]
}
```

## Fuori ambito

- UI web, realtime, script incorporati, libreria Go estendibile.
- Gestione utenti, login, password, email.
- Migrazioni dei dati tra versioni di schema.
- Alta disponibilità, repliche in scrittura, S3.
- Adattatori PostgreSQL e MongoDB (l'interfaccia li deve permettere, ma non si implementano).
- Amministrazione via MCP (definizioni, regole, configurazione).
- Creazione annidata padre/figli in una richiesta.
- API key e token statici emessi da entitybase: per gli script c'è `client_credentials`; senza IdP si può usare un file JWKS con token firmati da sé.
- Endpoint batch e import/export: rimandati a dopo la v0.1 (vedi sotto).

## Traguardi

| Traguardo | Fasi | Risultato |
| :--- | :--- | :--- |
| **v0.1** | 1-4b | Backend protetto e usabile da un client web: storage, CRUD, regole, relazioni, sincronizzazione |
| **v0.2** | 4c-4e | Cestino, indici sul contenuto JSON e ricerca testuale |
| **v1.0** | 5-8 | Prodotto completo: MCP, file, webhook, esercizio |
| **Successivo** | 9 | CLI di controllo remota |

La v0.1 va provata su un caso reale prima di iniziare la fase 5: il formato di definizioni e regole è la parte più difficile da cambiare dopo. In v0.1 le sezioni `files` e `webhooks` delle definizioni sono rifiutate.

## Fasi

### Fase 1: scheletro e storage

Vincolo valido per tutte le fasi: fuori da `internal/store/sqlite` non compaiono SQL, tipi o errori del driver; ogni nuova operazione (relazioni, file, outbox, backup) passa dall'interfaccia e ha il suo test in `storetest`.

Obiettivo: un binario che si avvia, apre il database e applica le tabelle di sistema.

- [x] `git init`, `go mod init`, struttura `cmd/entitybase`, `internal/{config,store,store/sqlite,store/storetest,registry,query,auth,api,admin,files,webhook,mcp,telemetry}`
- [x] `internal/config`: file YAML con override da ambiente (indirizzi, directory dati, limiti)
- [x] `internal/store`: interfaccia `Store`/`Tx` a livello di operazioni, con tipi ed errori neutri (`ErrNotFound`, `ErrConflict`, `ErrReferenced`); nessun SQL nelle firme
- [x] `internal/store/sqlite`: `modernc.org/sqlite`, WAL, `foreign_keys`, `busy_timeout`, una connessione in scrittura e un pool in lettura
- [x] Migrazioni delle tabelle di sistema: `entities`, `entity_versions`, `audit_logs`
- [x] `internal/store/storetest`: suite di conformità eseguibile contro qualsiasi implementazione
- [x] Due listener (dati, admin su `localhost`), log strutturati, chiusura ordinata
- [x] Errori `application/problem+json`
- [x] Comandi del binario con `cobra`
- [x] `internal/telemetry`: tracce, metriche e log OpenTelemetry via OTLP gRPC; disattivata se non è configurato un endpoint; un collector irraggiungibile non blocca il servizio
- [x] Nessun token, segreto o contenuto dei record negli attributi di telemetria
- [x] `.tool-versions`: aggiungere Task, golangci-lint e govulncheck
- [x] `Taskfile.yml`: `build`, `run`, `test`, `test:integration`, `lint`, `vuln`, `docker:build`, `compose:up`, `compose:down`
- [x] Test di integrazione con `//go:build integration` e `testcontainers-go`: immagine di entitybase, Authelia (dalla fase 3), collector OTLP
- [x] Emittente di test nel codice di prova, con JWKS proprio: token per utenti, ruoli e tenant diversi, compresi scaduti e firmati male
- [x] `Dockerfile` multi-stage: `CGO_ENABLED=0`, immagine finale minima, utente non root, volume per database e file; `.dockerignore`
- [x] `deploy/compose/compose.yaml`: entitybase e OpenObserve (versioni fissate, porte pubblicate solo su `127.0.0.1`, credenziali di sviluppo in `.env` non versionato, con `.env.example`); verificare porta e header dell'ingestione gRPC
- [x] Nel container il listener admin ascolta sulla rete interna, per scelta esplicita di configurazione
- [x] Controllo di licenze, compatibilità delle dipendenze e `govulncheck`

**Fatto quando:** l'adattatore SQLite passa la suite di conformità; i test avviano il server su un database vuoto, verificano i PRAGMA su ogni connessione e lo chiudono senza errori.

### Fase 2: registry delle entità e CRUD

Dipende da: fase 1. Fino alla fase 3 l'API non è protetta e ascolta solo su `localhost`.

- [x] Validazione dei nomi di entità e campi (`^[a-z][a-z0-9_]{0,62}$`, nomi riservati) prima di ogni DDL
- [x] Meta-validazione e compilazione con `santhosh-tekuri/jsonschema`; nessun `$ref` remoto, limiti di dimensione e profondità
- [x] `Store.ApplyEntity` nell'adattatore SQLite: creazione transazionale di `ent_<nome>` (`id`, `tenant_id`, `revision`, `schema_version`, `data`, `created_at`, `updated_at`) e degli indici
- [x] `RegistrySnapshot` immutabile in `atomic.Pointer`; pubblicazioni serializzate
- [x] API admin: elenco, creazione, dettaglio, nuova versione, disabilitazione, `validate` con conteggio ed elenco dei record non conformi
- [x] Pubblicazione di uno schema: validazione di tutti i record nella stessa transazione; se qualcuno non è conforme, rifiuto con il riepilogo, salvo `force`
- [x] Con `force`: i record non conformi vengono marcati (e smarcati se tornano conformi a una versione successiva); pubblicazione forzata registrata in audit
- [x] Lettura di un record marcato: dati invariati più un avviso con gli errori di validazione, anche in elenchi ed `expand`
- [x] Scrittura su un record marcato: accettata solo se il documento risultante è conforme (`422` altrimenti); la cancellazione resta consentita
- [x] API admin di correzione per i record con campi `readOnly` non conformi, che il client non può modificare
- [x] `GET /api/v1/entities/{entity}/schema[?version=n]`: JSON Schema corrente o di una versione precedente
- [x] Comando `entitybase apply -f <dir>`: client dell'API admin, applica più definizioni (`*.json`) in un'unica transazione, così il server in esecuzione resta allineato
- [x] CRUD: `POST`, `GET`, `PATCH`, `DELETE` su `/api/v1/entities/{entity}[/{id}]`, con UUIDv7
- [x] `readOnly` e `defaults` applicati dal server
- [x] `revision`, `ETag`, `If-Match` (`412` se non corrisponde)
- [x] AST dei filtri (`and`, `or`, `field`, `op`, `value`) rappresentato in `internal/query` in forma neutra, con limiti di profondità, condizioni e `in`
- [x] Compilatore dell'AST in SQL parametrico dentro `internal/store/sqlite`
- [x] Semantica di ordinamento, `NULL`, confronto di stringhe e tipi documentata e verificata in `storetest`
- [x] `sort`, `fields`, `limit`, cursore opaco con valori di ordinamento e `id`, gestione dei `NULL`; `POST .../query`
- [x] Conteggio totale solo su richiesta
- [x] Endpoint fissi (admin, sistema) con `huma` su `net/http`
- [x] Prova tecnica: come integrare in `huma` le rotte delle entità, definite a runtime
- [x] Documento OpenAPI 3.1 rigenerato a ogni pubblicazione, con gli schemi delle entità; esposto sul solo listener admin finché non c'è autenticazione

**Fatto quando:** i test di integrazione coprono il ciclo definizione → CRUD → nuova versione; la paginazione non salta né ripete record con ordinamenti multipli; il fuzzing del compiler non produce SQL non valido.

### Fase 3: autenticazione e regole

Dipende da: fase 2.

- [x] JWKS da URL (cache, refresh single-flight su `kid` sconosciuto, stale-if-error) e da file (reload da API e `SIGHUP`) con `lestrrat-go/jwx`
- [x] Verifica di algoritmo, `iss`, `aud`, `exp`, `nbf`, con clock skew
- [x] Mappatura dei claim verso `$auth.sub`, `$auth.roles`, `$auth.tenant`
- [x] API admin riservata ad `admin_role`; sul data plane l'admin segue le regole
- [x] Grammatica delle regole documentata: confronti, `contains`, `&&`, `||`, parentesi, letterali, campi, `$auth.*`, `$old.*`; nessuna funzione (vedi [rules.md](../rules.md))
- [x] Parser da stringa allo stesso AST dei filtri, con limiti di lunghezza e profondità, errori con posizione e fuzzing
- [x] Test nella definizione (`tests`: `as`, `record`, `expect`; i record collegati di prova arrivano con la fase 4), eseguiti con lo stesso compilatore delle richieste reali su dati temporanei
- [x] `apply` e API admin rifiutano la pubblicazione se un test fallisce
- [x] Regole `read`/`create`/`update`/`delete`: assente o `null` negato, `"public"` per anonimi
- [x] Token presente ma non valido: sempre `401`
- [x] Condizioni su claim (`$auth.roles contains`) e su `$old.<campo>` in `update`; `update` valutata su stato vecchio e nuovo
- [x] Operatore `contains` sui campi array del documento (es. `members` contiene `$auth.sub`), in filtri e regole, verificato in `storetest`
- [x] Verifica preliminare di Authelia (provider OIDC dichiarato beta): access token JWT abilitati, `aud` configurabile, gruppi nell'access token, requisiti HTTPS in locale; se non soddisfatti, usare Pocket ID
- [x] Aggiungere Authelia al Compose: utenti, gruppi e client in file versionati (solo credenziali di sviluppo), storage SQLite, chiavi e certificati generati da un task e non versionati
- [x] Mappatura dei claim di esempio (`roles` dai gruppi) e client `client_credentials` per il servizio dei promemoria
- [x] Test di compatibilità con Authelia in testcontainers, con token `client_credentials`
- [x] Comando di sviluppo per ottenere il token di un utente con login da browser
- [x] Filtro tenant automatico; `"public"` rifiutata sulle entità con tenant
- [x] Record non leggibile: `404`
- [x] Endpoint dello schema accessibile a chi ha almeno un'operazione consentita sull'entità (anonimi solo se c'è una regola `"public"`); non espone le regole
- [x] Audit di modifiche alle definizioni, reload JWKS e accessi negati
- [x] Rate limit in memoria per `sub`/IP (`429`)
- [x] OpenAPI: schema di sicurezza JWT e risposte `401`/`403`; accesso al documento riservato ad `admin_role`

Scelte fatte durante l'implementazione:

- Senza autenticazione il server parte solo con `auth.disabled` ed entrambi i listener su loopback.
- Authelia 4.39.28 soddisfa i requisiti: Pocket ID non serve. I token `client_credentials` non hanno gruppi, quindi le regole ammettono `$auth.sub = "nome-servizio"`.
- La correzione admin dei record vale solo per quelli non conformi e, con il tenant, solo nel tenant dell'admin.
- `contains` nei filtri richiede `query.unindexed`, solo per i campi array privi di indice.
- Numeri con valore assoluto da 2^63 in su rifiutati.

**Fatto quando:** una matrice di test (anonimo, proprietario, altro utente, altro tenant, admin) passa per ogni operazione, compresi token scaduti, `alg: none` e chiavi errate.

### Fase 3b: basi per i client

Dipende da: fase 3. Va prima delle relazioni: la cascata deve già registrare le cancellazioni e usare gli stessi percorsi di scrittura.

ID scelti dal client:

- [x] `PUT /api/v1/entities/{entity}/{id}` solo per creare, con UUIDv7 validato; regole `create` e default invariati
- [x] Ritentativo riconosciuto dall'impronta della richiesta originale, anche se il record è cambiato nel frattempo: stessa impronta `200`, contenuto diverso `409`
- [x] Il `409` non rivela il contenuto né il tenant del record esistente
- [x] Un ritentativo non ricrea un record cancellato

Indici (prima di `unique`, che usa lo stesso meccanismo):

Oggi il filtro dei client usa l'indice; le regole (es. `owner_id = $auth.sub`) e l'ordinamento su un campo indicizzato scorrono l'intera tabella.

- [x] Regole semplici (campo confrontato con `$auth.*` o un letterale) compilate in condizioni che usano l'indice, con la stessa semantica di tipi, `null` e valori assenti
- [x] Ordinamenti compatibili con l'indice, anche per `created_at` insieme a un filtro
- [x] Indici composti nella definizione (es. `["project_id", "status"]`), accanto a quelli su un campo
- [x] Con il tenant configurato, `tenant_id` in testa agli indici
- [x] Test con `EXPLAIN QUERY PLAN` per filtri, regole, ordinamenti e tenant, che falliscono se un indice smette di essere usato
- [x] Migrazione degli indici delle entità esistenti

Vincoli di unicità:

- [x] `unique` nella definizione, su uno o più campi scalari, valido per tenant; semantica di `null` e campi assenti documentata
- [x] Pubblicazione rifiutata se esistono duplicati, anche con `force`, con l'elenco dei record coinvolti
- [x] Violazione in scrittura: `409` con i campi del vincolo; documentare che rivela l'esistenza del valore anche in record non leggibili

Registro delle modifiche (senza endpoint):

- [x] Numero di sequenza assegnato nella transazione di scrittura, quindi monotono nell'ordine dei commit
- [x] Cancellazioni registrate nella stessa transazione, con quanto serve a valutare le regole di lettura
- [x] Migrazione delle tabelle `ent_<nome>` esistenti e test di conformità in `storetest`

Uso da browser:

- [x] CORS sul solo listener dati, con elenco di origini in configurazione (nessuna per default) ed esposizione di `ETag`, `Location` e `Retry-After`
- [x] Login da SPA con Authorization Code e PKCE documentato e provato dal browser: client pubblico, CORS di Authelia, refresh token

**Fatto quando:** un client web su un'altra origine accede con PKCE, crea un record con ID proprio e ripete la richiesta senza duplicarlo; un duplicato su un campo `unique` è rifiutato; i test sui piani di esecuzione confermano l'uso degli indici; ogni scrittura e cancellazione ha il suo numero di sequenza.

### Fase 4: relazioni

Dipende da: fase 3b.

- [x] Relazioni `one` e `many` nel registry, con controllo delle entità di destinazione
- [x] In scrittura: il record collegato esiste ed è leggibile da chi scrive
- [x] Condizioni a un salto nelle regole (`order_id.owner_id`), solo relazioni `one`, compreso `contains` (`project_id.members`), espresse in forma neutra e compilate in `EXISTS` dall'adattatore SQLite
- [x] Pubblicazione rifiutata se rimuove campi o entità usati da altre definizioni
- [x] `expand` diretto, batch, massimo due livelli, con regole e tenant dell'entità di destinazione
- [x] Senza permesso di lettura sul record espanso, il record viene omesso
- [x] `expand` inverso con limite di figli (default 100) e indice sul campo di riferimento
- [x] `onDelete`: `restrict` e `cascade` transazionale, con protezione dai cicli; la cascata non valuta le regole `delete` dei figli e registra ogni cancellazione

Scelte fatte durante l'implementazione: `many` ammette solo `restrict`; `expand` inverso si scrive `entità.campo`; la ricerca dei referenti `many` scorre la tabella; una richiesta espande al massimo 1000 record e 10 MiB.

**Fatto quando:** i test dimostrano che `expand` non espone record non autorizzati, che `restrict` blocca la cancellazione e che una cascata fallita non lascia modifiche.

### Fase 4b: sincronizzazione incrementale

Dipende da: fase 4.

- [x] Disegno approvato prima del codice: [entitybase-sync.md](entitybase-sync.md)
- [x] `GET /api/v1/entities/{entity}/changes?since=`, paginato, con modifiche e cancellazioni filtrate da regole e tenant
- [x] Conservazione limitata delle cancellazioni; con un `since` troppo vecchio `410` e risincronizzazione completa
- [x] Protocollo lato client documentato

**Fatto quando:** un client che applica le modifiche in sequenza arriva allo stesso insieme di record di una lettura completa, anche con scritture concorrenti, cancellazioni a cascata e permessi cambiati.

#### Chiusura della v0.1

- [x] Comando `entitybase backup` minimo (`VACUUM INTO`) con procedura di ripristino
- [x] README essenziale: avvio, IdP di sviluppo, definizione di un'entità
- [x] Esempio "gestione progetti" in `deploy/compose/entities/`, caricato nell'ambiente di prova
- [x] CI tramite `task`: test, `-race`, integrazione, `govulncheck`, build dell'immagine
- [x] Prova sul caso "gestione progetti" (vedi sotto) e revisione del formato delle definizioni
  - `projects`: `name`, `owner_id`, `members[]`, `status`; lettura per proprietario e membri, modifica e cancellazione solo del proprietario
  - `tasks`: `project_id` (cascade), `title`, `status`, `assignee_id`, `due_at`; lettura, creazione e modifica per proprietario e membri del progetto, cancellazione solo del proprietario
  - `reminders`: `task_id` (cascade), `owner_id`, `remind_at`; solo del proprietario

Aggiunto in chiusura: un solo processo per cartella dati; `restore` invalida i cursori di sincronizzazione. La prova sul caso reale non ha richiesto modifiche al formato delle definizioni.

**Fatto quando:** seguendo il README si ottiene un'entità protetta e funzionante, un backup ripristinato supera i test e le correzioni emerse dalla prova sono nel piano.

### Fase 4c: cestino

Dipende da: fase 4b.

- [x] Attivazione per entità (`"trash": {"retention": "30d"}`); `DELETE` resta invariato per il client
- [x] Elenco del cestino, ripristino e cancellazione definitiva
- [x] Una cascata finisce nel cestino come gruppo e si ripristina in blocco, con il permesso controllato sul record di partenza
- [x] In una cascata vale l'impostazione del record di partenza: se ha il cestino si conserva tutto il gruppo, altrimenti si cancella tutto
- [x] Pubblicazione rifiutata se un'entità con cestino dipende in cascata da una senza
- [x] La regola `restore` autorizza il gruppo sulla radice cancellata e risolve anche i collegamenti nello stesso gruppo. Se assente si usa `delete`. Se vale `null` si nega l’accesso
- [x] UUID v4 casuale del gruppo e filtro per tenant solo con claim configurato
- [x] Ripristino con stesso ID e revisione successiva, visibile alla sincronizzazione. Risposta `409` senza modifiche se un documento non rispetta lo schema corrente, un valore `unique` è stato riusato o manca un record collegato
- [x] Il feed conserva la cancellazione dopo il ripristino e ordina `remove` prima di `upsert` quando entrambi ricadono nella stessa finestra
- [x] Dopo il ripristino o la cancellazione definitiva, la tombstone segue la sola retention di sync
- [x] La lista usa uno snapshot di lettura e una scansione indicizzata di massimo 200 radici per pagina. Il cursore prosegue anche da una pagina vuota

**Fatto quando:** un record e una cascata si ripristinano con i loro riferimenti, i casi di conflitto non lasciano modifiche e nessuno vede il cestino altrui. Verificato con test API end to end sui progetti, le attività, i promemoria e la convergenza dei client di sincronizzazione.

### Fase 4d: indici sul contenuto JSON

Dipende da: fase 4c.

- [x] Campi annidati (`address.city`) in indici, unique, filtri, ordinamenti e regole, con guardie di tipo e `$old.*`
- [x] Elementi degli array indicizzati, per `contains` in filtri e regole senza scansione
- [x] Confronto e prefisso senza distinzione tra maiuscole e minuscole
- [x] Endpoint di amministrazione `explain` per sapere se una query usa un indice

**Fatto quando:** i test sui piani di esecuzione mostrano l'uso degli indici in tutti i casi, con e senza tenant.

### Fase 4e: ricerca per sottostringa e full text

Dipende da: fase 4d.

- [x] Campi ricercabili dichiarati nella definizione
- [x] Full text con FTS5 e sottostringa (tokenizer `trigram`, almeno 3 caratteri), aggiornati nella stessa transazione del record
- [x] Ricerca con regole e tenant applicati in SQL, ordinamento per rilevanza e paginazione
- [x] Ricostruzione degli indici di ricerca quando cambia la definizione

La ricerca semantica è rimandata: si valuterà in un secondo momento (riferimento: l'implementazione di `sdt`).

**Fatto quando:** la ricerca non restituisce né conta record non leggibili, e resta coerente dopo modifiche, cancellazioni e ripristini.

### Fase 5: server MCP (dati)

Dipende da: fase 4.

- [x] `internal/mcp` con l'SDK Go ufficiale di MCP (verificarne versione e supporto ad autorizzazione), nello stesso binario
- [x] Trasporto Streamable HTTP; `stdio` per lo sviluppo locale, con token letto dall'ambiente
- [x] Stesso servizio interno delle API REST: nessun accesso diretto a `Store`, stessi JWT, tenant, regole, audit e rate limit
- [x] Accettati solo token con `aud` dell'endpoint MCP
- [x] Strumenti generici di lettura: `list_entities`, `describe_entity`, `query`, `get`; solo ciò che le regole consentono al chiamante
- [x] Strumenti `create`, `update`, `delete` registrati solo se abilitati in configurazione (default: disabilitati)
- [x] Limiti su dimensione dei risultati, `limit` ed `expand`
- [x] Nessuno strumento di amministrazione

**Fatto quando:** un client MCP interroga le entità ottenendo gli stessi record dell'API REST per lo stesso token; in configurazione predefinita nessuno strumento di scrittura è esposto; le scritture abilitate rispettano le regole.

### Fase 6: file

Dipende da: fase 3 (la pulizia dopo cascata anche dalla fase 4).

- [x] Tabella unica `record_files` (metadati e hash; il percorso deriva dall’ID), svuotata dalle cancellazioni nella stessa transazione. Niente chiave esterna verso il record, perché i record nel cestino conservano i file
- [x] `files` nella definizione: `multiple`, `maxSize`, `types`, tetto globale
- [x] Upload `multipart/form-data` in streaming: file temporaneo, `fsync`, rinomina, poi commit dei metadati
- [x] Percorsi generati dal server, mai dal nome fornito dal client
- [x] Permessi: lettura per il download, modifica per upload e rimozione; l'upload incrementa `revision`
- [x] Download in streaming con range, tipo rilevato dal contenuto, `Content-Disposition: attachment`, `nosniff`
- [x] Pulizia periodica dei file orfani, con periodo di grazia

**Fatto quando:** un file grande viene caricato e scaricato con memoria costante; un upload interrotto non lascia metadati; i file di record cancellati vengono rimossi.

Aperti dopo la revisione: quota complessiva per tenant e limite ai trasferimenti simultanei; con `synchronous=NORMAL` un blackout può annullare una sostituzione il cui vecchio file è già stato cancellato.

### Fase 7: webhook

Dipende da: fasi 4 e 6.

- [x] Tabella `outbox` scritta nella stessa transazione della modifica, cascate comprese
- [x] Worker con ritentativi a backoff, stato finale di fallimento e ripresa dopo riavvio
- [x] Firma HMAC, ID evento per la deduplica, segreto letto dall'ambiente
- [x] API admin per elencare e ripetere le consegne fallite
- [x] Webhook pianificati: nella definizione, campo data indicizzato, filtro facoltativo, nome evento e destinazione (es. `remind` quando `remind_at` è passato)
- [x] Scheduler che scrive in `outbox` gli eventi scaduti, una sola volta per record e valore del campo; la modifica della data ripianifica, la cancellazione annulla
- [x] Recupero al riavvio degli eventi scaduti mentre il processo era fermo

**Fatto quando:** uccidendo il processo tra commit e invio, l'evento viene consegnato al riavvio; un promemoria scaduto a processo fermo viene emesso una sola volta alla ripartenza.

Scelte fatte durante l’implementazione: il payload contiene i dati del record; un ripristino vale come `create`; un webhook pianificato appena aggiunto non emette date già passate; dopo 10 tentativi la consegna è fallita e si conserva 7 giorni.

Con il tenant configurato, cambiare i webhook richiede `auth.global_admin_role`, oltre ad `admin_role`.

Aperti dopo la revisione:

- Le URL di loopback e di rete privata sono ammesse.
- La coda non ha un tetto (fase 8).
- L’elenco delle consegne non ha un cursore oltre le 200 righe.

### Fase 8: esercizio e rilascio

Dipende da: fasi 1-7.

- [x] Estensione di `entitybase backup` alla copia dei file, con procedura di ripristino
- [x] Metriche OpenTelemetry: latenza query, refresh per `kid` sconosciuto, `403` per entità e operazione, tempo di swap del registry
- [x] README completato con riferimento di API, definizioni, file, webhook e MCP
- [x] CI estesa con lint e build multipiattaforma

**Fatto quando:** seguendo solo il README si passa da zero a un'entità protetta e funzionante, e un backup ripristinato supera i test.

Note aperte:

- Il percorso iniziale del README (Compose e Authelia, con login nel browser) è stato provato il 25/12/2026 su macOS; mancava il passaggio sul certificato, ora aggiunto.
- Un arresto durante il backup può lasciare la sola directory `.files`: va rimossa a mano.

Decisioni sui limiti:

- Coda webhook: nessun tetto; gauge `entitybase.webhook.pending` e warning oltre 1000.
- Disco: nessuna quota per tenant; upload rifiutati con 507 sotto `files.min_free` (default 1 GiB).
- Blackout: i blob rimossi o sostituiti si cancellano dopo 24 ore (marker in `files/orphans/`); `synchronous` resta `NORMAL`.

### Fase 9 (successiva alla v1.0): CLI `entitybasectl`

Dipende da: v1.0.

- [ ] Binario separato con `cobra`, client della sola API admin (nessun accesso diretto al database)
- [ ] Autenticazione tramite IdP e profili per più ambienti
- [ ] Comandi per entità (elenco, dettaglio, `validate`, `apply`), consegne webhook, reload JWKS e audit

**Fatto quando:** un ambiente remoto si amministra interamente da CLI con un token `admin_role`.

### Dopo la v0.1, da valutare con la prova

Non assegnati a una fase.

- [ ] Endpoint batch transazionale (sincronizzazione offline, operazioni di massa)
- [ ] Import ed export JSON dei record, per esempio per caricare un catalogo iniziale
- [ ] Comando per generare token firmati per chi non ha un IdP

## Rischi e punti aperti

Confermato il 25/12/2026:

- `onDelete` predefinito `restrict`.
- Un record espanso non leggibile viene omesso; `403` solo se l'intera entità di destinazione è negata.
- Il segreto dei webhook arriva solo da variabili d'ambiente.
- Il nome resta `entitybase`, pur essendo già usato da altri progetti (organizzazione GitHub, PyPI, NuGet, domini .com e .io).
- La pulizia conserva gli allegati citati da `entitybase.db.bak` finché il file esiste.

Rischi:

- La compilazione delle regole è il punto più delicato per la sicurezza: un solo compiler, test a matrice.
- `modernc.org/sqlite` potrebbe non bastare come prestazioni; l'accesso resta dietro `internal/store`.
- Con una sola implementazione, l'interfaccia `Store` può restare sbilanciata su SQLite. MongoDB richiederebbe integrità referenziale applicativa e un replica set per le transazioni.
- La sincronizzazione con permessi che cambiano è il punto aperto più difficile: un errore lascia sul client dati che non dovrebbe più vedere.
- Il testo nei record può ingannare un agente collegato via MCP, che agisce con i permessi del suo token: per questo le scritture sono disabilitate di default.
- Un futuro PostgreSQL non basterebbe per avere più istanze: file, rate limit e ricarica delle definizioni andrebbero rivisti.
- Con `query.unindexed` attivo un client può causare scansioni complete; servono timeout sulle query.
- Database e file non condividono una transazione: il backup va fatto prima del database e poi dei file, sospendendo la pulizia.
- I file obbligatori non sono imponibili, perché vengono caricati dopo la creazione del record.
- I webhook possono arrivare più di una volta.

## Criteri di completamento

- Tutte le fasi soddisfano il proprio "Fatto quando".
- `go test -race ./...` e lint passano.
- Binario unico compilato senza CGO.
