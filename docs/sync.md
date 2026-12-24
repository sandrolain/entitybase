# Sincronizzazione incrementale

L'endpoint `GET /api/v1/entities/{entity}/changes` mantiene una copia locale dei record che il chiamante può leggere. Non richiede una sessione lato server.

## Protocollo client

Senza `since`, il server avvia una sincronizzazione completa e restituisce solo `upsert` leggibili. Ogni elemento ha una `key` opaca da conservare insieme al record. Il client applica le operazioni in ordine: `upsert` inserisce o sostituisce per chiave, `remove` elimina la chiave se presente. Entrambe sono idempotenti.

Il client usa il `cursor` ricevuto per chiedere la pagina seguente finché `more` è `true`. La prima pagina fissa `W`, il valore del contatore in quel momento. Con `more: false` il giro ha coperto le modifiche fino a `W`. Le modifiche successive, compresi i record rinviati perché aggiornati durante il giro, arrivano nel giro seguente.

L'esempio prepara la copia in una mappa temporanea, vuota per una sincronizzazione completa e inizializzata dalla copia salvata per un giro incrementale. `saveSnapshot` salva mappa e cursore nella stessa transazione. Il chiamante sostituisce la copia in uso con il valore restituito a giro concluso.

```js
async function sync(entity, saved, saveSnapshot) {
  let since = saved?.cursor;
  let records = new Map(since ? saved.records : []);
  for (;;) {
    const url = new URL(`/api/v1/entities/${entity}/changes`, location.origin);
    url.searchParams.set("limit", "100");
    if (since) url.searchParams.set("since", since);

    const response = await fetch(url);
    if (response.status === 410 && since) {
      records = new Map();
      since = undefined;
      continue;
    }
    if (!response.ok) throw new Error(`sync failed: ${response.status}`);

    const page = await response.json();
    for (const change of page.changes) {
      if (change.op === "upsert") records.set(change.key, change.record);
      else if (change.op === "remove") records.delete(change.key);
    }
    since = page.cursor;
    if (!page.more) {
      const snapshot = { records, cursor: since };
      await saveSnapshot(entity, snapshot);
      return snapshot;
    }
  }
}
```

## Visibilità e `remove`

Ogni `upsert` contiene soltanto un record leggibile in quello snapshot. Se una modifica rende un record non leggibile, il feed emette `remove`. Una modifica a un record collegato con una regola a un salto, per esempio `project.members contains $auth.sub`, riemette anche i record che lo referenziano: il client riceve un `upsert` se ora li può leggere, altrimenti un `remove`. Anche gli spostamenti tra progetti seguono questa regola.

Le chiavi dei `remove` sono HMAC opachi dell'ID, non contengono l'ID e vanno confrontati solo con le chiavi salvate dal client. Il server non conosce la copia locale del client, quindi può inviare un `remove` per un record mai ricevuto. Il client ignora chiavi sconosciute. Con il tenant configurato, il feed limita i `remove` al tenant del chiamante. Senza questa configurazione il feed copre tutti i tenant, come le liste. Numero e momento dei cambiamenti possono essere osservabili anche quando il record non era mai stato visibile.

## Cancellazione e ripristino dal cestino

Una cancellazione produce `remove` per i client che avevano il record nella copia locale, anche quando il server ne conserva i dati nel cestino. Il ripristino produce una nuova modifica `upsert` con la stessa chiave opaca e lo stesso ID. La tombstone originale resta nel feed fino alla scadenza della retention di sync. Un giro già aperto che include la cancellazione continua a ricevere il `remove`. Se il ripristino è successivo alla finestra del giro, l’`upsert` arriva nel giro seguente. Quando entrambe le modifiche cadono nella stessa finestra, il client riceve prima `remove` e poi `upsert`. Il ripristino e la cancellazione definitiva rimuovono i dati e la scadenza del cestino dalle tombstone conservate. Per una cascata, ogni entità coinvolta riceve le proprie modifiche: il client deve applicare i feed delle entità interessate fino a `more: false`. Se la regola o il tenant non rendono leggibile il record ripristinato, il feed continua a emettere `remove` o non lo include nella sincronizzazione completa.

## Quando ripartire

Una risposta `410 Gone` significa che il cursore non descrive più la stessa vista oppure che parte della cronologia necessaria è stata eliminata. Succede quando cambiano subject, ruoli, tenant/configurazione tenant, definizione dell'entità o versione di un'entità usata da una regola a salto; succede anche quando il cursore precede le tombstone eliminate per l’entità e il tenant del chiamante oppure supera il contatore attuale. Il client avvia una sincronizzazione completa senza `since` e sostituisce la copia a giro concluso.

Le tombstone sono conservate per 30 giorni per impostazione predefinita (`sync.tombstone_retention`). Dopo la pulizia, un client rimasto offline abbastanza a lungo riceve `410` e deve ricostruire la copia. Un errore `403` indica invece che il chiamante non può leggere l'entità; non è un cursore da riprovare.

Il ripristino rigenera il segreto di sincronizzazione. I cursori precedenti al ripristino ricevono `410 Gone` e anche le chiavi opache dei record cambiano. Il client scarta il cursore, avvia una sincronizzazione completa senza `since` e sostituisce la copia a giro concluso. Un cursore malformato riceve `400 Bad Request`.

## Backup e ripristino

Esegui `entitybase backup <file>` anche con il server acceso. Il comando produce un'istantanea SQLite consistente in un nuovo file con permessi `0600` e rifiuta una destinazione già esistente.

A server spento, esegui `entitybase restore <file>`. Il comando valida il backup, conserva il database precedente in `entitybase.db.bak` nella cartella dati e installa il database ripristinato. Ogni ripristino conserva come `.bak` il database immediatamente precedente. Entrambi i comandi accettano `--config` e usano la stessa configurazione della cartella dati di `serve`.

La sincronizzazione completa è soggetta agli stessi permessi e ai limiti di pagina. `expand` non è supportato dall'endpoint.
