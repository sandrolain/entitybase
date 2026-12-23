package audit

import (
	"context"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

type capture struct {
	got chan store.AuditEntry
}

func (c *capture) AppendAudit(_ context.Context, e store.AuditEntry) error {
	c.got <- e
	return nil
}

func TestWriterCapsOnlyDenialsAndDrains(t *testing.T) {
	c := &capture{got: make(chan store.AuditEntry, 10)}
	w := New(c)
	w.max = 1
	w.Record(store.AuditEntry{Action: "access_denied"})
	w.Record(store.AuditEntry{Action: "access_denied"})
	for _, action := range []string{"create", "publish", "correct", "enable", "disable", "jwks_reload_success"} {
		w.Record(store.AuditEntry{Action: action})
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(c.got); got != 7 {
		t.Fatalf("writes = %d, want 7", got)
	}
	w.Record(store.AuditEntry{Action: "access_denied"})
	if got := len(c.got); got != 7 {
		t.Fatalf("writes after close = %d", got)
	}
}

type blockedCapture struct {
	started chan struct{}
}

func (c *blockedCapture) AppendAudit(ctx context.Context, _ store.AuditEntry) error {
	close(c.started)
	<-ctx.Done()
	return ctx.Err()
}

func TestWriterCloseTimeout(t *testing.T) {
	c := &blockedCapture{started: make(chan struct{})}
	w := New(c)
	w.Record(store.AuditEntry{Action: "access_denied"})
	<-c.started
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := w.Close(ctx); err != context.DeadlineExceeded {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-w.done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}

type congestedCapture struct {
	started  chan struct{}
	release  chan struct{}
	critical chan store.AuditEntry
}

func (c *congestedCapture) AppendAudit(ctx context.Context, e store.AuditEntry) error {
	if e.Action != "access_denied" {
		c.critical <- e
		return nil
	}
	select {
	case <-c.started:
	default:
		close(c.started)
	}
	select {
	case <-c.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestCriticalAuditBypassesFullDenialQueue(t *testing.T) {
	c := &congestedCapture{started: make(chan struct{}), release: make(chan struct{}), critical: make(chan store.AuditEntry, 1)}
	w := New(c)
	w.Record(store.AuditEntry{Action: "access_denied"})
	<-c.started
	for range cap(w.ch) + 1 {
		w.Record(store.AuditEntry{Action: "access_denied"})
	}
	w.Record(store.AuditEntry{Action: "jwks_reload_success"})
	if len(c.critical) != 1 {
		t.Error("critical event discarded")
	}
	close(c.release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
