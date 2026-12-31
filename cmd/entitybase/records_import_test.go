package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/apiclient"
	"github.com/sandrolain/entitybase/internal/recordfile"
)

func importClient(t *testing.T, transport recordsTransport) *recordsAPIClient {
	t.Helper()
	client, err := newRecordsAPIClient("https://example.com", apiclient.StaticToken("private-token"), transport)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func writeImportFile(t *testing.T, records []recordfile.Record) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "records.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := recordfile.NewWriter(f)
	if err = w.Header(); err != nil {
		t.Fatal(err)
	}
	for _, rec := range records {
		if err = w.Write(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func metadataResponse() string {
	return `{"schema":{"type":"object"},"relations":[],"assigned":["server","profile.internal"],"operations":["create"]}`
}

func TestImportPreflightsOncePrunesAssignedAndBatchesInOrder(t *testing.T) {
	id1, id2 := "00000000-0000-7000-8000-000000000001", "00000000-0000-7000-8000-000000000002"
	path := writeImportFile(t, []recordfile.Record{{Entity: "tasks", ID: id1, Data: map[string]any{"server": "x", "profile": map[string]any{"internal": "y"}, "name": "first"}}, {Entity: "tasks", ID: id2, Data: map[string]any{"server": "x", "profile": map[string]any{"keep": true}}}})
	metadata, batches := 0, 0
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v1/entities/tasks/metadata":
			metadata++
			return response(200, metadataResponse()), nil
		case "/api/v1/batch":
			batches++
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"server"`) || strings.Contains(string(body), `"internal"`) {
				t.Fatalf("assigned data sent: %s", body)
			}
			return response(200, `{"results":[{"status":201},{"status":200}]}`), nil
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
			return nil, nil
		}
	})
	var stderr strings.Builder
	cmd := testCommand()
	cmd.SetErr(&stderr)
	if err := importRecords(context.Background(), cmd, client, path, 1<<20, "", "fail", false); err != nil {
		t.Fatal(err)
	}
	if metadata != 1 || batches != 1 || !strings.Contains(stderr.String(), "created 1, already present 1, skipped 0, not sent 0") || !strings.Contains(stderr.String(), "field profile.internal is set by the server, removed from 1 records") {
		t.Fatalf("metadata=%d batches=%d output=%s", metadata, batches, stderr.String())
	}
}

func TestImportRejectsDuplicateCycleCreatePermissionAndOversizeBeforeBatch(t *testing.T) {
	id := "00000000-0000-7000-8000-000000000001"
	for _, tc := range []struct {
		name    string
		records []recordfile.Record
		meta    string
		max     int64
		want    string
	}{
		{"duplicate", []recordfile.Record{{Entity: "tasks", ID: id, Data: map[string]any{}}, {Entity: "tasks", ID: id, Data: map[string]any{}}}, metadataResponse(), 1 << 20, "duplicate ID"},
		{"cycle", []recordfile.Record{{Entity: "tasks", ID: id, Data: map[string]any{"parent": id}}}, `{"schema":{"type":"object"},"relations":[{"field":"parent","entity":"tasks","kind":"one"}],"operations":["create"]}`, 1 << 20, "  entity tasks"},
		{"denied", []recordfile.Record{{Entity: "tasks", ID: id, Data: map[string]any{}}}, `{"schema":{"type":"object"},"operations":["read"]}`, 1 << 20, "create is not allowed"},
		{"oversize", []recordfile.Record{{Entity: "tasks", ID: id, Data: map[string]any{}}}, metadataResponse(), 2, "exceeds --max-size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeImportFile(t, tc.records)
			calls := 0
			client := importClient(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if strings.HasSuffix(r.URL.Path, "/metadata") {
					return response(200, tc.meta), nil
				}
				t.Fatal("unexpected write")
				return nil, nil
			})
			var stderr strings.Builder
			cmd := testCommand()
			cmd.SetErr(&stderr)
			err := importRecords(context.Background(), cmd, client, path, tc.max, "", "fail", false)
			if err == nil || !strings.Contains(err.Error()+stderr.String(), tc.want) {
				t.Fatalf("error=%v stderr=%s", err, stderr.String())
			}
		})
	}
}

func TestImportAssignedIDsWritesCopyThenImportsIt(t *testing.T) {
	path := writeImportFile(t, []recordfile.Record{{Entity: "tasks", Data: map[string]any{"name": "x"}}})
	copyPath := filepath.Join(t.TempDir(), "with-ids.jsonl")
	batches := 0
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, metadataResponse()), nil
		}
		batches++
		return response(200, `{"results":[{"status":201}]}`), nil
	})
	var stderr strings.Builder
	cmd := testCommand()
	cmd.SetErr(&stderr)
	if err := importRecords(context.Background(), cmd, client, path, 1<<20, copyPath, "fail", false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	data, _ := os.ReadFile(copyPath)
	if !strings.Contains(string(data), `"id":"`) || !strings.Contains(stderr.String(), "use that file to repeat") || batches != 1 {
		t.Fatalf("copy=%s output=%s", data, stderr.String())
	}
	if err := importRecords(context.Background(), cmd, client, path, 1<<20, copyPath, "fail", false); err == nil || batches != 1 {
		t.Fatal("existing copy was overwritten")
	}
}

func TestImportCheckValidatesSchemaAndWritesNothing(t *testing.T) {
	id := "00000000-0000-7000-8000-000000000001"
	path := writeImportFile(t, []recordfile.Record{{Entity: "tasks", ID: id, Data: map[string]any{"name": "ok"}}})
	batches := 0
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, `{"schema":{"type":"object","required":["name","owner"],"properties":{"name":{"type":"string"},"owner":{"type":"string"}}},"assigned":["owner"],"operations":["create"]}`), nil
		}
		batches++
		return response(500, `{}`), nil
	})
	var out strings.Builder
	cmd := testCommand()
	cmd.SetOut(&out)
	if err := importRecords(context.Background(), cmd, client, path, 1<<20, "", "fail", true); err != nil {
		t.Fatal(err)
	}
	if batches != 0 || !strings.Contains(out.String(), "1 records checked, 0 with warnings. Server rules and references") {
		t.Fatalf("batches=%d output=%s", batches, out.String())
	}
}

func TestImportSkip409VerifiesAndRetriesGroup(t *testing.T) {
	id1, id2 := "00000000-0000-7000-8000-000000000001", "00000000-0000-7000-8000-000000000002"
	path := writeImportFile(t, []recordfile.Record{{Entity: "tasks", ID: id1, Data: map[string]any{}}, {Entity: "tasks", ID: id2, Data: map[string]any{}}})
	batch := 0
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, metadataResponse()), nil
		}
		if r.URL.Path == "/api/v1/batch" {
			batch++
			if batch == 1 {
				return response(409, `{"title":"Conflict","index":0}`), nil
			}
			var body struct {
				Operations []json.RawMessage `json:"operations"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.Operations) != 1 {
				t.Fatalf("retry ops=%d", len(body.Operations))
			}
			return response(200, `{"results":[{"status":201}]}`), nil
		}
		if strings.HasSuffix(r.URL.Path, "/"+id1) {
			return response(200, `{}`), nil
		}
		t.Fatalf("unexpected %s", r.URL.Path)
		return nil, nil
	})
	var stderr strings.Builder
	cmd := testCommand()
	cmd.SetErr(&stderr)
	if err := importRecords(context.Background(), cmd, client, path, 1<<20, "", "skip", false); err != nil {
		t.Fatal(err)
	}
	if batch != 2 || !strings.Contains(stderr.String(), "created 1, already present 0, skipped 1, not sent 0") {
		t.Fatalf("batches=%d summary=%s", batch, stderr.String())
	}
}

func TestImportErrorRedactsRecordAndPrintsLocationAndSummary(t *testing.T) {
	id := "00000000-0000-7000-8000-000000000001"
	path := writeImportFile(t, []recordfile.Record{{Entity: "tasks", ID: id, Data: map[string]any{"secret": "never-print-this"}}})
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, metadataResponse()), nil
		}
		return response(422, `{"title":"Invalid","index":0,"errors":[{"path":"secret","value":"never-print-this"}]}`), nil
	})
	var stderr strings.Builder
	cmd := testCommand()
	cmd.SetErr(&stderr)
	err := importRecords(context.Background(), cmd, client, path, 1<<20, "", "fail", false)
	if err == nil {
		t.Fatal("expected import failure")
	}
	out := stderr.String() + err.Error()
	for _, want := range []string{"line 2", "entity tasks", "422", "Invalid", "fields secret", "created 0, already present 0, skipped 0, not sent 1", "repeat the same command"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q: %s", want, out)
		}
	}
	if strings.Contains(out, "never-print-this") || strings.Contains(out, "private-token") {
		t.Fatalf("sensitive content leaked: %s", out)
	}
}

func TestImportGroupLimitsOperations(t *testing.T) {
	states := make([]recordfile.Record, 101)
	for i := range states {
		states[i] = recordfile.Record{Entity: "tasks", ID: fmt.Sprintf("00000000-0000-7000-8000-%012d", i+1), Data: map[string]any{}}
	}
	batches := []int{}
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		var body struct {
			Operations []json.RawMessage `json:"operations"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		batches = append(batches, len(body.Operations))
		results := strings.TrimSuffix(strings.Repeat(`{"status":201},`, len(body.Operations)), ",")
		return response(200, `{"results":[`+results+`]}`), nil
	})
	if err := sendImport(context.Background(), testCommand(), client, states, nil, "fail"); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 || batches[0] != 100 || batches[1] != 1 {
		t.Fatalf("batches=%v", batches)
	}
}

func TestImportUsesByteLimitAndRejectsMissingIDWithoutFlag(t *testing.T) {
	id1, id2 := "00000000-0000-7000-8000-000000000001", "00000000-0000-7000-8000-000000000002"
	path := writeImportFile(t, []recordfile.Record{{Entity: "tasks", ID: id1, Data: map[string]any{"large": strings.Repeat("a", 600<<10)}}, {Entity: "tasks", ID: id2, Data: map[string]any{"large": strings.Repeat("b", 600<<10)}}})
	batches := 0
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, metadataResponse()), nil
		}
		batches++
		return response(200, `{"results":[{"status":201}]}`), nil
	})
	if err := importRecords(context.Background(), testCommand(), client, path, 2<<20, "", "fail", false); err != nil {
		t.Fatal(err)
	}
	if batches != 2 {
		t.Fatalf("byte-limited batches = %d", batches)
	}
	missing := writeImportFile(t, []recordfile.Record{{Entity: "tasks", Data: map[string]any{}}})
	if err := importRecords(context.Background(), testCommand(), client, missing, 1<<20, "", "fail", false); err == nil || !strings.Contains(err.Error(), "use --assign-ids") {
		t.Fatalf("missing ID error = %v", err)
	}
}

func TestImportCheckRejectsSchemaWithoutBatch(t *testing.T) {
	id := "00000000-0000-7000-8000-000000000001"
	path := writeImportFile(t, []recordfile.Record{{Entity: "tasks", ID: id, Data: map[string]any{"name": 42}}})
	batches := 0
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, `{"schema":{"type":"object","properties":{"name":{"type":"string"}}},"operations":["create"]}`), nil
		}
		batches++
		return response(200, `{}`), nil
	})
	err := importRecords(context.Background(), testCommand(), client, path, 1<<20, "", "fail", true)
	if err == nil || batches != 0 {
		t.Fatalf("error=%v batches=%d", err, batches)
	}
}

func TestImportStopsAfterTheCurrentGroup(t *testing.T) {
	records := make([]recordfile.Record, importBatchRecords+1)
	for i := range records {
		records[i] = recordfile.Record{Entity: "tasks", ID: fmt.Sprintf("00000000-0000-7000-8000-%012d", i), Data: map[string]any{}}
	}
	ctx, cancel := context.WithCancel(context.Background())
	batches := 0
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, metadataResponse()), nil
		}
		batches++
		cancel()
		if r.Context().Err() != nil {
			t.Error("the group in progress was interrupted")
		}
		return response(200, `{"results":[`+strings.Repeat(`{"status":201},`, importBatchRecords-1)+`{"status":201}]}`), nil
	})
	var stderr strings.Builder
	cmd := testCommand()
	cmd.SetErr(&stderr)
	err := importRecords(ctx, cmd, client, writeImportFile(t, records), 1<<20, "", "fail", false)
	if err == nil || batches != 1 || !strings.Contains(stderr.String(), "created 100, already present 0, skipped 0, not sent 1") {
		t.Fatalf("err=%v batches=%d output=%s", err, batches, stderr.String())
	}
}

func TestImportGroupLimitsReferences(t *testing.T) {
	links := make([]any, 11)
	for i := range links {
		links[i] = "00000000-0000-7000-8000-000000000001"
	}
	records := make([]recordfile.Record, 100)
	for i := range records {
		records[i] = recordfile.Record{Entity: "tasks", ID: fmt.Sprintf("00000000-0000-7000-8000-%012d", i+2), Data: map[string]any{"links": links}}
	}
	sizes := []int{}
	client := importClient(t, func(r *http.Request) (*http.Response, error) {
		var body struct {
			Operations []json.RawMessage `json:"operations"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sizes = append(sizes, len(body.Operations))
		return response(200, `{"results":[`+strings.TrimSuffix(strings.Repeat(`{"status":201},`, len(body.Operations)), ",")+`]}`), nil
	})
	relations := map[string][]recordfile.Relation{"tasks": {{Field: "links", TargetEntity: "people", Many: true}}}
	if err := sendImport(context.Background(), testCommand(), client, records, relations, "fail"); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(sizes) != "[90 10]" {
		t.Fatalf("groups=%v", sizes)
	}
}

func TestDeleteImportPathKeepsTheEmptyObject(t *testing.T) {
	data := map[string]any{"profile": map[string]any{"internal": 1}}
	if !deleteImportPath(data, "profile.internal") || fmt.Sprint(data) != "map[profile:map[]]" || deleteImportPath(data, "profile.internal") {
		t.Fatalf("data=%v", data)
	}
}
