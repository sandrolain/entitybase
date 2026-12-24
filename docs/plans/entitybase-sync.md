# Fase 4b: sincronizzazione incrementale (disegno approvato il 2026-12-24)

## Obiettivo

Un client tiene una copia locale dei record che può leggere e la aggiorna chiedendo solo le differenze. Il client applica le differenze in ordine per mantenere la copia aggiornata anche in presenza di scritture concorrenti, cascate e cambi di permessi. Il server non conserva stato per client.

## Cosa c'è già

- Ogni record ha un `change_seq` da un contatore globale, assegnato nella transazione di scrittura. C'è un solo scrittore, quindi l'ordine dei numeri è quello dei commit.
- Ogni cancellazione, anche a cascata, lascia una tombstone con il suo `change_seq`.

## API

```
GET /api/v1/entities/{entity}/changes?since=<cursore>&limit=100
```

```json
{
  "changes": [
    { "op": "upsert", "key": "k7Qm…", "record": { "id": "…", "data": {} } },
    { "op": "remove", "key": "Xa91…" }
  ],
  "cursor": "…",
  "more": false
}
```

- Senza `since` è la sincronizzazione completa: solo `upsert` di tutti i record leggibili.
- Il client ripete la richiesta con il nuovo `cursor` finché `more` è `true`, poi lo conserva.
- Serve il permesso `read` sull'entità. Valgono tenant e regole; `expand` non è supportato.

## Perdita di visibilità

I casi sono quattro.

| Caso | Esempio | Soluzione |
| :--- | :--- | :--- |
| Cambia il record | il task passa a un altro progetto | ha un nuovo `change_seq`: se non è più leggibile, `remove` |
| Cambia un record collegato | vieni tolto da `members` | vedi sotto |
| Cambiano i tuoi claim | perdi un ruolo | risincronizzazione completa |
| Cambia la definizione | regola `read` più stretta | risincronizzazione completa |

**Record collegati.** Se la regola `read` usa un salto (`project_id.members`), la modifica di un progetto fa ricomparire nel feed tutti i task che lo referenziano: quelli leggibili come `upsert`, gli altri come `remove`. Il numero di sequenza di un task nel feed è il maggiore tra il suo e quello del progetto. Le regole ammettono un solo salto, quindi la dipendenza è limitata. Il rovescio della medaglia: rinominare un progetto ritrasmette tutti i suoi task.

Lo stesso meccanismo copre l'**acquisto** di visibilità: chi viene aggiunto riceve i task esistenti.

**Claim e definizione.** Il cursore contiene l'impronta di: versione della definizione, versioni delle entità usate dalle regole a salto, `sub`, ruoli, tenant e configurazione del tenant. Se l'impronta non coincide la risposta è `410`: il client riparte senza `since` e sostituisce la copia a giro concluso.

## Cosa rivela un `remove`

Il server non sa se il client aveva già visto un record. Quindi emette `remove` per ogni record del tenant cambiato e non leggibile e per ogni tombstone del tenant, anche per record mai visti. Il client ignora le chiavi che non conosce.

Per non esporre gli ID (un UUIDv7 contiene l'ora di creazione) il `remove` porta solo `key`, un HMAC dell'ID con un segreto del server. Il client la salva accanto al record ricevuto con `upsert`. Restano visibili numero e momento delle modifiche altrui sull'entità, nello stesso tenant.

Il vantaggio è che le cancellazioni non richiedono di rivalutare le regole sui dati cancellati, cosa impossibile quando la cascata ha eliminato anche il progetto.

## Consistenza e paginazione

- La prima pagina fissa il limite `W`, il valore del contatore in quel momento. Le pagine successive restano entro `W`, ordinate per `(sequenza, id)`.
- Un record modificato durante la paginazione supera `W`: esce da questo giro e arriva nel successivo.
- Ogni pagina è letta da un solo snapshot, con le definizioni lette nello stesso snapshot.
- L'applicazione è idempotente: ripetere una pagina non crea errori.
- A fine giro (`more: false`) il feed ha coperto lo stato fino a `W`. I record con modifiche successive a `W` arrivano nel giro seguente.

## Conservazione delle cancellazioni

- `sync.tombstone_retention`, predefinito 30 giorni; la pulizia avviene all'avvio e poi ogni ora.
- Il server ricorda la sequenza più alta eliminata per ogni coppia entità e tenant. Un cursore incrementale precedente a tale sequenza riceve `410`. Senza tenant configurato vale il massimo per l’entità su tutti i tenant.
- La pulizia rimuove anche il contenuto dei record cancellati, oggi conservato senza limite.

Dopo un ripristino da backup, i client devono ripartire senza `since`. Il server risponde `410` se `Since` o `W` supera il contatore attuale.

## Test di accettazione

- Un client simulato applica le modifiche mentre scritture concorrenti, cascate e cambi di `members` avvengono e raggiunge lo stato della lettura completa dopo aver completato il giro che include le ultime modifiche.
- Nessun `upsert` di record non leggibili e, con il tenant configurato, nessun `remove` di altri tenant.
- Cambio di ruolo, di regola e cursore scaduto danno `410`.
- Le query usano gli indici su `change_seq` e sul campo di relazione (`EXPLAIN` senza `ANALYZE`).

## Fuori da questa fase

Notifiche in tempo reale, scritture offline con risoluzione dei conflitti (restano `If-Match` e `PUT` con ID del client), feed su più entità in una sola richiesta.

## Decisioni

1. Quando cambia un record collegato, i referenti vengono riemessi nel feed.
2. `remove` porta una chiave opaca, mai l'ID, anche per record mai visti dal client.
3. L'endpoint è disponibile per ogni entità leggibile, senza attivazione.
4. Le cancellazioni si conservano 30 giorni (configurabile).
