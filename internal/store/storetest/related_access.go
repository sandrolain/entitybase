package storetest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

func relatedAccessTests(t *testing.T, f Factory) {
	t.Helper()
	s := f(t)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	// A self-relation exercises name resolution even when both scopes use the same table.
	schema := store.EntitySchema{
		Name:   "orders",
		Fields: []store.Field{{Name: "parent", Kind: "string"}, {Name: "other", Kind: "string"}, {Name: "owner", Kind: "string"}},
		Relations: map[string]store.Relation{
			"parent": {Entity: "orders", Kind: "one"},
			"other":  {Entity: "orders", Kind: "one"},
		},
	}
	records := []store.Record{
		{ID: "target", TenantID: "a", Data: []byte(`{"owner":"alice","members":["alice",1],"score":1}`)},
		{ID: "good", TenantID: "a", Data: []byte(`{"parent":"target","other":"target","owner":"bob"}`)},
		{ID: "cross", TenantID: "b", Data: []byte(`{"parent":"target","owner":"alice"}`)},
		{ID: "missing", TenantID: "a", Data: []byte(`{"parent":"absent"}`)},
		{ID: "numeric", TenantID: "a", Data: []byte(`{"parent":42}`)},
		{ID: "42", TenantID: "a", Data: []byte(`{"owner":"alice"}`)},
		{ID: "legacy", TenantID: "a", Data: []byte(`{"parent":"legacy","owner":1,"members":"alice","score":true}`)},
		{ID: "empty", Data: []byte(`{"parent":"empty","owner":"alice"}`)},
	}
	if err := s.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, schema, []byte(`{}`), "orders", ""); err != nil {
			return err
		}
		for _, record := range records {
			if err := tx.InsertRecord(ctx, schema.Name, record); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ expr, want string }{
		{`parent.owner = $auth.sub`, "empty,good,"},
		{`owner != parent.owner`, "good,"},
		{`parent.owner != "alice"`, ""},
		{`parent.score = null`, "empty,"},
		{`parent.members contains $auth.sub`, "good,"},
		{`parent.members contains 1.0`, "good,"},
		{`parent.members contains true`, ""},
		{`parent.score = 1.0`, "good,"},
		{`parent.score = true`, "legacy,"},
		{`parent.owner = other.owner`, "good,"},
		{`parent.owner = "alice" || owner = "bob"`, "empty,good,"},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			rule, err := query.ParseRule(tc.expr)
			if err != nil {
				t.Fatal(err)
			}
			access := &store.Access{Rule: rule, Subject: "alice"}
			q := store.FindQuery{Schema: schema, Access: access, Count: true, Limit: 1, Sort: []query.SortKey{{Field: "id"}}}
			var ids string
			for range len(records) + 1 {
				page, err := s.Find(ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				if page.Total == nil || *page.Total != strings.Count(tc.want, ",") {
					t.Fatalf("unexpected page count for %q: %+v", tc.want, page)
				}
				for _, record := range page.Records {
					ids += record.ID + ","
				}
				q.Cursor = page.NextCursor
				if q.Cursor == "" {
					break
				}
			}
			if ids != tc.want {
				t.Fatalf("found %q, want %q", ids, tc.want)
			}
			for _, record := range records {
				want := strings.Contains(","+tc.want, ","+record.ID+",")
				if _, err := s.GetVisibleRecord(ctx, schema, record.ID, access); err != nil && !errors.Is(err, store.ErrNotFound) || (err == nil) != want {
					t.Errorf("get %s: %v, want visible %t", record.ID, err, want)
				}
				if err := s.WithTx(ctx, func(tx store.Tx) error {
					proposed, err := tx.MatchProposed(ctx, schema, record.TenantID, record.Data, access, nil)
					if err != nil {
						return err
					}
					reference, err := tx.MatchReference(ctx, schema, record.ID, &record.TenantID, access)
					if err == nil && (proposed != want || reference != want) {
						t.Errorf("%s: proposed=%t reference=%t, want %t", record.ID, proposed, reference, want)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
