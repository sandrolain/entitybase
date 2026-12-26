package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

func entityTests(t *testing.T, f Factory) {
	t.Run("delete relations", func(t *testing.T) { deleteRelationTests(t, f) })
	t.Run("pagination regressions", func(t *testing.T) { paginationRegressions(t, f) })
	t.Run("compound and unique indexes", func(t *testing.T) { uniqueIndexTests(t, f) })
	t.Helper()
	t.Run("catalog records and queries", func(t *testing.T) {
		ctx := context.Background()
		s := f(t)
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
		schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "n", Kind: "integer"}, {Name: "label", Kind: "string"}, {Name: "flag", Kind: "boolean"}, {Name: "tags", Kind: "array"}, {Name: "scores", Kind: "array"}}, Indexes: [][]string{{"n"}, {"label"}}}
		tx := func(fn func(store.Tx) error) {
			t.Helper()
			if err := s.WithTx(ctx, fn); err != nil {
				t.Fatal(err)
			}
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		check := func(got, want any) {
			t.Helper()
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %#v, want %#v", got, want)
			}
		}
		tx(func(w store.Tx) error {
			v, e := w.PublishEntity(ctx, schema, []byte(`{"one":1}`), "hash", "author")
			must(e)
			check(v, 1)
			entity, e := w.GetEntity(ctx, schema.Name)
			must(e)
			check(entity.Version, 1)
			return nil
		})
		data := []string{`{"n":9007199254740993,"label":"a","flag":true,"tags":["blue","red"],"scores":[2,4]}`, `{"n":9007199254740992,"label":"a","flag":false,"tags":["green"],"scores":[3]}`, `{"n":null,"label":"b"}`, `{"label":"b"}`, `{"n":1,"label":"x'; DROP TABLE items; --"}`, `{"n":true,"label":"a","flag":1}`, `{"n":1,"label":"a"}`}
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		tx(func(w store.Tx) error {
			for i, d := range data {
				must(w.InsertRecord(ctx, schema.Name, store.Record{ID: fmt.Sprint(i), Revision: 1, SchemaVersion: 1, Data: []byte(d), CreatedAt: now.Add(time.Duration(i)), UpdatedAt: now}))
			}
			r, e := w.GetRecord(ctx, schema.Name, "0")
			must(e)
			check(string(r.Data), data[0])
			check(errors.Is(w.UpdateRecord(ctx, schema.Name, r, 2), store.ErrConflict), true)
			check(errors.Is(w.DeleteRecord(ctx, schema, "0", 2), store.ErrConflict), true)
			check(errors.Is(w.DeleteRecord(ctx, schema, "missing", 0), store.ErrNotFound), true)
			must(w.SetRecordInvalid(ctx, schema.Name, "0", 2))
			r, e = w.GetRecord(ctx, schema.Name, "0")
			must(e)
			check(r.InvalidSince, 2)
			r.InvalidSince = 0
			must(w.UpdateRecord(ctx, schema.Name, r, 1))
			r, e = w.GetRecord(ctx, schema.Name, "0")
			must(e)
			check(r.Revision, 2)
			check(r.InvalidSince, 0)
			var count int
			must(w.ScanRecords(ctx, schema.Name, func(r store.Record) error { count++; return nil }))
			check(count, len(data))
			return nil
		})
		r, e := s.GetRecord(ctx, schema.Name, "0")
		must(e)
		check(r.Revision, 2)
		ids := func(p store.Page) []string {
			out := []string{}
			for _, r := range p.Records {
				out = append(out, r.ID)
			}
			return out
		}
		for _, tc := range []struct {
			filter string
			want   []string
		}{
			{`{"field":"n","op":"eq","value":9007199254740993}`, []string{"0"}},
			{`{"field":"n","op":"eq","value":9007199254740993.0}`, []string{"0"}},
			{`{"field":"n","op":"ne","value":1}`, []string{"0", "1", "2", "3"}},
			{`{"field":"n","op":"lt","value":2}`, []string{"4", "6"}},
			{`{"field":"n","op":"lte","value":1}`, []string{"4", "6"}},
			{`{"field":"n","op":"gt","value":9007199254740992}`, []string{"0"}},
			{`{"field":"n","op":"gte","value":9007199254740992}`, []string{"0", "1"}},
			{`{"field":"n","op":"in","value":[1,9007199254740993]}`, []string{"0", "4", "6"}},
			{`{"field":"n","op":"eq","value":null}`, []string{"2", "3"}},
			{`{"field":"n","op":"ne","value":null}`, []string{"0", "1", "4", "5", "6"}},
			{`{"field":"flag","op":"eq","value":true}`, []string{"0"}},
			{`{"field":"flag","op":"eq","value":false}`, []string{"1"}},
			{`{"field":"label","op":"eq","value":"x'; DROP TABLE items; --"}`, []string{"4"}},
			{`{"field":"tags","op":"contains","value":"blue"}`, []string{"0"}},
			{`{"field":"scores","op":"contains","value":3}`, []string{"1"}},
			{`{"field":"scores","op":"contains","value":3.0}`, []string{"1"}},
			{`{"and":[{"field":"label","op":"eq","value":"a"},{"or":[{"field":"n","op":"eq","value":1},{"field":"flag","op":"eq","value":true}]}]}`, []string{"0", "6"}},
		} {
			t.Run(tc.filter, func(t *testing.T) {
				filter, e := query.ParseFilter([]byte(tc.filter))
				if e != nil {
					t.Fatal(e)
				}
				p, e := s.Find(ctx, store.FindQuery{Schema: schema, Filter: filter, Sort: []query.SortKey{{Field: "id"}}, Count: true})
				if e != nil {
					t.Fatal(e)
				}
				if !reflect.DeepEqual(ids(p), tc.want) || p.Total == nil || *p.Total != len(tc.want) {
					t.Fatalf("got IDs %v and total %v, want %v", ids(p), p.Total, tc.want)
				}
			})
		}
		defaultPage, e := s.Find(ctx, store.FindQuery{Schema: schema})
		must(e)
		check(ids(defaultPage), []string{"6", "5", "4", "3", "2", "1", "0"})
		check(defaultPage.Total == nil, true)
		for _, sort := range [][]query.SortKey{nil, {{Field: "label"}, {Field: "n", Desc: true}}, {{Field: "n"}, {Field: "label", Desc: true}}, {{Field: "n", Desc: true}, {Field: "label"}}} {
			q := store.FindQuery{Schema: schema, Sort: sort, Limit: 200, Count: true}
			full, e := s.Find(ctx, q)
			must(e)
			check(*full.Total, len(data))
			check(full.NextCursor, "")
			q.Limit = 2
			var got []string
			for i := 0; i <= len(data); i++ {
				p, e := s.Find(ctx, q)
				must(e)
				check(*p.Total, len(data))
				got = append(got, ids(p)...)
				if p.NextCursor == "" {
					break
				}
				q.Cursor = p.NextCursor
			}
			check(got, ids(full))
		}
		q := store.FindQuery{Schema: schema, Limit: 2}
		p, e := s.Find(ctx, q)
		must(e)
		q.Cursor = p.NextCursor
		q.Sort = []query.SortKey{{Field: "n"}}
		_, e = s.Find(ctx, q)
		check(errors.Is(e, store.ErrInvalidCursor), true)
		q.Cursor = "???"
		_, e = s.Find(ctx, q)
		check(errors.Is(e, store.ErrInvalidCursor), true)
		q.Cursor = ""
		q.Sort = []query.SortKey{{Field: "unknown"}}
		_, e = s.Find(ctx, q)
		check(e != nil, true)
		q.Sort = nil
		q.Filter = &query.Filter{Field: "label'; --", Op: "eq", Value: json.Number("1")}
		_, e = s.Find(ctx, q)
		check(e != nil, true)
		tx(func(w store.Tx) error {
			schema.Indexes = [][]string{{"flag"}}
			v, e := w.PublishEntity(ctx, schema, []byte(`{"two":2}`), "new", "author")
			must(e)
			check(v, 2)
			must(w.SetEntityStatus(ctx, schema.Name, "disabled"))
			return w.DeleteRecord(ctx, schema, "0", 0)
		})
		_, e = s.GetRecord(ctx, schema.Name, "0")
		check(errors.Is(e, store.ErrNotFound), true)
		list, e := s.ListEntities(ctx)
		must(e)
		check(len(list), 1)
		check(list[0].Version, 2)
		check(list[0].Status, "disabled")
		old, e := s.GetEntityVersion(ctx, schema.Name, 1)
		must(e)
		check(old.Hash, "hash")
		check(old.Author, "author")
		check(string(old.Definition), `{"one":1}`)
		current, e := s.GetEntity(ctx, schema.Name)
		must(e)
		check(current.Version, 2)
		failure := errors.New("rollback")
		e = s.WithTx(ctx, func(w store.Tx) error {
			_, e := w.PublishEntity(ctx, schema, []byte("{}"), "rollback", "author")
			must(e)
			_, e = w.PublishEntity(ctx, store.EntitySchema{Name: "new_entity"}, []byte("{}"), "rollback", "author")
			must(e)
			return failure
		})
		check(errors.Is(e, failure), true)
		current, e = s.GetEntity(ctx, schema.Name)
		must(e)
		check(current.Version, 2)
		_, e = s.GetEntity(ctx, "new_entity")
		check(errors.Is(e, store.ErrNotFound), true)
		tx(func(w store.Tx) error {
			_, e := w.PublishEntity(ctx, store.EntitySchema{Name: "new_entity"}, []byte("{}"), "hash", "author")
			return e
		})
	})
}

func uniqueIndexTests(t *testing.T, f Factory) {
	t.Helper()
	ctx := context.Background()
	s := f(t)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	probeTests := []struct {
		name   string
		unique [][]string
		rows   []struct{ id, tenant, data string }
		want   bool
	}{
		{"other tenant duplicates", [][]string{{"first"}}, []struct{ id, tenant, data string }{{"a", "other", `{"first":"x"}`}, {"b", "other", `{"first":"x"}`}}, true},
		{"own duplicates only", [][]string{{"first"}}, []struct{ id, tenant, data string }{{"a", "current", `{"first":"x"}`}, {"b", "current", `{"first":"x"}`}}, false},
		{"no duplicates", [][]string{{"first"}}, []struct{ id, tenant, data string }{{"a", "other", `{"first":"x"}`}, {"b", "other", `{"first":"y"}`}}, false},
		{"same value in different tenants", [][]string{{"first"}}, []struct{ id, tenant, data string }{{"a", "current", `{"first":"x"}`}, {"b", "other", `{"first":"x"}`}}, false},
		{"empty and null tenant duplicates", [][]string{{"first"}}, []struct{ id, tenant, data string }{{"a", "", `{"first":"x"}`}, {"b", "", `{"first":"x"}`}}, true},
		{"second unique constraint only", [][]string{{"first"}, {"second"}}, []struct{ id, tenant, data string }{{"a", "other", `{"first":"a","second":"x"}`}, {"b", "other", `{"first":"b","second":"x"}`}}, true},
	}
	for i, tc := range probeTests {
		name := fmt.Sprintf("unique_probe_%d", i)
		fields := []store.Field{{Name: "first", Kind: "string"}, {Name: "second", Kind: "string"}}
		legacyProbe := store.EntitySchema{Name: name, TenantScoped: true, Fields: fields}
		candidateProbe := legacyProbe
		candidateProbe.Unique = tc.unique
		if err := s.WithTx(ctx, func(tx store.Tx) error {
			if _, err := tx.PublishEntity(ctx, legacyProbe, []byte(`{}`), "probe", ""); err != nil {
				return err
			}
			for _, row := range tc.rows {
				if err := tx.InsertRecord(ctx, name, store.Record{ID: row.id, TenantID: row.tenant, Data: []byte(row.data), SchemaVersion: 1}); err != nil {
					return err
				}
			}
			got, err := tx.HasUniqueDuplicatesOutsideTenant(ctx, candidateProbe, "current")
			if err == nil && got != tc.want {
				t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	schema := store.EntitySchema{Name: "unique_items", TenantScoped: true, Fields: []store.Field{{Name: "group", Kind: "string"}, {Name: "code", Kind: "integer"}, {Name: "optional", Kind: "string"}}, Indexes: [][]string{{"group", "code"}}, Unique: [][]string{{"group", "code"}, {"optional"}}}
	// Legacy data can contain duplicates before a unique constraint is published.
	legacy := store.EntitySchema{Name: "legacy_unique", TenantScoped: true, Fields: []store.Field{{Name: "group", Kind: "string"}, {Name: "code", Kind: "integer"}}}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, legacy, []byte(`{}`), "old", ""); err != nil {
			return err
		}
		for _, id := range []string{"x", "y"} {
			if err := tx.InsertRecord(ctx, "legacy_unique", store.Record{ID: id, TenantID: "tenant", Data: []byte(`{"group":"dup","code":1}`), SchemaVersion: 1}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	candidate := legacy
	candidate.Unique = [][]string{{"group", "code"}}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		groups, err := tx.FindUniqueDuplicates(ctx, candidate, 20, nil)
		if err != nil {
			return err
		}
		if len(groups) != 1 || !reflect.DeepEqual(groups[0].IDs, []string{"x", "y"}) {
			t.Fatalf("duplicate scan: %#v", groups)
		}
		tenant := "tenant"
		groups, err = tx.FindUniqueDuplicates(ctx, candidate, 20, &tenant)
		if err == nil && len(groups) == 1 {
			sort.Strings(groups[0].IDs)
		}
		if err != nil || len(groups) != 1 || !reflect.DeepEqual(groups[0].IDs, []string{"x", "y"}) {
			t.Fatalf("tenant duplicate scan: %#v %v", groups, err)
		}
		other := "other"
		groups, err = tx.FindUniqueDuplicates(ctx, candidate, 20, &other)
		if err != nil || len(groups) != 0 {
			t.Fatalf("other tenant duplicate scan: %#v %v", groups, err)
		}
		empty := ""
		groups, err = tx.FindUniqueDuplicates(ctx, candidate, 20, &empty)
		if err != nil || len(groups) != 0 {
			t.Fatalf("empty tenant duplicate scan: %#v %v", groups, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := s.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte(`{"name":"unique_items","schema":{"type":"object","properties":{"group":{"type":"string"},"code":{"type":"integer"},"optional":{"type":"string"}}},"unique":[["group","code"],["optional"]]}`), "h", ""); err != nil {
			return err
		}
		dup, err := tx.FindUniqueDuplicates(ctx, schema, 20, nil)
		if err != nil || len(dup) != 0 {
			t.Fatalf("fresh duplicates: %#v %v", dup, err)
		}
		docs := []struct{ id, tenant, data string }{{"a", "t1", `{"group":"g","code":1}`}, {"b", "t1", `{"group":"g","code":2}`}, {"c", "t2", `{"group":"g","code":1}`}, {"e", "t1", `{}`}, {"f", "t1", `{}`}}
		for _, d := range docs {
			if err := tx.InsertRecord(ctx, "unique_items", store.Record{ID: d.id, TenantID: d.tenant, Data: []byte(d.data), SchemaVersion: 1}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.WithTx(ctx, func(tx store.Tx) error {
		return tx.InsertRecord(ctx, "unique_items", store.Record{ID: "g", TenantID: "t1", Data: []byte(`{"group":"g","code":1}`), SchemaVersion: 1})
	})
	var unique *store.UniqueViolation
	if !errors.As(err, &unique) || !reflect.DeepEqual(unique.Fields, []string{"group", "code"}) {
		t.Fatalf("got %T %v, want compound unique violation", err, err)
	}
	if err = s.WithTx(ctx, func(tx store.Tx) error {
		return tx.InsertRecord(ctx, "unique_items", store.Record{ID: "h", TenantID: "t2", Data: []byte(`{"optional":"same"}`), SchemaVersion: 1})
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.WithTx(ctx, func(tx store.Tx) error {
		return tx.InsertRecord(ctx, "unique_items", store.Record{ID: "i", TenantID: "t1", Data: []byte(`{"optional":"same"}`), SchemaVersion: 1})
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.WithTx(ctx, func(tx store.Tx) error {
		return tx.InsertRecord(ctx, "unique_items", store.Record{ID: "j", TenantID: "t1", Data: []byte(`{"optional":"same"}`), SchemaVersion: 1})
	}); !errors.As(err, &unique) || !reflect.DeepEqual(unique.Fields, []string{"optional"}) {
		t.Fatalf("got %T %v, want unique violation", err, err)
	}
	schema.Unique = nil
	if err = s.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, schema, []byte(`{"name":"unique_items","schema":{"type":"object","properties":{"group":{"type":"string"},"code":{"type":"integer"},"optional":{"type":"string"}}}}`), "next", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.WithTx(ctx, func(tx store.Tx) error {
		return tx.InsertRecord(ctx, "unique_items", store.Record{ID: "k", TenantID: "t1", Data: []byte(`{"optional":"same"}`), SchemaVersion: 2})
	}); err != nil {
		t.Fatalf("removed unique index still active: %v", err)
	}
}

func paginationRegressions(t *testing.T, f Factory) {
	t.Helper()
	s := f(t)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	schema := store.EntitySchema{Name: "pages", Fields: []store.Field{{Name: "n", Kind: "number"}, {Name: "i", Kind: "integer"}, {Name: "text", Kind: "string"}}}
	large := strings.Repeat("x", 5<<20)
	docs := []string{`{"n":1000000000000000128.0,"i":1.0,"text":"` + large + strings.Repeat("x", 4<<20) + `a"}`, `{"n":1000000000000000256.0,"i":1,"text":"` + large + `b"}`, `{"n":1000000000000000384.0,"i":2,"text":"z"}`}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte("{}"), "hash", ""); err != nil {
			return err
		}
		for i, doc := range docs {
			if err := tx.InsertRecord(ctx, schema.Name, store.Record{ID: fmt.Sprint(i), Data: []byte(doc), SchemaVersion: 1, InvalidSince: (i + 1) % 2}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"n", "text", "i"} {
		q := store.FindQuery{Schema: schema, Sort: []query.SortKey{{Field: field}}, Limit: 1}
		seen := map[string]bool{}
		for range docs {
			p, err := s.Find(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Records) != 1 || seen[p.Records[0].ID] {
				t.Fatalf("duplicate/missing page for %s", field)
			}
			seen[p.Records[0].ID] = true
			if len(p.NextCursor) > 4096 {
				t.Fatalf("oversized cursor: %d", len(p.NextCursor))
			}
			q.Cursor = p.NextCursor
		}
		if q.Cursor != "" {
			t.Fatal("unexpected extra page")
		}
	}
	q := store.FindQuery{Schema: schema, Sort: []query.SortKey{{Field: "id"}}, Limit: 200, Filter: &query.Filter{Field: "i", Op: "eq", Value: json.Number("1.0")}}
	p, err := s.Find(ctx, q)
	if err != nil || len(p.Records) != 1 || p.NextCursor == "" {
		t.Fatalf("page byte limit or integer mismatch: %v", err)
	}
	q.Cursor = p.NextCursor
	p, err = s.Find(ctx, q)
	if err != nil || len(p.Records) != 1 || p.Records[0].ID != "1" || p.NextCursor != "" {
		t.Fatalf("integer continuation: %v", err)
	}
	count := 0
	if err := s.ScanRecords(ctx, schema.Name, func(store.Record) error { count++; return nil }); err != nil || count != len(docs) {
		t.Fatalf("read-only scan: count=%d err=%v", count, err)
	}
	cursor := ""
	for _, i := range []int{0, 2} {
		p, err := s.FindInvalid(ctx, schema.Name, 1, cursor, nil)
		if err != nil || len(p.Records) != 1 || p.Records[0].ID != fmt.Sprint(i) {
			t.Fatalf("invalid page %d: %v", i, err)
		}
		cursor = p.NextCursor
	}
	if cursor != "" {
		t.Fatal("unexpected invalid cursor")
	}
	tenantSchema := store.EntitySchema{Name: "invalid_tenants", TenantScoped: true}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, tenantSchema, []byte("{}"), "tenant-hash", ""); err != nil {
			return err
		}
		for _, record := range []store.Record{
			{ID: "a1", TenantID: "a", Data: []byte(`{"secret":"a1"}`), SchemaVersion: 1, InvalidSince: 1},
			{ID: "b1", TenantID: "b", Data: []byte(`{"secret":"b1"}`), SchemaVersion: 1, InvalidSince: 1},
			{ID: "a2", TenantID: "a", Data: []byte(`{"secret":"a2"}`), SchemaVersion: 1, InvalidSince: 1},
			{ID: "b2", TenantID: "b", Data: []byte(`{"secret":"b2"}`), SchemaVersion: 1, InvalidSince: 1},
		} {
			if err := tx.InsertRecord(ctx, tenantSchema.Name, record); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for tenant, ids := range map[string][]string{"a": {"a1", "a2"}, "b": {"b1", "b2"}} {
		cursor = ""
		for _, id := range ids {
			p, err := s.FindInvalid(ctx, tenantSchema.Name, 1, cursor, &tenant)
			if err != nil || len(p.Records) != 1 || p.Records[0].ID != id {
				t.Fatalf("tenant %s invalid page %s: %v", tenant, id, err)
			}
			cursor = p.NextCursor
		}
		if cursor != "" {
			t.Fatalf("unexpected tenant %s invalid cursor", tenant)
		}
	}
	p, err = s.FindInvalid(ctx, tenantSchema.Name, 10, "", nil)
	if err != nil || len(p.Records) != 4 {
		t.Fatalf("unscoped invalid records: count=%d err=%v", len(p.Records), err)
	}
	emptyTenant := ""
	p, err = s.FindInvalid(ctx, tenantSchema.Name, 10, "", &emptyTenant)
	if err != nil || len(p.Records) != 0 || p.NextCursor != "" {
		t.Fatalf("empty tenant invalid records: count=%d err=%v", len(p.Records), err)
	}
}
