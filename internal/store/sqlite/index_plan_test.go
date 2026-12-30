package sqlite

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

func TestIndexPlans(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "owner", Kind: "string"}, {Name: "parent_id", Kind: "string"}, {Name: "score", Kind: "number"}}, Indexes: [][]string{{"owner"}, {"parent_id"}, {"score"}}}
	raw := []byte(`{"name":"items","schema":{"type":"object","properties":{"owner":{"type":"string"},"parent_id":{"type":"string"},"score":{"type":"number"}}},"indexes":["owner","parent_id","score"]}`)
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, raw, "hash", ""); err != nil {
			return err
		}
		for i := range 100 {
			if err := tx.InsertRecord(ctx, schema.Name, store.Record{ID: fmt.Sprint(i), TenantID: fmt.Sprint(i % 2), Data: []byte(fmt.Sprintf(`{"owner":"user%d","score":%d}`, i, i)), SchemaVersion: 1}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rule, err := query.ParseRule("owner = $auth.sub")
	if err != nil {
		t.Fatal(err)
	}
	for _, tenantScoped := range []bool{false, true, false} {
		cat, err := catalog.New(ctx, db, tenantScoped)
		if err != nil {
			t.Fatal(err)
		}
		entry, ok := cat.Get(schema.Name)
		if !ok || entry.Schema.TenantScoped != tenantScoped {
			t.Fatal("incorrect tenant scope")
		}
		schema = entry.Schema
		// EXPLAIN can report a cached schema on an existing SQLite connection.
		db.reader.SetMaxIdleConns(0)
		tenant := ""
		if tenantScoped {
			tenant = "1"
		}
		for _, tc := range []struct {
			name   string
			filter *query.Filter
			rule   *query.Rule
			sort   []query.SortKey
			index  string
		}{
			{"filter", &query.Filter{Field: "score", Op: "eq", Value: 12}, nil, nil, "idx_eq_5_items_score"},
			{"owner", nil, rule, nil, "idx_eq_5_items_owner"},
			{"inverse relation", &query.Filter{Field: "parent_id", Op: "eq", Value: "12"}, nil, nil, "idx_eq_5_items_parent_id"},
			{"order", nil, nil, []query.SortKey{{Field: "score"}}, indexName("items", "score")},
			{"time", nil, nil, nil, "idx_time_items"},
		} {
			t.Run(fmt.Sprintf("%t/%s", tenantScoped, tc.name), func(t *testing.T) {
				where, args, err := (compiler{}).compileFilter(schema, tc.filter)
				if err != nil {
					t.Fatal(err)
				}
				access, params, err := (compiler{}).compileAccess(schema, &store.Access{Tenant: tenant, Subject: "user12", Rule: tc.rule}, nil)
				if err != nil {
					t.Fatal(err)
				}
				_, keys, err := orderKeys(schema, tc.sort)
				if err != nil {
					t.Fatal(err)
				}
				args = append(append(args, params...), 21)
				rows, err := db.reader.QueryContext(ctx, "EXPLAIN QUERY PLAN "+pageSQL(`"ent_items"`, "("+where+") AND ("+access+")", keys), args...)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = rows.Close() }()
				var plan strings.Builder
				for rows.Next() {
					var id, parent, unused int
					var detail string
					if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
						t.Fatal(err)
					}
					plan.WriteString(detail + "\n")
				}
				if err = rows.Err(); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(plan.String(), tc.index) || (tenantScoped && !strings.Contains(plan.String(), "tenant_id=?")) {
					t.Fatalf("expected %s in plan:\n%s", tc.index, plan.String())
				}
				if (tc.name == "filter" || tc.name == "owner") && !strings.Contains(plan.String(), "<expr>=?") {
					t.Fatalf("expected expression lookup:\n%s", plan.String())
				}
				if (tc.name == "order" || tc.name == "time") && strings.Contains(plan.String(), "TEMP B-TREE") {
					t.Fatalf("unexpected sort:\n%s", plan.String())
				}
			})
		}
	}
}

func TestCompoundIndexPlan(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	defer func() { _ = db.Close() }()
	s := store.EntitySchema{Name: "compound_items", TenantScoped: true, Fields: []store.Field{{Name: "owner", Kind: "string"}, {Name: "score", Kind: "integer"}}, Indexes: [][]string{{"owner", "score"}}}
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, s, []byte(`{}`), "h", ""); err != nil {
			return err
		}
		return tx.InsertRecord(ctx, s.Name, store.Record{ID: "a", TenantID: "t", Data: []byte(`{"owner":"alice","score":4}`)})
	}); err != nil {
		t.Fatal(err)
	}
	where, args, err := (compiler{}).compileFilter(s, &query.Filter{And: []*query.Filter{{Field: "owner", Op: "eq", Value: "alice"}, {Field: "score", Op: "eq", Value: 4}}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.reader.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT id FROM \"ent_compound_items\" WHERE tenant_id=? AND ("+where+")", append([]any{"t"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.String(), "idx_compound_14_compound_items_5_owner_5_score") {
		t.Fatalf("compound index not used: %s", plan.String())
	}
}

func TestNestedIndexPlansAndTypeGuard(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	defer func() { _ = db.Close() }()
	for _, tenantScoped := range []bool{false, true} {
		name := "nested_plain"
		if tenantScoped {
			name = "nested_tenant"
		}
		s := store.EntitySchema{Name: name, TenantScoped: tenantScoped, Fields: []store.Field{{Name: "address.city", Kind: "string"}}, Indexes: [][]string{{"address.city"}}}
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			if _, err := tx.PublishEntity(ctx, s, []byte(`{}`), "h", ""); err != nil {
				return err
			}
			for i := range 40 {
				data := `{"address":{"city":"rome"}}`
				if i == 0 {
					data = `{"address":"rome"}`
				}
				if err := tx.InsertRecord(ctx, s.Name, store.Record{ID: fmt.Sprint(i), TenantID: fmt.Sprint(i % 2), Data: []byte(data)}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		filter, filterArgs, err := (compiler{}).compileFilter(s, &query.Filter{Field: "address.city", Op: "eq", Value: "rome"})
		if err != nil {
			t.Fatal(err)
		}
		where := filter
		args := []any{}
		if tenantScoped {
			where = "tenant_id=? AND " + where
			args = append(args, "1")
		}
		args = append(args, filterArgs...)
		rows, err := db.reader.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT id FROM "+quote("ent_"+name)+" WHERE "+where, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan strings.Builder
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan.WriteString(detail)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan.String(), indexName(name, "address.city")) {
			t.Errorf("tenant=%v nested index not used: %s", tenantScoped, plan.String())
		}
		var matched int
		if err := db.reader.QueryRowContext(ctx, "SELECT count(*) FROM "+quote("ent_"+name)+" WHERE "+where, args...).Scan(&matched); err != nil {
			t.Fatal(err)
		}
		want := 39
		if tenantScoped {
			want = 20
		}
		if matched != want {
			t.Errorf("tenant=%v matched=%d want=%d (non-object parent must be absent)", tenantScoped, matched, want)
		}
	}
	if indexName("items", "a.b") == indexName("items", "a_b") {
		t.Fatal("nested and flat field index names collide")
	}
	if _, err := resolve(store.EntitySchema{Fields: []store.Field{{Name: `a'); DROP TABLE ent_items; --`, Kind: "string"}}}, `a'); DROP TABLE ent_items; --`); err == nil {
		t.Fatal("unsafe field path accepted")
	}
}

func TestIndexedRuleEquivalence(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, kind := range []string{"string", "integer", "number", "boolean"} {
		schema := store.EntitySchema{Name: "items_" + kind, Fields: []store.Field{{Name: "value", Kind: kind}}, Indexes: [][]string{{"value"}}}
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			if _, err := tx.PublishEntity(ctx, schema, []byte("{}"), "hash", ""); err != nil {
				return err
			}
			for i, data := range []string{`{}`, `{"value":null}`, `{"value":true}`, `{"value":false}`, `{"value":0}`, `{"value":1}`, `{"value":1.0}`, `{"value":1.5}`, `{"value":-1.5}`, `{"value":9007199254740993}`, `{"value":9007199254740992.0}`, `{"value":"1"}`, `{"value":"alice"}`, `{"value":[]}`, `{"value":{}}`} {
				if err := tx.InsertRecord(ctx, schema.Name, store.Record{ID: fmt.Sprint(i), Data: []byte(data), SchemaVersion: 1}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for _, subject := range []string{"", "alice"} {
			for _, constant := range []string{`null`, `true`, `false`, `0`, `1`, `1.5`, `9007199254740993.0`, `"1"`, `"alice"`, `$auth.sub`, `$auth.tenant`} {
				for _, op := range []string{"=", "<", "<=", ">", ">="} {
					for _, reversed := range []bool{false, true} {
						lhs, rhs := "value", constant
						if reversed {
							lhs, rhs = rhs, lhs
						}
						rule, err := query.ParseRule(lhs + " " + op + " " + rhs)
						if err != nil {
							t.Fatal(err)
						}
						access := &store.Access{Subject: subject, Tenant: subject, Rule: rule}
						optimized, args, err := (compiler{}).compileRule(schema, access, rule, nil, false, false)
						if err != nil {
							t.Fatal(err)
						}
						left, err := ruleOperand(schema, access, rule.Left, nil)
						if err != nil {
							t.Fatal(err)
						}
						right, err := ruleOperand(schema, access, rule.Right, nil)
						if err != nil {
							t.Fatal(err)
						}
						predicate, err := ruleComparison(op)
						if err != nil {
							t.Fatal(err)
						}
						legacy := "0"
						var legacyArgs []any
						if !left.absent && !right.absent {
							legacy = "(SELECT " + predicate + " FROM (SELECT " + left.expr + " AS lhs, " + right.expr + " AS rhs))"
							legacyArgs = append(left.args, right.args...)
						}
						tbl, _ := table(schema.Name)
						var count int
						err = db.reader.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl+" WHERE coalesce(("+optimized+"),0) <> coalesce(("+legacy+"),0)", append(args, legacyArgs...)...).Scan(&count)
						if err != nil || count != 0 {
							t.Fatalf("%s %s %s %s subject=%q: %d mismatches (%v)\n%s", kind, lhs, op, rhs, subject, count, err, optimized)
						}
					}
				}
			}
		}
	}
}

func TestCatalogRepairsIndexes(t *testing.T) {
	ctx := context.Background()
	db := factory(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, name := range []string{"items", "others"} {
		raw := []byte(fmt.Sprintf(`{"name":%q,"schema":{"type":"object","properties":{"owner":{"type":"string"}}},"indexes":["owner"]}`, name))
		schema := store.EntitySchema{Name: name, Fields: []store.Field{{Name: "owner", Kind: "string"}}, Indexes: [][]string{{"owner"}}}
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			_, err := tx.PublishEntity(ctx, schema, raw, "hash", "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	corrupt := func(name string) {
		t.Helper()
		idx := quote(indexName(name, "owner"))
		tbl, _ := table(name)
		for _, sql := range []string{"DROP INDEX " + idx, "CREATE INDEX " + idx + " ON " + tbl + " (" + jsonExpr("owner") + ")", "CREATE INDEX " + quote("obsolete_"+name) + " ON " + tbl + " (data)"} {
			if _, err := db.writer.ExecContext(ctx, sql); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(name string) {
		t.Helper()
		for _, idx := range []string{indexName(name, "owner"), "idx_time_" + name} {
			var sql string
			if err := db.reader.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE name=?", idx).Scan(&sql); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(sql, "(tenant_id,") || (idx == indexName(name, "owner") && !strings.Contains(sql, "CASE WHEN")) {
				t.Fatalf("incorrect definition: %s", sql)
			}
		}
		var count int
		if err := db.reader.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name=?", "obsolete_"+name).Scan(&count); err != nil || count != 0 {
			t.Fatalf("obsolete index: %d (%v)", count, err)
		}
	}
	corrupt("items")
	corrupt("others")
	cat, err := catalog.New(ctx, db, true)
	if err != nil {
		t.Fatal(err)
	}
	check("items")
	check("others")
	corrupt("others")
	// Publication of an unchanged entity also repairs indexes of other entities.
	if err = cat.Publish(ctx, []string{"items"}, func(store.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	check("others")
}

func TestStringOperatorPlans(t *testing.T) {
	for _, tenant := range []bool{false, true} {
		db := factory(t)
		defer func() { _ = db.Close() }()
		schema := store.EntitySchema{Name: "notes", TenantScoped: tenant, Fields: []store.Field{{Name: "title", Kind: "string"}},
			Indexes: [][]string{{"title"}}, FoldIndexes: []string{"title"}}
		if err := db.WithTx(context.Background(), func(tx store.Tx) error {
			_, err := tx.PublishEntity(context.Background(), schema, []byte(`{}`), "h", "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		for _, op := range []string{"prefix", "iprefix", "ieq"} {
			where, args, err := (compiler{}).compileFilter(schema, &query.Filter{Field: "title", Op: op, Value: "Ab"})
			if err != nil {
				t.Fatal(err)
			}
			if tenant {
				where, args = "tenant_id=? AND "+where, append([]any{"a"}, args...)
			}
			rows, err := db.reader.QueryContext(context.Background(), "EXPLAIN QUERY PLAN SELECT id FROM ent_notes WHERE "+where, args...)
			if err != nil {
				t.Fatal(err)
			}
			var plan strings.Builder
			for rows.Next() {
				var a, b, c int
				var detail string
				if err := rows.Scan(&a, &b, &c, &detail); err != nil {
					t.Fatal(err)
				}
				plan.WriteString(detail + "\n")
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(plan.String(), "SEARCH ent_notes USING") || !strings.Contains(plan.String(), "<expr>>?") && !strings.Contains(plan.String(), "<expr>=?") {
				t.Errorf("tenant=%v %s: %s", tenant, op, plan.String())
			}
		}
	}
}

func TestClearTrashRecordFilesUsesRecordIndex(t *testing.T) {
	db := factory(t)
	defer func() { _ = db.Close() }()
	query := `EXPLAIN QUERY PLAN DELETE FROM record_files WHERE (entity,record_id) IN (SELECT entity,record_id FROM tombstones WHERE seq IN (SELECT seq FROM trash_records WHERE group_id=?))`
	rows, err := db.reader.QueryContext(context.Background(), query, "group")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.String(), "idx_record_files_record") {
		t.Fatalf("record_files index not used:\n%s", plan.String())
	}
}

func TestIndexesFollowTheOrderOfTheDefinition(t *testing.T) {
	ctx := context.Background()
	definition := func(indexes string) []byte {
		return []byte(`{"name":"items","schema":{"type":"object","properties":{"z":{"type":"string"},"b":{"type":"string"},"m":{"type":"string"},"a":{"type":"string"},"parent":{"type":"string"},"also":{"type":"string"}}},"indexes":[` + indexes + `],"relations":{"parent":{"entity":"items","kind":"one"},"also":{"entity":"items","kind":"one"}}}`)
	}
	publish := func(db *DB, indexes string) {
		t.Helper()
		raw := definition(indexes)
		e, err := registry.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err = db.WithTx(ctx, func(tx store.Tx) error {
			_, err := tx.PublishEntity(ctx, catalog.Schema(e), raw, e.Hash(), "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	created := func(db *DB) string {
		t.Helper()
		var names string
		if err := db.writer.QueryRowContext(ctx, "SELECT group_concat(name,' ') FROM (SELECT name FROM sqlite_schema WHERE type='index' AND tbl_name='ent_items' AND name LIKE 'idx_eq_%' ORDER BY rowid)").Scan(&names); err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(names, "idx_eq_5_items_", "")
	}
	for range 5 {
		db := factory(t)
		publish(db, `"z","b"`)
		if got := created(db); got != "z b also parent" {
			t.Fatalf("index order: %s", got)
		}
		// New indexes are added after the existing ones, which stay as they are.
		publish(db, `"z","b","m","a"`)
		if got := created(db); got != "z b also parent m a" {
			t.Fatalf("index order after an update: %s", got)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
