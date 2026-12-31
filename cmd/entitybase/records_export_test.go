package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/sandrolain/entitybase/internal/apiclient"
)

type recordsTransport func(*http.Request) (*http.Response, error)

func (f recordsTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestExportTwoPassKeepsNumbersAndAppliesChanges(t *testing.T) {
	var feed int
	transport := recordsTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, `{"files":[],"secrets":[]}`), nil
		}
		feed++
		switch feed {
		case 1:
			return response(200, `{"cursor":"c0","more":true,"changes":[]}`), nil
		case 2:
			return response(200, `{"cursor":"c1","more":false,"changes":[{"op":"upsert","key":"a","record":{"id":"00000000-0000-7000-8000-000000000001","data":{"n":123456789012345678901234567890}}},{"op":"upsert","key":"b","record":{"id":"00000000-0000-7000-8000-000000000002","data":{"old":true}}}]}`), nil
		case 3:
			if r.URL.Query().Get("since") != "c1" {
				t.Fatalf("incremental since = %q", r.URL.Query().Get("since"))
			}
			return response(200, `{"cursor":"c2","more":false,"changes":[{"op":"upsert","key":"a","record":{"id":"00000000-0000-7000-8000-000000000001","data":{"n":123456789012345678901234567890,"new":true}}},{"op":"remove","key":"b"}]}`), nil
		default:
			t.Fatalf("unexpected feed request %d", feed)
			return nil, nil
		}
	})
	client, _ := newRecordsAPIClient("http://127.0.0.1:8080", apiclient.StaticToken(""), transport)
	path := filepath.Join(t.TempDir(), "records.jsonl")
	if err := exportRecords(context.Background(), testCommand(), client, path, []string{"tasks"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, `123456789012345678901234567890`) || strings.Contains(got, `"old"`) || strings.Contains(got, `"b"`) || !strings.Contains(got, `"new":true`) {
		t.Fatalf("unexpected export: %s", got)
	}
}

func TestExportGoneOnceRestartsAndTwiceFails(t *testing.T) {
	for _, tc := range []struct {
		name    string
		gone    int
		wantErr bool
	}{{"once", 1, false}, {"twice", 2, true}} {
		t.Run(tc.name, func(t *testing.T) {
			feeds := 0
			transport := recordsTransport(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/metadata") {
					return response(200, `{}`), nil
				}
				feeds++
				if feeds <= tc.gone {
					return response(410, `{}`), nil
				}
				return response(200, fmt.Sprintf(`{"cursor":"c%d","more":false,"changes":[]}`, feeds)), nil
			})
			client, _ := newRecordsAPIClient("http://127.0.0.1:8080", apiclient.StaticToken(""), transport)
			_, _, err := collectEntity(context.Background(), client, "tasks")
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestExportRefusesExistingAndCleansTempOnRequestError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateRecordExportArgs(path, []string{"tasks"}); err == nil {
		t.Fatal("existing file accepted")
	}
	_ = os.Remove(path)
	client, _ := newRecordsAPIClient("http://127.0.0.1:8080", apiclient.StaticToken(""), recordsTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, `{}`), nil
		}
		return response(403, `{}`), nil
	}))
	if err := exportRecords(context.Background(), testCommand(), client, path, []string{"tasks"}); err == nil {
		t.Fatal("expected request error")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary file remains: %v", entries)
	}
}

func TestExportRetries429ThenSucceeds(t *testing.T) {
	feeds := 0
	transport := recordsTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, `{}`), nil
		}
		feeds++
		if feeds == 1 {
			resp := response(429, `{}`)
			resp.Header.Set("Retry-After", "0")
			return resp, nil
		}
		return response(200, fmt.Sprintf(`{"cursor":"c%d","more":false,"changes":[]}`, feeds)), nil
	})
	client, _ := newRecordsAPIClient("http://127.0.0.1:8080", apiclient.StaticToken(""), transport)
	if _, _, err := collectEntity(context.Background(), client, "tasks"); err != nil {
		t.Fatal(err)
	}
	if feeds != 2 {
		t.Fatalf("feed requests = %d", feeds)
	}
}

func TestExportRecordRemovedAndRestoredIsWrittenOnce(t *testing.T) {
	const record = `{"op":"upsert","key":"a","record":{"id":"00000000-0000-7000-8000-000000000001","data":{"list":[]}}}`
	transport := recordsTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, `{}`), nil
		}
		return response(200, `{"cursor":"same","more":false,"changes":[`+record+`,{"op":"remove","key":"a"},`+record+`]}`), nil
	})
	client, _ := newRecordsAPIClient("http://127.0.0.1:8080", apiclient.StaticToken(""), transport)
	path := filepath.Join(t.TempDir(), "records.jsonl")
	if err := exportRecords(context.Background(), testCommand(), client, path, []string{"tasks"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Count(string(data), "\n") != 2 || !strings.Contains(string(data), `"list":[]`) {
		t.Fatalf("err=%v export=%s", err, data)
	}
}

func TestExportWarnsWhenRecordsKeepChanging(t *testing.T) {
	feeds := 0
	transport := recordsTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/metadata") {
			return response(200, `{}`), nil
		}
		feeds++
		return response(200, fmt.Sprintf(`{"cursor":"c%d","more":%t,"changes":[]}`, feeds, feeds%2 == 1)), nil
	})
	client, _ := newRecordsAPIClient("http://127.0.0.1:8080", apiclient.StaticToken(""), transport)
	var stderr strings.Builder
	cmd := testCommand()
	cmd.SetErr(&stderr)
	if err := exportRecords(context.Background(), cmd, client, filepath.Join(t.TempDir(), "out"), []string{"tasks"}); err != nil {
		t.Fatal(err)
	}
	if feeds != 2*maxExportPasses || !strings.Contains(stderr.String(), "kept changing") {
		t.Fatalf("feeds=%d output=%s", feeds, stderr.String())
	}
}

func testCommand() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetErr(io.Discard)
	return cmd
}
