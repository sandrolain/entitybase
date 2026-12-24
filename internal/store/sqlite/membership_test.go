package sqlite

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

func TestMembershipEquivalenceAndPlan(t *testing.T) {
	ctx := context.Background()
	db := membershipDB(t)
	schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "nested.values", Kind: "array"}, {Name: "needle", Kind: "string"}}}
	raw := []byte(`{"name":"items","indexes":["nested.values"],"schema":{"type":"object","properties":{"nested":{"type":"object","properties":{"values":{"type":"array","items":{"type":"number"}}}},"needle":{"type":"string"}}}}`)
	requireMembershipOK(t, db.WithTx(ctx, func(tx store.Tx) error {
		// Simulate data published before the derived index was available.
		if _, err := tx.PublishEntity(ctx, schema, raw, "v1", ""); err != nil {
			return err
		}
		for i, data := range []string{
			`{"nested":{"values":[1,1.0,1e0,1.0]},"needle":"1"}`,
			`{"nested":{"values":[true]},"needle":"1"}`,
			`{"nested":{"values":["1","\u0031"]},"needle":"1"}`,
			`{"nested":{"values":[1.25,9007199254740993]},"needle":"x"}`,
			`{"nested":{"values":[]}}`, `{"nested":{"values":null}}`,
			`{"nested":{"values":{"0":1}}}`, `{}`,
			`{"nested":{"values":[1, true, "1"]},"needle":"1"}`,
		} {
			tenant := "a"
			if i == 8 {
				tenant = "b"
			}
			if err := tx.InsertRecord(ctx, schema.Name, store.Record{ID: fmt.Sprint(i), TenantID: tenant, Data: []byte(data)}); err != nil {
				return err
			}
		}
		return nil
	}))

	parseRule := func(literal string) *query.Rule {
		t.Helper()
		def, err := registry.Parse(fmt.Appendf(slices.Clone(raw[:len(raw)-1]), `,"rules":{"read":%q}}`, "nested.values contains "+literal))
		requireMembershipOK(t, err)
		rule, _, _ := def.Rule("read")
		return rule
	}
	type expectation struct {
		find store.FindQuery
		ids  []string
	}
	var cases []expectation
	for _, tenant := range []string{"", "a", "b"} {
		for _, sample := range []struct {
			literal string
			value   any
			matches []string
		}{
			{`1`, 1, []string{"0", "8"}},
			{`true`, true, []string{"1", "8"}},
			{`"1"`, "1", []string{"2", "8"}},
			{`1.25`, 1.25, []string{"3"}},
			{`9007199254740993`, int64(9007199254740993), []string{"3"}},
			{`9007199254740992`, int64(9007199254740992), nil},
		} {
			rule := parseRule(sample.literal)
			want := slices.DeleteFunc(slices.Clone(sample.matches), func(id string) bool {
				return tenant == "a" && id == "8" || tenant == "b" && id != "8"
			})
			cases = append(cases,
				expectation{store.FindQuery{Schema: schema, Access: &store.Access{Tenant: tenant}, Filter: &query.Filter{Field: "nested.values", Op: "contains", Value: sample.value}}, want},
				expectation{store.FindQuery{Schema: schema, Access: &store.Access{Tenant: tenant, Rule: rule}}, want},
			)
		}
	}
	rule := parseRule("$auth.sub")
	cases = append(cases, expectation{store.FindQuery{Schema: schema, Access: &store.Access{Subject: "1", Rule: rule}}, []string{"2", "8"}})
	check := func() {
		t.Helper()
		for _, tc := range cases {
			membershipMatches(t, db, tc.find, tc.ids...)
		}
	}
	check()
	_, err := catalog.New(ctx, db, true)
	requireMembershipOK(t, err)
	check()
	for _, tenant := range []string{"", "a"} {
		c := compiler{ctx: ctx, db: db.reader, tenant: tenant}
		where, args, err := c.compileFilter(schema, &query.Filter{Field: "nested.values", Op: "contains", Value: 1})
		requireMembershipOK(t, err)
		checkMembershipPlan(t, db, where, args, tenant)
		rule := parseRule("true")
		where, args, err = c.compileAccess(schema, &store.Access{Tenant: tenant, Rule: rule}, nil)
		requireMembershipOK(t, err)
		checkMembershipPlan(t, db, where, args, tenant)
	}
	requireMembershipOK(t, db.WithTx(ctx, func(tx store.Tx) error { return tx.SyncIndexes(ctx, schema) }))
	var count int
	requireMembershipOK(t, db.reader.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name GLOB ?", membershipPrefix(schema.Name)+"*").Scan(&count))
	if count != 0 {
		t.Fatalf("found %d obsolete membership objects", count)
	}
	check()
}

func checkMembershipPlan(t *testing.T, db *DB, where string, args []any, tenant string) {
	t.Helper()
	rows, err := db.reader.QueryContext(context.Background(), "EXPLAIN QUERY PLAN SELECT id FROM ent_items WHERE "+where, args...)
	requireMembershipOK(t, err)
	defer func() { requireMembershipOK(t, rows.Close()) }()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		requireMembershipOK(t, rows.Scan(&id, &parent, &unused, &detail))
		fmt.Fprintln(&plan, detail)
	}
	requireMembershipOK(t, rows.Err())
	constraints := "kind=? AND value=?"
	if tenant != "" {
		constraints += " AND tenant_id=?"
	}
	if !strings.Contains(plan.String(), "SEARCH item USING COVERING INDEX "+membershipName("items", "lookup_nested.values")+" ("+constraints+")") ||
		!strings.Contains(plan.String(), "SEARCH ent_items USING") ||
		strings.Contains(plan.String(), "VIRTUAL TABLE") {
		t.Fatalf("unexpected membership plan:\n%s", plan.String())
	}
}

func TestMembershipMutationAndTrash(t *testing.T) {
	ctx := context.Background()
	db := membershipDB(t)
	root := store.EntitySchema{Name: "roots", TenantScoped: true, TrashRetention: time.Hour,
		Fields: []store.Field{{Name: "tags", Kind: "array"}}, Indexes: [][]string{{"tags"}}}
	child := store.EntitySchema{Name: "children", TenantScoped: true, TrashRetention: time.Hour,
		Fields: []store.Field{{Name: "root", Kind: "string"}, {Name: "refs", Kind: "array"}}, Indexes: [][]string{{"root"}},
		Relations: map[string]store.Relation{"root": {Entity: "roots", Kind: "one", OnDelete: "cascade"}, "refs": {Entity: "targets", Kind: "many", OnDelete: "restrict"}}}
	rec := func(id, tenant, data string) store.Record {
		return store.Record{ID: id, TenantID: tenant, Data: []byte(data), Revision: 1, SchemaVersion: 1}
	}
	r := rec("root", "a", `{"tags":["before"]}`)
	mutate := func(fn func(store.Tx) error) { t.Helper(); requireMembershipOK(t, db.WithTx(ctx, fn)) }
	mutate(func(tx store.Tx) error {
		for _, item := range []struct {
			schema store.EntitySchema
			raw    string
		}{
			{root, `{"name":"roots","schema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string"}}}},"indexes":["tags"]}`},
			{child, `{"name":"children","schema":{"type":"object","properties":{"root":{"type":"string"},"refs":{"type":"array","items":{"type":"string"}}}},"relations":{"root":{"entity":"roots","kind":"one","onDelete":"cascade"},"refs":{"entity":"targets","kind":"many"}}}`},
			{store.EntitySchema{Name: "targets", TenantScoped: true}, `{"name":"targets","schema":{"type":"object","properties":{}}}`},
		} {
			if _, err := tx.PublishEntity(ctx, item.schema, []byte(item.raw), "v1", ""); err != nil {
				return err
			}
		}
		for _, item := range []struct {
			name string
			r    store.Record
		}{{root.Name, r}, {child.Name, rec("child", "a", `{"root":"root","refs":["target"]}`)},
			{child.Name, rec("other", "b", `{"root":"root","refs":["target"]}`)},
			{"targets", rec("target", "a", `{}`)}} {
			if err := tx.InsertRecord(ctx, item.name, item.r); err != nil {
				return err
			}
		}
		return nil
	})
	contains := func(s store.EntitySchema, tenant, field, value string, ids ...string) {
		t.Helper()
		membershipMatches(t, db, store.FindQuery{Schema: s, Access: &store.Access{Tenant: tenant},
			Filter: &query.Filter{Field: field, Op: "contains", Value: value}}, ids...)
	}
	contains(root, "a", "tags", "before", "root")
	contains(child, "a", "refs", "target", "child")
	contains(child, "b", "refs", "target", "other")
	rule, err := query.ParseRule(`tags contains "after"`)
	requireMembershipOK(t, err)
	access := &store.Access{Tenant: "a", Rule: rule}
	mutate(func(tx store.Tx) error {
		r.Data = []byte(`{"tags":["after"]}`)
		matched, err := tx.MatchProposed(ctx, root, "a", r.Data, access, nil)
		if err != nil || !matched {
			return fmt.Errorf("proposed data match: %t, %w", matched, err)
		}
		return tx.UpdateRecord(ctx, root.Name, r, 1)
	})
	contains(root, "a", "tags", "before")
	contains(root, "a", "tags", "after", "root")
	related, err := query.ParseRule(`root.tags contains "after"`)
	requireMembershipOK(t, err)
	membershipMatches(t, db, store.FindQuery{Schema: child, Access: &store.Access{Rule: related}}, "child")
	mutate(func(tx store.Tx) error { return tx.DeleteRecord(ctx, root, r.ID, 2) })
	contains(root, "a", "tags", "after")
	contains(child, "a", "refs", "target")
	contains(child, "b", "refs", "target", "other")
	// Checking the support table directly catches orphaned entries even when
	// the live SELECT cannot return the deleted entity.
	var count int
	requireMembershipOK(t, db.reader.QueryRowContext(ctx, "SELECT count(*) FROM "+
		quote(membershipName(child.Name, "table_refs"))+" WHERE tenant_id='a'").Scan(&count))
	if count != 0 {
		t.Fatalf("found %d entries for cascaded child", count)
	}
	mutate(func(tx store.Tx) error {
		q := store.TrashQuery{Schema: root, Tenant: "a", Access: access}
		page, err := tx.ListTrash(ctx, q)
		if err != nil || len(page.Roots) != 1 {
			return fmt.Errorf("trash rule: %v, %w", page, err)
		}
		return tx.RestoreTrash(ctx, q, page.Roots[0].GroupID)
	})
	contains(root, "a", "tags", "after", "root")
	contains(child, "a", "refs", "target", "child")
}

func membershipDB(t *testing.T) *DB {
	t.Helper()
	db := factory(t)
	t.Cleanup(func() { requireMembershipOK(t, db.Close()) })
	return db
}

func requireMembershipOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func membershipMatches(t *testing.T, db *DB, q store.FindQuery, want ...string) {
	t.Helper()
	q.Sort = []query.SortKey{{Field: "id"}}
	page, err := db.Find(context.Background(), q)
	requireMembershipOK(t, err)
	var got []string
	for _, r := range page.Records {
		got = append(got, r.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("matches for %+v: %v, want %v", q, got, want)
	}
}
