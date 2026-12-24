# Definizioni: indici e vincoli unique

`indexes` dichiara gli indici usati per filtri e ordinamento. Ogni elemento può essere il nome di un campo, per un indice singolo, oppure un array ordinato da 2 a 5 campi scalari:

```json
"indexes": ["created_by", ["state", "priority"]]
```

Un array di scalari (stringhe, numeri, interi o booleani) può comparire come indice singolo, ad esempio `"indexes": ["tags"]`. L'indice cerca gli elementi con `contains` nei filtri e nelle regole sui record salvati. Le relazioni `many` ricevono lo stesso indice automaticamente. I filtri su questi campi sono disponibili anche senza `query.unindexed`.

`relations` dichiara riferimenti tra entità. `one` richiede un campo stringa (anche nullable); `many` un array di stringhe. `onDelete` può essere `restrict` (predefinito) o `cascade`; `cascade` è ammesso solo con `one`. Il campo relazione viene indicizzato automaticamente.

Le letture di record e le liste accettano `?expand=campo,campo.secondo`; `POST /query` accetta `"expand":["campo","campo.secondo"]`. Sono ammessi al massimo 10 percorsi e due livelli. Un percorso diretto segue le relazioni del record, ad esempio `customer.profiles`. Un percorso inverso ha forma `entità.campo_relazione` e restituisce i record figli che puntano al record corrente, ad esempio `tasks.project_id`; è ammesso a un solo livello. Se il primo segmento è sia una relazione diretta sia il nome di un’entità, prevale il percorso diretto e il secondo segmento viene interpretato come relazione del record collegato. I percorsi non dichiarati restituiscono `400`.

Le espansioni dirette mantengono la forma del record collegato; le relazioni `many` restituiscono un array. Ogni espansione inversa restituisce `{"items":[...],"truncated":false}`. Gli elementi inversi sono ordinati per `created_at` decrescente e poi `id`; al massimo 100 per record padre. `truncated` è `true` solo se esiste almeno un altro record leggibile oltre il limite. Le regole `read` e il tenant del figlio si applicano prima del limite. Record mancanti, non leggibili o di entità disabilitate sono omessi. L’espansione restituisce al massimo 1000 record e 10 MiB complessivi di documenti espansi per richiesta; superare uno dei limiti restituisce `400`. Il limite in byte conta i documenti inclusi nell’espansione, ogni volta che vengono inclusi.

```json
"relations": {
  "customer_id": { "entity": "customers", "kind": "one", "onDelete": "restrict" },
  "tag_ids": { "entity": "tags", "kind": "many" }
}
```

Le entità destinazione devono essere attive dopo la pubblicazione. Un `apply` può pubblicare insieme entità che si riferiscono reciprocamente. La pubblicazione viene rifiutata se i dati esistenti contengono riferimenti mancanti; `?force=true` pubblica e marca i record non conformi.

La cancellazione usa le definizioni correnti, comprese quelle delle entità disabilitate. `cascade` include ricorsivamente i record referenti, anche in presenza di cicli o auto-riferimenti. `restrict` blocca la cancellazione se un record che resterebbe nel database contiene un riferimento `one` o `many` a uno dei record da cancellare. Se è configurato un tenant, contano solo i riferimenti tra record dello stesso tenant.

La cancellazione è atomica. Le regole `delete` e `If-Match` si applicano al solo record richiesto. Ogni record cancellato produce una tombstone con un proprio `change_seq`. Un riferimento che blocca la cancellazione o un insieme di oltre 10.000 record (incluso quello richiesto) produce un `409 Conflict` generico, senza modifiche.

I campi di ciascun indice devono essere distinti e dichiarati nello schema. Filtri e ordinamenti possono usare il primo campo di ogni indice. Gli indici ordinano i risultati per i campi dichiarati, poi per `created_at` decrescente e `id`.

`unique` dichiara fino a 10 vincoli, ciascuno con da 1 a 5 campi scalari distinti:

```json
"unique": [["tenant_code"], ["category", "external_id"]]
```

La combinazione dei valori deve essere unica. Nelle entità tenant scoped il tenant fa parte della chiave. Un campo `null` o assente non collide con altri valori `null` o assenti. La pubblicazione viene rifiutata se i record esistenti violano un nuovo vincolo, anche con `force=true`; la risposta elenca fino a 20 gruppi duplicati.

I campi `number` e `integer` inclusi in un vincolo `unique` accettano in scrittura solo valori con valore assoluto al massimo `2^53-1` (`9007199254740991`). Il limite evita che rappresentazioni numeriche arrotondate, come `9007199254740993` e `9007199254740993.0`, diventino indistinguibili.

## Campi annidati

Indici, `unique`, filtri, ordinamenti e regole accettano le proprietà di oggetti dichiarati nello schema, fino a quattro livelli: `address.city`. Se il primo segmento è una relazione, nelle regole il percorso resta un collegamento al record collegato; i filtri non seguono le relazioni. Se un genitore manca o non è un oggetto, il campo è assente.

## Maiuscole e prefisso

I filtri sui campi stringa hanno tre operatori in più:

| Operatore | Significato | Indice usato |
|---|---|---|
| `prefix` | inizia con il valore, rispettando le maiuscole | indice normale |
| `ieq` | uguale, senza distinzione di maiuscole | indice con `fold` |
| `iprefix` | inizia con il valore, senza distinzione di maiuscole | indice con `fold` |

```json
"indexes": ["title", {"fields": ["title"], "fold": true}]
```

`fold` richiede un solo campo stringa. Vale anche per le lettere accentate (`È` e `è`), ma non toglie gli accenti. Senza l'indice adatto serve `query.unindexed`. L'indice usa la funzione `eb_fold` registrata dal server: con altri strumenti SQLite non si può scrivere in una tabella che ha un indice `fold`.

## Verifica degli indici

`GET /_admin/v1/entities/{entity}/explain?filter=...&sort=...` accetta la stessa sintassi delle liste e non esegue la query. Risponde con `indexes`, gli indici usati, `steps`, i passi del piano SQLite, e `full_scan`, vero se vengono lette tutte le righe della tabella, anche seguendo un indice usato solo per l'ordinamento. Con il tenant attivo una query senza indice adatto può risultare limitata al tenant anziché una scansione completa. Le regole sui record non sono considerate.

## Ricerca testuale

`search` elenca fino a 10 campi stringa, anche annidati, su cui cercare:

```json
"search": ["title", "info.note"]
```

`GET /api/v1/entities/{entity}?search=testo` (o `POST .../query` con `search`) cerca nei record leggibili e li ordina per rilevanza, quindi non accetta `sort`. Si combina con `filter`, `limit`, `count`, `fields` ed `expand`.

- `match=words` (predefinito): tutte le parole, intere, senza distinzione di maiuscole e accenti (`elite` trova `Èlite`). Non riduce le parole alla radice: `attività` non trova `attivo`.
- `match=substring`: il testo così com'è, anche dentro una parola, almeno 3 caratteri, senza distinzione di maiuscole.

Il testo non è interpretato come sintassi di ricerca; il massimo è 256 byte e 20 parole. La paginazione procede per posizione, fino a 10000 risultati: scritture tra una pagina e l'altra possono spostare un risultato. Pubblicando campi di ricerca diversi gli indici vengono ricostruiti nella stessa transazione. La rilevanza tiene conto di quanto le parole sono frequenti in tutta l'entità, compresi record non leggibili e di altri tenant: il punteggio non viene restituito.

## Creazione con ID del client

`PUT /api/v1/entities/{entity}/{id}` accetta un oggetto JSON (`application/json`) e un UUIDv7 canonico minuscolo. Alla prima creazione applica le stesse regole `create`, i default, i campi `readOnly` e i vincoli `unique` di `POST`. Restituisce `201` con `Location` e `ETag`.

Il server conserva in una tabella di sistema un fingerprint SHA-256 dell'input JSON canonico prima dei default, insieme al subject e al tenant dell'identità. La registrazione è atomica con la creazione. Ordine delle proprietà, spaziatura e notazioni numeriche equivalenti non modificano il fingerprint.

- `200` se si ritenta con lo stesso input e la stessa identità. La risposta contiene il record corrente, con `data` solo se il chiamante ha accesso `read` al momento del ritentativo. Le modifiche successive al record o allo schema non richiedono una nuova validazione dell'input.
- `410` se il record associato allo stesso fingerprint è stato cancellato. Il ritentativo non lo ricrea.
- `409` se l'ID è già occupato da un fingerprint diverso, un record creato con `POST` o una tombstone senza fingerprint. La risposta è identica in tutti questi casi e non espone informazioni sul record o sul tenant.

Le tombstone sono conservate per `sync.tombstone_retention`, predefinito `720h` (30 giorni), configurabile anche con `ENTITYBASE_SYNC_TOMBSTONE_RETENTION`. La pulizia parte all'avvio e poi avviene ogni ora, in lotti. I dati dei record cancellati vengono rimossi con le tombstone. Il server conserva la sequenza più alta rimossa per rendere non validi i cursori precedenti; inoltre mantiene gli ID cancellati, così il `PUT` continua a rifiutarne il riuso. Un retry con fingerprint corrispondente continua a restituire `410` anche dopo la pulizia.

L'autorizzazione `create` è richiesta anche per i ritentativi. Due richieste identiche concorrenti producono una sola creazione, con risposte `201` e `200`.

## Cestino

Un'entità può abilitare il cestino con `trash`; senza questa proprietà `DELETE` elimina il record normalmente e gli endpoint del cestino rispondono `404`:

```json
"trash": { "retention": "30d" }
```

La retention predefinita è 30 giorni. Sono accettate durate Go positive (per esempio `720h`, `1h30m`) e il suffisso in giorni (`30d`). Scaduto il termine, il gruppo viene eliminato definitivamente dalla pulizia periodica. La retention del cestino è distinta da `sync.tombstone_retention`, che conserva la cronologia necessaria ai client offline.

Gli endpoint sono:

- `GET /api/v1/entities/{entity}/trash?limit=20&cursor=...`: pagina gli elementi radice visibili, con `id` (UUID v4 casuale del gruppo), `record_id`, `deleted_at`, `expires_at` e `next_cursor`. Ogni richiesta legge la definizione e i gruppi dallo stesso snapshot. La scansione esamina al massimo 200 radici per pagina, quindi una pagina può contenere meno elementi di `limit` o essere vuota anche se ci sono altre radici da esaminare. Prosegui nell’ordine di cancellazione usando il cursore opaco finché `next_cursor` è valorizzato.
- `POST /api/v1/entities/{entity}/trash/{id}/restore`: ripristina atomicamente il gruppo, mantenendo gli ID e incrementando le revisioni. Restituisce il record radice (`200`) se il chiamante può leggerlo, altrimenti `204` senza contenuto.
- `DELETE /api/v1/entities/{entity}/trash/{id}`: elimina definitivamente il gruppo (`204`). I dati e la scadenza del cestino vengono rimossi subito. Le tombstone del gruppo seguono la sola retention di sync.

Il cestino filtra per tenant quando è configurato un claim tenant, come gli elenchi dei record. Per elencare, ripristinare o eliminare definitivamente un gruppo, il chiamante deve soddisfare la regola corrente `restore` sul record radice cancellato. Se la regola è assente si usa `delete`. Con `"restore": null` il gruppo è invisibile e le operazioni sono negate. La regola `read` decide se la risposta di ripristino include il record. Un gruppo non visibile o non autorizzato appare come `404`. Il client non può cambiare l'ID: un `PUT` con l'ID di un record nel cestino è rifiutato (`409` per una creazione con quell'ID).

Una cancellazione con `onDelete: "cascade"` salva tutti i record coinvolti come un unico gruppo se l'entità iniziale ha il cestino attivo; il permesso `delete` è verificato sul solo record iniziale, come per una cancellazione normale. Ripristino e purge agiscono sull'intero gruppo. Il ripristino conserva riferimenti, ID e dati e incrementa la revisione. Risponde `409` senza modifiche se un documento del gruppo non rispetta lo schema corrente, se un valore `unique` è stato riutilizzato o se manca un riferimento necessario. Se l'entità iniziale non ha il cestino, la cascata elimina definitivamente l'intero gruppo.

La pubblicazione non consente una cascata da un'entità con cestino verso un'entità priva di cestino: il gruppo deve poter conservare tutti i record e i riferimenti necessari.
