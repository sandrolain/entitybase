package api

import (
	"testing"

	"github.com/sandrolain/entitybase/internal/store"
)

func TestExpandedDocumentsHaveAggregateByteLimit(t *testing.T) {
	e := &recordExpander{remainingBytes: maxExpandedBytes}
	first := store.Record{Data: make([]byte, 6<<20)}
	if err := e.consume(first); err != nil {
		t.Fatalf("first document rejected: %v", err)
	}
	second := store.Record{Data: make([]byte, 5<<20)}
	if err := e.consume(second); err == nil {
		t.Fatal("aggregate expanded size over 10 MiB was accepted")
	}
}
