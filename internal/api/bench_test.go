package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/benchdata"
	"github.com/sandrolain/entitybase/internal/store"
)

const benchBase = "/api/v1/entities/bench_items"

func BenchmarkDataAPI(b *testing.B) {
	b.Run("get_record", func(b *testing.B) {
		f, records := benchFixture(b, benchdata.Entity)
		path := benchBase + "/" + records[0].ID
		b.ReportAllocs()
		for b.Loop() {
			w := benchRequest(b, f, f.data, "owner", http.MethodGet, path, "", "")
			checkBenchRecord(b, w, records[0].ID)
		}
	})

	b.Run("list_rule_indexed_filter", func(b *testing.B) {
		f, records := benchFixture(b, benchdata.Entity)
		want := min(20, (len(records)+99)/100)
		body := `{"filter":{"field":"group","op":"eq","value":0},"limit":20}`
		b.ReportAllocs()
		for b.Loop() {
			w := benchRequest(b, f, f.data, "owner", http.MethodPost, benchBase+"/query", body, "")
			var page struct {
				Items []json.RawMessage
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != want {
				b.Fatalf("list response: status=%d body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), `"owner":"alice"`) {
				b.Fatalf("list content: %s", w.Body.String())
			}
		}
	})

	b.Run("post_record", func(b *testing.B) {
		f, _ := benchFixture(b, benchdata.Entity)
		b.ReportAllocs()
		for b.Loop() {
			w := benchRequest(b, f, f.data, "owner", http.MethodPost, benchBase, `{"owner":"alice","group":1,"title":"created","body":"created body","rank":1,"tags":["new"]}`, "")
			if w.Code != http.StatusCreated || w.Header().Get("Location") == "" {
				b.Fatalf("post response: status=%d body=%s", w.Code, w.Body.String())
			}
			checkBenchRecord(b, w, "")
		}
	})

	b.Run("batch_create_100", func(b *testing.B) {
		f, _ := benchFixture(b, benchdata.Entity)
		operations := make([]string, 100)
		for i := range operations {
			operations[i] = `{"op":"create","entity":"bench_items","data":{"owner":"alice","group":1,"title":"created","body":"created body","rank":1,"tags":["new"]}}`
		}
		body := `{"operations":[` + strings.Join(operations, ",") + `]}`
		b.ReportAllocs()
		for b.Loop() {
			w := benchRequest(b, f, f.data, "owner", http.MethodPost, "/api/v1/batch", body, "")
			var result struct{ Results []any }
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Results) != 100 {
				b.Fatalf("batch create response: status=%d body=%s", w.Code, w.Body.String())
			}
		}
	})

	b.Run("batch_update_100", func(b *testing.B) {
		f, _ := benchFixture(b, benchdata.Entity)
		create := `{"op":"create","entity":"bench_items","data":{"owner":"alice","group":1,"title":"created","body":"created body","rank":1,"tags":["new"]}}`
		w := benchRequest(b, f, f.data, "owner", http.MethodPost, "/api/v1/batch", `{"operations":[`+create+strings.Repeat(","+create, 99)+`]}`, "")
		var created struct{ Results []struct{ ID string } }
		if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || len(created.Results) != 100 {
			b.Fatalf("batch create response: status=%d body=%s", w.Code, w.Body.String())
		}
		ids := make([]string, 0, 100)
		for _, record := range created.Results {
			ids = append(ids, record.ID)
		}
		revision := 1
		b.ReportAllocs()
		for b.Loop() {
			operations := make([]string, len(ids))
			for i, id := range ids {
				operations[i] = fmt.Sprintf(`{"op":"update","entity":"bench_items","id":%q,"if_match":%d,"merge":{"rank":%d}}`, id, revision, revision+1)
			}
			body := `{"operations":[` + strings.Join(operations, ",") + `]}`
			w := benchRequest(b, f, f.data, "owner", http.MethodPost, "/api/v1/batch", body, "")
			var result struct{ Results []any }
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Results) != 100 {
				b.Fatalf("batch update response: status=%d body=%s", w.Code, w.Body.String())
			}
			revision++
		}
	})

	b.Run("patch_merge", func(b *testing.B) {
		f, records := benchFixture(b, benchdata.Entity)
		path := benchBase + "/" + records[0].ID
		value := 0
		b.ReportAllocs()
		for b.Loop() {
			value++
			body := fmt.Sprintf(`{"rank":%d}`, value)
			w := benchRequest(b, f, f.data, "owner", http.MethodPatch, path, body, "*")
			if w.Code != http.StatusOK || w.Header().Get("ETag") == "" || !strings.Contains(w.Body.String(), fmt.Sprintf(`"rank":%d`, value)) {
				b.Fatalf("merge patch response: status=%d body=%s", w.Code, w.Body.String())
			}
		}
	})

	b.Run("patch_tags_array", func(b *testing.B) {
		f, records := benchFixture(b, benchdata.Entity)
		path := benchBase + "/" + records[0].ID
		value := 0
		b.ReportAllocs()
		for b.Loop() {
			value++
			body := fmt.Sprintf(`{"tags":["tag-%d"]}`, value)
			w := benchRequest(b, f, f.data, "owner", http.MethodPatch, path, body, "*")
			if w.Code != http.StatusOK || w.Header().Get("ETag") == "" || !strings.Contains(w.Body.String(), fmt.Sprintf(`"tags":["tag-%d"]`, value)) {
				b.Fatalf("array patch response: status=%d body=%s", w.Code, w.Body.String())
			}
		}
	})

	b.Run("publish_add_index", benchmarkPublishAddIndex)
}

func benchmarkPublishAddIndex(b *testing.B) {
	baseDefinition := strings.Replace(benchdata.Entity, `"indexes": ["owner", "group"]`, `"indexes": ["owner"]`, 1)
	f, records := benchFixture(b, baseDefinition)
	indexedDefinition := benchdata.Entity
	path := benchBase + "/" + records[0].ID
	stop := make(chan struct{})
	done := make(chan struct{})
	started := make(chan time.Time, 1)
	readErr := make(chan error, 1)
	var maxRead atomic.Int64
	var publicationEnd atomic.Int64
	var publicationActive atomic.Bool
	defer func() {
		close(stop)
		<-done
	}()
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			start := time.Now()
			select {
			case started <- start:
			default:
			}
			w := doBenchRequest(f, f.data, "owner", http.MethodGet, path, "", "")
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), records[0].ID) {
				select {
				case readErr <- fmt.Errorf("concurrent get: status=%d body=%s", w.Code, w.Body.String()):
				default:
				}
				return
			}
			elapsed := time.Since(start)
			if publicationActive.Load() || start.UnixNano() <= publicationEnd.Load() {
				for old := maxRead.Load(); elapsed.Nanoseconds() > old; old = maxRead.Load() {
					if maxRead.CompareAndSwap(old, elapsed.Nanoseconds()) {
						break
					}
				}
			}
		}
	}()
	<-started
	b.ReportAllocs()
	first := true
	for b.Loop() {
		var w *httptest.ResponseRecorder
		if !first {
			b.StopTimer()
			w = benchRequest(b, f, f.admin, "admin", http.MethodPut, adminBase+"/bench_items", baseDefinition, "")
			if w.Code != http.StatusOK {
				b.Fatalf("remove index publication: status=%d body=%s", w.Code, w.Body.String())
			}
		}
		first = false
		b.StartTimer()
		publicationActive.Store(true)
		w = benchRequest(b, f, f.admin, "admin", http.MethodPut, adminBase+"/bench_items", indexedDefinition, "")
		endedAt := time.Now()
		publicationEnd.Store(endedAt.UnixNano())
		publicationActive.Store(false)
		if w.Code != http.StatusOK {
			b.Fatalf("add index publication: status=%d body=%s", w.Code, w.Body.String())
		}
	}
	select {
	case err := <-readErr:
		b.Fatal(err)
	default:
	}
	b.ReportMetric(float64(maxRead.Load())/float64(time.Millisecond), "max-read-wait-ms")
}

func benchFixture(b *testing.B, definition string) (fixture, []benchdata.Record) {
	b.Helper()
	f := setup(b, false)
	w := benchRequest(b, f, f.admin, "admin", http.MethodPost, adminBase, definition, "")
	if w.Code != http.StatusCreated {
		b.Fatalf("publish definition: status=%d body=%s", w.Code, w.Body.String())
	}
	records := benchdata.Generate(benchdata.Records())
	for i := range records {
		var data map[string]any
		if err := json.Unmarshal(records[i].Data, &data); err != nil {
			b.Fatal(err)
		}
		// The reader of the fixture takes the place of one owner in ten.
		if data["owner"] != benchdata.SearchOwner {
			continue
		}
		data["owner"] = "alice"
		encoded, err := json.Marshal(data)
		if err != nil {
			b.Fatal(err)
		}
		records[i].Data = encoded
	}
	const batchSize = 2000
	for start := 0; start < len(records); start += batchSize {
		end := min(start+batchSize, len(records))
		if err := f.db.WithTx(context.Background(), func(tx store.Tx) error {
			for _, record := range records[start:end] {
				if err := tx.InsertRecord(context.Background(), "bench_items", store.Record{ID: record.ID, Data: record.Data, SchemaVersion: 1}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			b.Fatal(err)
		}
	}
	return f, records
}

func benchRequest(b *testing.B, f fixture, handler http.Handler, user, method, path, body, match string) *httptest.ResponseRecorder {
	b.Helper()
	return doBenchRequest(f, handler, user, method, path, body, match)
}

func doBenchRequest(f fixture, handler http.Handler, user, method, path, body, match string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func checkBenchRecord(b *testing.B, w *httptest.ResponseRecorder, id string) {
	b.Helper()
	var record struct {
		ID   string         `json:"id"`
		Data map[string]any `json:"data"`
	}
	if w.Code != http.StatusOK && w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &record) != nil || id != "" && record.ID != id || record.Data == nil {
		b.Fatalf("record response: status=%d body=%s", w.Code, w.Body.String())
	}
}
