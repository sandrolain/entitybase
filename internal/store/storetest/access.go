package storetest

import (
	"context"
	"testing"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

func accessTests(t *testing.T, f Factory) {
	t.Helper()
	s := f(t)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	schema := store.EntitySchema{Name: "secured", Fields: []store.Field{
		{Name: "owner", Kind: "string"}, {Name: "status", Kind: "string"},
		{Name: "members", Kind: "array"}, {Name: "score", Kind: "number"},
		{Name: "other", Kind: "number"}, {Name: "flag", Kind: "boolean"},
	}}
	const hostile = `x'; DROP TABLE ent_secured; --`
	records := []store.Record{
		{ID: "a", TenantID: "t1", Data: []byte(`{"owner":"alice","status":"draft","members":["alice",1,false],"score":1,"other":1.0,"flag":true}`)},
		{ID: "b", TenantID: "t1", Data: []byte(`{"owner":"bob","status":"draft","members":["alice","1",true],"score":true,"other":1,"flag":1}`)},
		{ID: "c", TenantID: "t2", Data: []byte(`{"owner":"alice","status":"draft","members":"alice","score":2,"other":1}`)},
		{ID: "d", TenantID: "t1", Data: []byte(`{"owner":"alice","status":"closed","members":{"name":"alice"},"score":null}`)},
		{ID: "e", Data: []byte(`{"owner":"x'; DROP TABLE ent_secured; --","status":null,"members":["x'; DROP TABLE ent_secured; --"]}`)},
		{ID: "f", TenantID: "t1", Data: []byte(`{}`)},
	}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte("{}"), "hash", ""); err != nil {
			return err
		}
		for _, r := range records {
			if err := tx.InsertRecord(ctx, schema.Name, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Run("transactional reference match", func(t *testing.T) {
		rule, err := query.ParseRule(`owner = $auth.sub`)
		if err != nil {
			t.Fatal(err)
		}
		alice := &store.Access{Rule: rule, Subject: "alice"}
		tenant, unscoped := "t1", ""
		if err := s.WithTx(ctx, func(tx store.Tx) error {
			for _, tc := range []struct {
				id     string
				tenant *string
				access *store.Access
				want   bool
			}{
				{"a", &tenant, alice, true},
				{"b", &tenant, alice, false},
				{"c", &tenant, alice, false},
				{"missing", &tenant, alice, false},
				{"b", &tenant, nil, true},
				{"c", &unscoped, nil, false},
				{"e", &unscoped, nil, true},
				{"c", nil, nil, true},
			} {
				got, err := tx.MatchReference(ctx, schema, tc.id, tc.tenant, tc.access)
				if err != nil {
					return err
				}
				if got != tc.want {
					t.Errorf("reference %q matched %v, want %v", tc.id, got, tc.want)
				}
			}
			if err := tx.InsertRecord(ctx, schema.Name, store.Record{ID: "new", TenantID: tenant, Data: []byte(`{"owner":"alice"}`)}); err != nil {
				return err
			}
			got, err := tx.MatchReference(ctx, schema, "new", &tenant, alice)
			if err == nil && !got {
				t.Error("record inserted in the transaction did not match")
			}
			if err != nil {
				return err
			}
			return tx.DeleteRecord(ctx, schema, "new", 1)
		}); err != nil {
			t.Fatal(err)
		}
	})

	for _, r := range records {
		got, err := s.GetRecord(ctx, schema.Name, r.ID)
		if err != nil || got.TenantID != r.TenantID {
			t.Fatalf("tenant round trip %s: %q, %v", r.ID, got.TenantID, err)
		}
	}
	t.Run("snapshot record match", func(t *testing.T) {
		rule, err := query.ParseRule(`owner = $auth.sub`)
		if err != nil {
			t.Fatal(err)
		}
		access := &store.Access{Rule: rule, Subject: "alice"}
		if err := s.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
			for _, tc := range []struct {
				id   string
				want bool
			}{{"a", true}, {"b", false}, {"missing", false}} {
				got, err := view.Match(ctx, schema, tc.id, access, nil)
				if tc.id == "missing" {
					if err != nil {
						return err
					}
					if got != tc.want {
						t.Errorf("match %q=%v, want %v", tc.id, got, tc.want)
					}
					continue
				}
				if err != nil {
					return err
				}
				if got != tc.want {
					t.Errorf("match %q=%v, want %v", tc.id, got, tc.want)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	for _, tc := range []struct {
		name, rule string
		access     *store.Access
		want       string
	}{
		{"nil access", "", nil, "abcdef"},
		{"public", "", &store.Access{}, "abcdef"},
		{"deny", "", &store.Access{Deny: true}, ""},
		{"tenant only", "", &store.Access{Tenant: "t1"}, "abdf"},
		{"other tenant", `owner = $auth.sub`, &store.Access{Tenant: "t2", Subject: "alice"}, "c"},
		{"owner", `owner = $auth.sub`, &store.Access{Tenant: "t1", Subject: "alice"}, "ad"},
		{"anonymous", `owner = $auth.sub`, &store.Access{}, ""},
		{"anonymous inequality", `owner != $auth.sub`, &store.Access{}, ""},
		{"missing tenant claim", `owner != $auth.tenant`, &store.Access{}, ""},
		{"missing claim OR", `owner != $auth.sub || status = "closed"`, &store.Access{}, "d"},
		{"roles", `(owner = $auth.sub || $auth.roles contains "manager") && status = "draft"`, &store.Access{Tenant: "t1", Roles: []string{"manager"}}, "ab"},
		{"missing roles", `$auth.roles contains "manager"`, &store.Access{}, ""},
		{"array subject", `members contains $auth.sub`, &store.Access{Subject: "alice"}, "ab"},
		{"array anonymous", `members contains $auth.sub`, &store.Access{}, ""},
		{"array number", `members contains 1.0`, &store.Access{}, "a"},
		{"array bool", `members contains true`, &store.Access{}, "b"},
		{"array string", `members contains "1"`, &store.Access{}, "b"},
		{"null", `score = null`, &store.Access{}, "def"},
		{"null reversed", `null = score`, &store.Access{}, "def"},
		{"not null", `score != null`, &store.Access{}, "abc"},
		{"inequality", `score != 1`, &store.Access{}, "cdef"},
		{"boolean type", `flag = true`, &store.Access{}, "a"},
		{"field comparison", `score = other`, &store.Access{}, "adef"},
		{"ordered comparison", `score > other`, &store.Access{}, "c"},
		{"old defaults to current", `$old.status = status`, &store.Access{}, "abcdef"},
		{"hostile subject", `owner = $auth.sub`, &store.Access{Subject: hostile}, "e"},
		{"hostile literal", `members contains "x'; DROP TABLE ent_secured; --"`, &store.Access{}, "e"},
		{"hostile tenant", "", &store.Access{Tenant: hostile}, ""},
		{"hostile role", `$auth.roles contains "x'; DROP TABLE ent_secured; --"`, &store.Access{Roles: []string{hostile}}, "abcdef"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.rule != "" {
				rule, err := query.ParseRule(tc.rule)
				if err != nil {
					t.Fatal(err)
				}
				tc.access.Rule = rule
			}
			q := store.FindQuery{Schema: schema, Access: tc.access, Sort: []query.SortKey{{Field: "id"}}, Limit: 1, Count: true}
			got := ""
			for range len(records) + 1 {
				p, err := s.Find(ctx, q)
				if err != nil || p.Total == nil || *p.Total != len(tc.want) {
					t.Fatalf("page total: %v, %v, want %d", p.Total, err, len(tc.want))
				}
				for _, r := range p.Records {
					got += r.ID
				}
				q.Cursor = p.NextCursor
				if q.Cursor == "" {
					break
				}
			}
			if got != tc.want || q.Cursor != "" {
				t.Fatalf("IDs %q, want %q", got, tc.want)
			}
			if err := s.WithTx(ctx, func(tx store.Tx) error {
				matched := ""
				for _, r := range records {
					ok, err := tx.Match(ctx, schema, r.ID, tc.access, nil)
					if err != nil {
						return err
					}
					if ok {
						matched += r.ID
					}
				}
				if matched != tc.want {
					t.Errorf("Match IDs %q, want %q", matched, tc.want)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
	access := &store.Access{Tenant: "t1"}
	access.Rule, _ = query.ParseRule(`owner = "alice" || owner = "bob"`)
	q := store.FindQuery{Schema: schema, Access: access, Count: true, Filter: &query.Filter{Field: "status", Op: "eq", Value: "draft"}, Sort: []query.SortKey{{Field: "id"}}, Limit: 1}
	for _, id := range []string{"a", "b"} {
		p, err := s.Find(ctx, q)
		if err != nil || p.Total == nil || *p.Total != 2 || len(p.Records) != 1 || p.Records[0].ID != id || (p.NextCursor != "") != (id == "a") {
			t.Fatalf("filter AND access page %s: %+v, %v", id, p, err)
		}
		q.Cursor = p.NextCursor
	}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		r, err := tx.GetRecord(ctx, schema.Name, "a")
		if err != nil {
			return err
		}
		old := r.Data
		r.Data = []byte(`{"owner":"bob","status":"closed","score":2}`)
		r.TenantID = "t2"
		if err := tx.UpdateRecord(ctx, schema.Name, r, r.Revision); err != nil {
			return err
		}
		for _, tc := range []struct {
			rule string
			old  []byte
			want bool
		}{
			{`$old.owner = "alice" && owner = "bob" && $old.score < score`, old, true},
			{`$old.owner = "alice"`, nil, false},
			{`$old.owner = null`, []byte(`{}`), true},
			{`$old.owner != owner`, old, true},
		} {
			rule, err := query.ParseRule(tc.rule)
			if err != nil {
				return err
			}
			ok, err := tx.Match(ctx, schema, r.ID, &store.Access{Rule: rule, Tenant: "t2"}, tc.old)
			if err != nil || ok != tc.want {
				t.Errorf("old %s: %v, %v", tc.rule, ok, err)
			}
		}
		ok, err := tx.Match(ctx, schema, "missing", nil, nil)
		if err != nil || ok {
			t.Errorf("missing record: %v, %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, expr := range []string{`unknown = null`, `$old.unknown = owner`, `unknown != $auth.sub`} {
		rule, err := query.ParseRule(expr)
		if err != nil {
			t.Fatal(err)
		}
		a := &store.Access{Rule: rule}
		if _, err := s.Find(ctx, store.FindQuery{Schema: schema, Access: a}); err == nil {
			t.Errorf("unknown field accepted: %s", expr)
		}
		if err := s.WithTx(ctx, func(tx store.Tx) error { _, err := tx.Match(ctx, schema, "a", a, nil); return err }); err == nil {
			t.Errorf("unknown match field accepted: %s", expr)
		}
	}
	r, err := s.GetRecord(ctx, schema.Name, "a")
	if err != nil || r.TenantID != "t2" || string(r.Data) != `{"owner":"bob","status":"closed","score":2}` {
		t.Fatalf("updated record: %+v, %v", r, err)
	}
}
