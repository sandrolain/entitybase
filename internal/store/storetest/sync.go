package storetest

import (
	"context"
	"maps"
	"testing"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

func syncTests(t *testing.T, f Factory) {
	t.Helper()
	db := f(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { must(db.Close()) })
	projects := store.EntitySchema{Name: "projects", TenantScoped: true}
	tasks := store.EntitySchema{
		Name: "tasks", TenantScoped: true,
		Fields:  []store.Field{{Name: "project", Kind: "string"}, {Name: "review", Kind: "string"}},
		Indexes: [][]string{{"project"}, {"review"}},
		Relations: map[string]store.Relation{
			"project": {Entity: "projects", Kind: "one", OnDelete: "cascade"},
			"review":  {Entity: "projects", Kind: "one", OnDelete: "cascade"},
		},
	}
	write := func(fn func(store.Tx)) {
		t.Helper()
		must(db.WithTx(ctx, func(tx store.Tx) error { fn(tx); return nil }))
	}
	insert := func(tx store.Tx, entity, id, tenant, data string) {
		t.Helper()
		must(tx.InsertRecord(ctx, entity, store.Record{ID: id, TenantID: tenant, Data: []byte(data)}))
	}
	write(func(tx store.Tx) {
		_, err := tx.PublishEntity(ctx, projects, []byte(`{}`), "projects", "")
		must(err)
		_, err = tx.PublishEntity(ctx, tasks, []byte(`{"relations":{"project":{"entity":"projects","kind":"one","onDelete":"cascade"},"review":{"entity":"projects","kind":"one","onDelete":"cascade"}}}`), "tasks", "")
		must(err)
		insert(tx, "projects", "p", "a", `{"members":["alice"]}`)
		insert(tx, "projects", "r", "a", `{"members":[]}`)
		insert(tx, "projects", "q", "b", `{"members":["alice"]}`)
		insert(tx, "tasks", "a", "a", `{"project":"p","review":"r"}`)
		insert(tx, "tasks", "b", "a", `{"project":"p","review":"r"}`)
		insert(tx, "tasks", "hidden", "a", `{"review":"r"}`)
		insert(tx, "tasks", "foreign", "b", `{"project":"q"}`)
		insert(tx, "tasks", "deleted-before", "a", `{}`)
		must(tx.DeleteRecord(ctx, tasks, "deleted-before", 0))
	})
	rule, err := query.ParseRule(`project.members contains $auth.sub || review.members contains $auth.sub`)
	must(err)
	q := store.ChangesQuery{Schema: tasks, Tenant: "a", Access: &store.Access{Tenant: "a", Subject: "alice", Rule: rule}, Limit: 1}
	pageIn := func(view store.ReadSnapshot, q store.ChangesQuery) store.ChangesPage {
		t.Helper()
		page, err := view.ListChanges(ctx, q)
		must(err)
		return page
	}
	read := func(q store.ChangesQuery) (page store.ChangesPage) {
		t.Helper()
		must(db.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
			page = pageIn(view, q)
			return nil
		}))
		return page
	}
	change := func(tx store.Tx, entity, id, data string) {
		t.Helper()
		r, err := tx.GetRecord(ctx, entity, id)
		must(err)
		r.Data = []byte(data)
		must(tx.UpdateRecord(ctx, entity, r, r.Revision))
	}
	client := map[string]string{}
	apply := func(page store.ChangesPage, want string) {
		t.Helper()
		var got string
		for _, entry := range page.Changes {
			if entry.Record == nil {
				delete(client, entry.ID)
				got += "-" + entry.ID + ","
			} else {
				if entry.Record.ID != entry.ID || entry.Record.Seq > entry.Seq {
					t.Fatalf("invalid record or effective sequence: %+v", entry)
				}
				client[entry.ID] = string(entry.Record.Data)
				got += "+" + entry.ID + ","
			}
		}
		if got != want {
			t.Fatalf("page %q, want %q (W=%d)", got, want, page.W)
		}
	}
	first := read(q)
	apply(first, "+a,")
	if !first.More || first.W != 9 {
		t.Fatalf("unexpected first page: %+v", first)
	}
	q.W, q.After = first.W, first.Changes[0].ChangePosition
	second := read(q)
	apply(second, "+b,")
	if second.More || second.W != first.W {
		t.Fatalf("unexpected second page: %+v", second)
	}
	q.Since, q.W, q.After = second.W, 0, store.ChangePosition{}

	write(func(tx store.Tx) { change(tx, "projects", "p", `{"members":[]}`) })
	must(db.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		if _, err := view.GetEntity(ctx, tasks.Name); err != nil {
			return err
		}
		write(func(tx store.Tx) { change(tx, "projects", "r", `{"members":["alice"]}`) })
		fixed := pageIn(view, q)
		apply(fixed, "-a,")
		if fixed.W != 10 || fixed.Changes[0].Seq != 10 || !fixed.More {
			t.Fatalf("snapshot did not retain the pre-commit window: %+v", fixed)
		}
		q.W, q.After = fixed.W, fixed.Changes[0].ChangePosition
		return nil
	}))
	deferred := read(q)
	apply(deferred, "")
	if deferred.More || deferred.W != q.W {
		t.Fatalf("entries above W must be deferred: %+v", deferred)
	}

	q.Since, q.W, q.After, q.Limit = second.W, 0, store.ChangePosition{}, 2
	gained := read(q)
	apply(gained, "+a,+b,")
	if gained.W != 11 || !gained.More || gained.Changes[0].Seq != 11 || gained.Changes[1].Seq != 11 {
		t.Fatalf("unexpected shared relation sequence: %+v", gained)
	}
	// The older project candidate is below this position, but the
	// review candidate moves both tasks past it at sequence 11.
	overlap := q
	overlap.W, overlap.After, overlap.Limit = gained.W, store.ChangePosition{Seq: 10, ID: "b"}, 3
	overlapping := read(overlap)
	apply(overlapping, "+a,+b,+hidden,")
	for _, entry := range overlapping.Changes {
		if entry.Seq != 11 {
			t.Fatalf("expected maximum dependency sequence, got %+v", entry)
		}
	}
	q.W, q.After = gained.W, gained.Changes[1].ChangePosition
	last := read(q)
	apply(last, "+hidden,")
	if last.More || last.Changes[0].Seq != 11 {
		t.Fatalf("unexpected last entry at tied sequence: %+v", last)
	}

	write(func(tx store.Tx) {
		change(tx, "tasks", "a", `{}`)
		insert(tx, "tasks", "never-seen", "a", `{}`)
		must(tx.DeleteRecord(ctx, tasks, "never-seen", 0))
		must(tx.DeleteRecord(ctx, tasks, "foreign", 0))
		must(tx.DeleteRecord(ctx, projects, "r", 0))
		insert(tx, "tasks", "new", "a", `{"project":"p"}`)
		change(tx, "projects", "p", `{"members":["alice"]}`)
	})
	q.Since, q.W, q.After, q.Limit = last.W, 0, store.ChangePosition{}, 20
	bounded := q
	bounded.W = last.W + 2
	apply(read(bounded), "-a,")
	final := read(q)
	apply(final, "-a,-never-seen,-b,-hidden,+new,")
	if final.More {
		t.Fatalf("unexpected continuation: %+v", final)
	}
	want := map[string]string{}
	normal, err := db.Find(ctx, store.FindQuery{Schema: tasks, Access: q.Access})
	must(err)
	for _, record := range normal.Records {
		want[record.ID] = string(record.Data)
	}
	if !maps.Equal(client, want) {
		t.Fatalf("client %v differs from regular read %v", client, want)
	}
	q.Access = &store.Access{Deny: true}
	apply(read(q), "-a,-never-seen,-b,-hidden,-new,")
	q.Since = 0
	apply(read(q), "")
	q.Tenant = ""
	apply(read(q), "")
}

func CheckSyncState(t *testing.T, db store.Store) [32]byte {
	t.Helper()
	ctx := context.Background()
	var state store.SyncState
	err := db.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		var err error
		state, err = view.GetSyncState(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if state.HMACSecret == ([32]byte{}) {
		t.Fatal("missing sync secret")
	}
	return state.HMACSecret
}
