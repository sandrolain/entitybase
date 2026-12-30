package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/benchdata"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

var benchContext = context.Background()

func benchDefinition(b *testing.B) (*registry.Entity, store.EntitySchema, *store.Access) {
	b.Helper()
	e, err := registry.Parse([]byte(benchdata.Entity))
	if err != nil {
		b.Fatal(err)
	}
	schema := store.EntitySchema{Name: e.Name, SearchFields: e.Search}
	for name, field := range e.Fields() {
		schema.Fields = append(schema.Fields, store.Field{Name: name, Kind: field.Kind})
	}
	for _, index := range e.Indexes {
		schema.Indexes = append(schema.Indexes, index.Fields)
		if index.Fold {
			schema.FoldIndexes = append(schema.FoldIndexes, index.Fields[0])
		}
	}
	rule, _, allowed := e.Rule("read")
	if !allowed || rule == nil {
		b.Fatal("definition has no read rule")
	}
	return e, schema, &store.Access{Rule: rule, Subject: benchdata.SearchOwner}
}

func loadBenchDB(b *testing.B, schema store.EntitySchema, raw []byte, records []benchdata.Record) *DB {
	b.Helper()
	db := factory(b)
	b.Cleanup(func() { _ = db.Close() })
	if err := db.WithTx(benchContext, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(benchContext, schema, raw, "bench", "bench"); err != nil {
			return err
		}
		for i, r := range records {
			if err := tx.InsertRecord(benchContext, schema.Name, store.Record{ID: r.ID, Data: r.Data, SchemaVersion: 1}); err != nil {
				return fmt.Errorf("insert record %d: %w", i, err)
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	return db
}

func BenchmarkSQLite(b *testing.B) {
	_, schema, access := benchDefinition(b)
	records := benchdata.Generate(benchdata.Records())
	raw := []byte(benchdata.Entity)
	// Every tenth record belongs to the reader.
	target := records[len(records)/20*10]
	db := loadBenchDB(b, schema, raw, records)
	b.Run("record_by_id_read_rule", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			got, err := db.GetVisibleRecord(benchContext, schema, target.ID, access)
			if err != nil || got.ID != target.ID {
				b.Fatalf("record lookup: %q, %v", got.ID, err)
			}
		}
	})
	b.Run("list_rule_indexed_filter", func(b *testing.B) {
		// Group 0 holds one record in a hundred, all of the reader.
		filter := &query.Filter{Field: "group", Op: "eq", Value: 0}
		want := min(20, (len(records)+99)/100)
		b.ReportAllocs()
		for b.Loop() {
			page, err := db.Find(benchContext, store.FindQuery{Schema: schema, Access: access, Filter: filter, Limit: 20})
			if err != nil || len(page.Records) != want || page.Total != nil {
				b.Fatalf("filtered list: rows=%d want=%d total=%v err=%v", len(page.Records), want, page.Total, err)
			}
		}
	})
	b.Run("next_page_cursor", func(b *testing.B) {
		first, err := db.Find(benchContext, store.FindQuery{Schema: schema, Access: access, Sort: []query.SortKey{{Field: "id"}}, Limit: 10})
		if err != nil || len(first.Records) != 10 || first.NextCursor == "" {
			b.Fatalf("first page rows=%d cursor=%q err=%v", len(first.Records), first.NextCursor, err)
		}
		b.ReportAllocs()
		for b.Loop() {
			page, err := db.Find(benchContext, store.FindQuery{Schema: schema, Access: access, Sort: []query.SortKey{{Field: "id"}}, Limit: 10, Cursor: first.NextCursor})
			if err != nil || len(page.Records) != 10 || page.Records[0].ID == first.Records[0].ID {
				b.Fatalf("next page rows=%d err=%v", len(page.Records), err)
			}
		}
	})
	for _, tc := range []struct {
		name string
		q    store.Search
	}{{"words_search", store.Search{Text: benchdata.SearchWord}}, {"substring_search", store.Search{Text: benchdata.SearchSubstring, Substring: true}}} {
		b.Run(tc.name, func(b *testing.B) {
			want := min(20, searchVisibleCount(records, tc.q))
			b.ReportAllocs()
			for b.Loop() {
				page, err := db.Find(benchContext, store.FindQuery{Schema: schema, Access: access, Search: &tc.q, Limit: 20})
				if err != nil || len(page.Records) != want {
					b.Fatalf("search rows=%d want=%d err=%v", len(page.Records), want, err)
				}
			}
		})
	}
	b.Run("insert", func(b *testing.B) { writeBenchInsert(b, schema, raw, records) })
	b.Run("update", func(b *testing.B) { writeBenchUpdate(b, schema, raw, records, target) })
	b.Run("publish_add_index", func(b *testing.B) {
		base := schema
		base.Indexes = [][]string{{"owner"}}
		baseRaw := []byte(`{"name":"bench_items","schema":{"type":"object"},"indexes":["owner"],"search":["title","body"],"rules":{"read":"owner = $auth.sub"}}`)
		publishDB := loadBenchDB(b, base, baseRaw, records)
		b.ReportAllocs()
		for b.Loop() {
			b.StopTimer()
			if err := publishDB.WithTx(benchContext, func(tx store.Tx) error {
				_, err := tx.PublishEntity(benchContext, base, baseRaw, "bench-v1", "bench")
				return err
			}); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			if err := publishDB.WithTx(benchContext, func(tx store.Tx) error {
				_, err := tx.PublishEntity(benchContext, schema, raw, "bench-v2", "bench")
				return err
			}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func searchVisibleCount(records []benchdata.Record, search store.Search) int {
	count := 0
	for i, record := range records {
		if i%10 != 0 {
			continue
		}
		var doc struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		if err := json.Unmarshal(record.Data, &doc); err != nil {
			panic(err)
		}
		text := doc.Title + " " + doc.Body
		if search.Substring && strings.Contains(text, search.Text) || !search.Substring && containsWord(text, search.Text) {
			count++
		}
	}
	return count
}

func containsWord(text, word string) bool {
	for _, token := range strings.Fields(text) {
		if token == word {
			return true
		}
	}
	return false
}

func writeBenchInsert(b *testing.B, schema store.EntitySchema, raw []byte, records []benchdata.Record) {
	db := loadBenchDB(b, schema, raw, records)
	b.ReportAllocs()
	insertID := 0
	for b.Loop() {
		insertID++
		id := fmt.Sprintf("00000000-0000-7000-8000-%012x", insertID)
		if err := db.WithTx(benchContext, func(tx store.Tx) error {
			return tx.InsertRecord(benchContext, schema.Name, store.Record{ID: id, Data: records[0].Data, SchemaVersion: 1})
		}); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		got, err := db.GetRecord(benchContext, schema.Name, id)
		if err != nil || got.ID != id {
			b.Fatalf("inserted record: %q, %v", got.ID, err)
		}
		b.StartTimer()
	}
}

func writeBenchUpdate(b *testing.B, schema store.EntitySchema, raw []byte, records []benchdata.Record, target benchdata.Record) {
	db := loadBenchDB(b, schema, raw, records)
	current, err := db.GetRecord(benchContext, schema.Name, target.ID)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	rank := 0
	for b.Loop() {
		var doc map[string]any
		if err := json.Unmarshal(current.Data, &doc); err != nil {
			b.Fatal(err)
		}
		rank++
		doc["rank"] = rank
		current.Data, err = json.Marshal(doc)
		if err != nil {
			b.Fatal(err)
		}
		if err := db.WithTx(benchContext, func(tx store.Tx) error { return tx.UpdateRecord(benchContext, schema.Name, current, current.Revision) }); err != nil {
			b.Fatal(err)
		}
		current.Revision++
		b.StopTimer()
		got, err := db.GetRecord(benchContext, schema.Name, target.ID)
		if err != nil || got.Revision != current.Revision {
			b.Fatalf("updated revision=%d want=%d err=%v", got.Revision, current.Revision, err)
		}
		b.StartTimer()
	}
}
