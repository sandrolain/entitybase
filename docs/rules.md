# Regole di accesso

Le regole stanno in `rules`, dentro la definizione dell'entità, una per operazione: `read`, `create`, `update`, `delete`. Una regola assente o `null` nega l'operazione. `"public"` la apre anche agli anonimi e non è ammessa se è configurato il claim del tenant.

## Grammatica

```
regola     = and { "||" and }
and        = termine { "&&" termine }
termine    = "(" regola ")" | confronto
confronto  = operando ( "=" | "!=" | "<" | "<=" | ">" | ">=" | "contains" ) operando
operando   = campo | "$old." campo | "$auth.sub" | "$auth.tenant" | "$auth.roles"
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
  }
]
```

- `as`: `null` per l'anonimo, altrimenti `sub` con eventuali `roles` e `tenant`.
- `record`: per `create` è ciò che invierebbe il client, per le altre operazioni il record esistente.
- `changes`: la modifica applicata nel test di `update`.
- `record_tenant`: il tenant del record, se diverso da quello di `as`.
