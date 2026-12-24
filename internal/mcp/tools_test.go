package mcp

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestRecordIDsMustBeUUIDsBeforeRouting(t *testing.T) {
	calls := 0
	tool := &tools{server: &Server{data: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusNotFound)
	})}}
	for _, run := range []func() (string, error){
		func() (string, error) { return tool.get(context.Background(), arguments{Entity: "items", ID: "trash"}) },
		func() (string, error) {
			return tool.update(context.Background(), arguments{Entity: "items", ID: "trash"})
		},
		func() (string, error) {
			return tool.remove(context.Background(), arguments{Entity: "items", ID: "trash"})
		},
		func() (string, error) {
			return tool.create(context.Background(), arguments{Entity: "items", ID: "trash"})
		},
	} {
		if _, err := run(); err == nil {
			t.Fatal("invalid id accepted")
		}
	}
	if calls != 0 {
		t.Fatalf("invalid ids reached data API %d times", calls)
	}
}

func TestExpandRejectsCommaInsideItem(t *testing.T) {
	tool := &tools{server: &Server{data: http.NotFoundHandler()}}
	if _, err := tool.get(context.Background(), arguments{Entity: "items", ID: "00000000-0000-7000-8000-000000000001", Expand: []string{"a,b"}}); err == nil {
		t.Fatal("comma separated expand item accepted")
	}
}

func TestOversizedWriteReturnsReducedResultAndCapsRecorder(t *testing.T) {
	var recorder *boundedRecorder
	tool := &tools{server: &Server{data: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"7"`)
		w.WriteHeader(http.StatusCreated)
		n, _ := w.Write([]byte(strings.Repeat("x", maxResultBytes+100)))
		_ = n
		recorder = w.(*boundedRecorder)
	})}}
	out, err := tool.create(context.Background(), arguments{Entity: "items", Data: []byte(`{}`)})
	if err != nil {
		t.Fatalf("successful write returned error: %v", err)
	}
	if !strings.Contains(out, `"revision":7`) || !strings.Contains(out, "record too large to return") {
		t.Fatalf("unexpected reduced result: %s", out)
	}
	if recorder.body.Len() != maxResultBytes {
		t.Fatalf("recorder buffered %d bytes, want limit", recorder.body.Len())
	}
}

func TestOversizedUpdateAndDeleteDoNotFailAfterWrite(t *testing.T) {
	for _, operation := range []string{"update", "delete"} {
		t.Run(operation, func(t *testing.T) {
			tool := &tools{server: &Server{data: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("ETag", `"8"`)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(strings.Repeat("x", maxResultBytes+3)))
			})}}
			var err error
			var out string
			if operation == "update" {
				out, err = tool.update(context.Background(), arguments{Entity: "items", ID: "00000000-0000-7000-8000-000000000001", Data: []byte(`{}`)})
			} else {
				out, err = tool.remove(context.Background(), arguments{Entity: "items", ID: "00000000-0000-7000-8000-000000000001"})
			}
			if err != nil {
				t.Fatalf("successful %s returned error: %v", operation, err)
			}
			if operation == "delete" && !strings.Contains(out, "record too large to return") {
				t.Fatalf("delete result was not reduced: %s", out)
			}
		})
	}
}

func TestOversizedReadIsErrorAndRecorderIsCapped(t *testing.T) {
	var recorder *boundedRecorder
	tool := &tools{server: &Server{data: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxResultBytes+100)))
		recorder = w.(*boundedRecorder)
	})}}
	_, err := tool.get(context.Background(), arguments{Entity: "items", ID: "00000000-0000-7000-8000-000000000001"})
	if err == nil {
		t.Fatal("oversized read accepted")
	}
	if recorder.body.Len() != maxResultBytes {
		t.Fatalf("recorder buffered %d bytes, want limit", recorder.body.Len())
	}
}
