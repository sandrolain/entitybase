# Idea iniziale

Sintesi della proposta da cui è nato entitybase, conservata per capire da dove partono le decisioni del [piano v1](plans/entitybase-v1.md). **Non descrive il comportamento attuale:** dove differisce, vale il piano, e per l'uso fa fede il [README](../README.md).

## Obiettivo

Un backend REST generico, in stile PocketBase, in un singolo binario Go con SQLite in modalità WAL, che permetta di:

- definire e aggiornare a caldo tipi di entità tramite API di amministrazione;
- validare le scritture con JSON Schema compilato e versionato;
- offrire CRUD, filtri, ordinamento, proiezione, paginazione a cursore ed `expand` delle relazioni;
- autenticare con JWT verificati via JWKS (remoto o da file) e autorizzare per coppia entità e operazione.

## Scelte proposte

- **Storage:** `busy_timeout`, `synchronous=NORMAL` (o `FULL`), foreign key attive, funzioni JSON e indici su espressione. Redis solo come accessorio facoltativo.
- **Separazione:** API dati in `/api/v1/entities`, amministrazione in `/_admin/v1` su un listener separato.
- **Catalogo:** tabelle per entità, versioni degli schemi (distinti per creazione e modifica) e audit; una tabella dati per entità, con payload JSON o campi tipizzati.
- **JWT:** algoritmi espliciti, verifica di `iss`, `aud`, `exp` e `nbf`, chiave scelta per `kid`, un solo refresh concorrente e uso delle chiavi scadute entro un limite.
- **Permessi:** negati per default, elencati in un claim del token per entità e operazione; `expand` richiede `read` anche sulla destinazione; filtro per tenant su ogni operazione.
- **Ricarica a caldo:** validazione e compilazione degli schemi, transazione, poi pubblicazione atomica di un nuovo snapshot immutabile.
- **Query:** il client invia una struttura (`and`, `or`, `field`, `op`, `value`), mai SQL; campi e operatori ammessi derivati dallo schema, limiti di complessità, parametri preparati, paginazione keyset ed `expand` a blocchi.
- **Errori:** `401`, `403`, `400`/`422`, `409`, `429`.
- **Esercizio:** backup con `VACUUM INTO` o API di backup, mai copiando il file a caldo; metriche su latenza delle query, refresh per `kid` sconosciuto, `403` per entità e operazione, tempo di swap del registry.
