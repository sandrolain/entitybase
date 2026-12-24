# Regole di accesso

Le regole stanno in `rules`, dentro la definizione dell'entità, una per operazione: `read`, `create`, `update`, `delete`. Una regola assente o `null` nega l'operazione. `"public"` la apre anche agli anonimi e non è ammessa se è configurato il claim del tenant.

## Grammatica

```
regola     = and { "||" and }
and        = termine { "&&" termine }
termine    = "(" regola ")" | confronto
confronto  = operando ( "=" | "!=" | "<" | "<=" | ">" | ">=" | "contains" ) operando
operando   = campo | campo "." campo | "$old." campo | "$auth.sub" | "$auth.tenant" | "$auth.roles"
           | stringa | numero | true | false | null
```

- Non ci sono funzioni né negazione. Stringhe tra doppi apici, con gli escape JSON.
- In un confronto almeno un lato è un campo, tranne in due casi: `$auth.roles contains "x"` e `$auth.sub` o `$auth.tenant` confrontati con una stringa tramite `=` o `!=`.
- `contains` vuole a sinistra un campo array di scalari oppure `$auth.roles`.
- `$old.campo` è il valore prima della modifica ed è ammesso solo in `update`.
- Limiti: 2048 byte, 10 livelli di parentesi, 30 confronti. I numeri con valore assoluto da 2^63 in su sono rifiutati.

## Semantica

- Tipi diversi non sono mai uguali; `1` e `1.0` lo sono.
- Un campo assente vale `null`.
- Se `$auth.sub` o `$auth.tenant` mancano, il confronto è falso, anche con `!=`.
- `update` deve valere sia sul record prima della modifica sia su quello dopo.
- Per modificare o cancellare un record bisogna anche poterlo leggere.
- Un record non leggibile risponde `404`; leggibile ma non modificabile `403`.
- L'admin sul piano dati segue le stesse regole di chiunque.
- Con il tenant configurato ogni record è visibile solo al proprio tenant e gli anonimi sono rifiutati.

## Utenti e servizi

Il token di un servizio (`client_credentials`) di Authelia non contiene gruppi, quindi il servizio si indica per nome:

```json
"read": "owner = $auth.sub || members contains $auth.sub || $auth.sub = \"reminders\""
```

## Default dall'identità

`"defaults": { "owner": "$auth.sub" }` imposta il campo alla creazione; il client non può fornirlo. Vale anche `$auth.tenant`.

## Test

I test vengono eseguiti a ogni pubblicazione; se uno fallisce, la definizione è rifiutata anche con `force`.

```json
"tests": [
  {
    "name": "un altro utente non vede il record",
    "as": { "sub": "luca" },
    "record": { "owner": "anna" },
    "expect": { "read": false, "delete": false }
  },
  {
    "name": "membro del progetto collegato",
    "as": { "sub": "anna", "tenant": "t1" },
    "record": { "project_id": "p1" },
    "related": { "project_id": { "members": ["anna"] } },
    "expect": { "read": true }
  }
]
```

- `as`: `null` per l'anonimo, altrimenti `sub` con eventuali `roles` e `tenant`.
- `record`: per `create` è ciò che invierebbe il client, per le altre operazioni il record esistente.
- `changes`: la modifica applicata nel test di `update`.
- `record_tenant`: il tenant del record, se diverso da quello di `as`.
- `related`: record collegati usati dalle regole a un salto. Le chiavi devono
  essere relazioni `one`; ogni record di prova eredita il tenant di `record`.
  Sono validati solo i campi della destinazione letti dalle regole. Se manca
  una voce `related`, il riferimento non viene risolto e il confronto è falso.

## Campi collegati

Una regola può leggere un campo del record collegato con `relazione.campo`,
per esempio `order_id.owner_id = $auth.sub` o
`project_id.members contains $auth.sub`. La relazione deve avere `kind: "one"`.
Ogni operando può fare un solo salto. I percorsi collegati sono riservati alle
regole. `$old` accede ai campi locali e si usa in confronti separati dai salti.
Nei test, i record collegati si descrivono in `related` usando il nome della
relazione come chiave, per esempio `{"project_id":{"members":["anna"]}}`.
Sono temporanei: non restano nel database e non avanzano la sequenza delle
modifiche.

Il record collegato deve avere l'ID indicato e appartenere allo stesso tenant
del record valutato. Se il riferimento è assente, ha un tipo errato o non trova
un record nello stesso tenant, il confronto è falso anche con `!=` o
`= null`. Quando il record collegato esiste, i suoi valori seguono le stesse
regole di confronto JSON dei campi locali. La lettura del campo nella regola
non richiede che il chiamante possa leggere il record collegato.

In pubblicazione il campo collegato deve esistere e avere un tipo compatibile
con il confronto. Finché una regola usa quel campo, il campo deve conservare il
suo tipo, incluso quello degli elementi di un array. Un unico `apply` può
pubblicare insieme le entità coinvolte o rimuovere una dipendenza nello stesso
blocco in cui modifica il campo. Le versioni successive compatibili della
destinazione sono usate automaticamente. Nei test incorporati nella definizione
le altre entità partono senza record.

## Cestino

L'operazione `restore` autorizza elenco, ripristino e cancellazione definitiva dal cestino. Se la regola è assente, si usa `delete` sul documento cancellato. Con `"restore": null`, l'elenco è vuoto e le operazioni rispondono `404`. Il controllo si applica al record radice con le regole correnti. Per una regola a salto il record collegato può essere attivo o appartenere allo stesso gruppo nel cestino, anche in una cascata ciclica. Il filtro del cestino per tenant è attivo quando è configurato il claim tenant. La regola `read` decide se il record può essere mostrato dopo il ripristino.
