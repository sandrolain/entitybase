# Definizioni: indici e vincoli unique

`indexes` dichiara gli indici usati per filtri e ordinamento. Ogni elemento può essere il nome di un campo, per un indice singolo, oppure un array ordinato da 2 a 5 campi scalari:

```json
"indexes": ["created_by", ["state", "priority"]]
```

I campi di ciascun indice devono essere distinti e dichiarati nello schema. Filtri e ordinamenti possono usare il primo campo di ogni indice. Gli indici ordinano i risultati per i campi dichiarati, poi per `created_at` decrescente e `id`.

`unique` dichiara fino a 10 vincoli, ciascuno con da 1 a 5 campi scalari distinti:

```json
"unique": [["tenant_code"], ["category", "external_id"]]
```

La combinazione dei valori deve essere unica. Nelle entità tenant scoped il tenant fa parte della chiave. Un campo `null` o assente non collide con altri valori `null` o assenti. La pubblicazione viene rifiutata se i record esistenti violano un nuovo vincolo, anche con `force=true`; la risposta elenca fino a 20 gruppi duplicati.

I campi `number` e `integer` inclusi in un vincolo `unique` accettano in scrittura solo valori con valore assoluto al massimo `2^53-1` (`9007199254740991`). Il limite evita che rappresentazioni numeriche arrotondate, come `9007199254740993` e `9007199254740993.0`, diventino indistinguibili.

## Creazione con ID del client

`PUT /api/v1/entities/{entity}/{id}` accetta un oggetto JSON (`application/json`) e un UUIDv7 canonico minuscolo. Alla prima creazione applica le stesse regole `create`, i default, i campi `readOnly` e i vincoli `unique` di `POST`. Restituisce `201` con `Location` e `ETag`.

Il server conserva in una tabella di sistema un fingerprint SHA-256 dell'input JSON canonico prima dei default, insieme al subject e al tenant dell'identità. La registrazione è atomica con la creazione. Ordine delle proprietà, spaziatura e notazioni numeriche equivalenti non modificano il fingerprint.

- `200` se si ritenta con lo stesso input e la stessa identità. La risposta contiene il record corrente, con `data` solo se il chiamante ha accesso `read` al momento del ritentativo. Le modifiche successive al record o allo schema non richiedono una nuova validazione dell'input.
- `410` se il record associato allo stesso fingerprint è stato cancellato. Il ritentativo non lo ricrea.
- `409` se l'ID è già occupato da un fingerprint diverso, un record creato con `POST` o una tombstone senza fingerprint. La risposta è identica in tutti questi casi e non espone informazioni sul record o sul tenant.

L'autorizzazione `create` è richiesta anche per i ritentativi. Due richieste identiche concorrenti producono una sola creazione, con risposte `201` e `200`.
