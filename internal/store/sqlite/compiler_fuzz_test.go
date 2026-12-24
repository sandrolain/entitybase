package sqlite

import (
	"context"
	"testing"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

func FuzzCompiler(f *testing.F) {
	f.Add(`{"field":"name","op":"eq","value":"x' OR 1=1"}`, "name")
	f.Add(`{"and":[{"field":"number","op":"in","value":[1,2]},{"field":"name","op":"ne","value":null}]}`, "-number,name")
	f.Add(`{"field":"number","op":"gte","value":9007199254740993}`, "number")
	f.Fuzz(func(t *testing.T, filter, sort string) {
		raw := []byte(`{"name":"items","schema":{"type":"object","properties":{"name":{"type":"string"},"number":{"type":"integer"}}},"indexes":["name","number"]}`)
		e, err := registry.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		q, err := query.ParseFilter([]byte(filter))
		if err != nil {
			return
		}
		if err = q.Validate(e); err != nil {
			return
		}
		keys, err := query.ParseSort(sort)
		if err != nil {
			return
		}
		if err = query.ValidateSort(keys, e); err != nil {
			return
		}
		db := factory(t)
		defer func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		indexes := make([][]string, len(e.Indexes))
		for i := range e.Indexes {
			indexes[i] = append([]string(nil), e.Indexes[i].Fields...)
		}
		schema := store.EntitySchema{Name: "items", Fields: []store.Field{{Name: "name", Kind: "string"}, {Name: "number", Kind: "integer"}}, Indexes: indexes}
		ctx := context.Background()
		if err = db.WithTx(ctx, func(tx store.Tx) error { _, err := tx.PublishEntity(ctx, schema, raw, e.Hash(), ""); return err }); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Find(ctx, store.FindQuery{Schema: schema, Filter: q, Sort: keys, Count: true}); err != nil {
			t.Fatal(err)
		}
	})
}
