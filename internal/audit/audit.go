package audit

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/store"
)

type Sink interface{ Record(store.AuditEntry) }
type writer struct {
	s interface {
		AppendAudit(context.Context, store.AuditEntry) error
	}
	ch             chan store.AuditEntry
	mu             sync.Mutex
	minute         time.Time
	count, dropped uint64
	now            func() time.Time
	max            int
	closed         bool
	done           chan struct{}
	ctx            context.Context
	cancel         context.CancelFunc
	critical       sync.WaitGroup
}

func New(s interface {
	AppendAudit(context.Context, store.AuditEntry) error
}) *writer {
	ctx, cancel := context.WithCancel(context.Background())
	w := &writer{s: s, ch: make(chan store.AuditEntry, 256), now: time.Now, max: 1000, done: make(chan struct{}), ctx: ctx, cancel: cancel}
	go w.run()
	return w
}
func (w *writer) Record(e store.AuditEntry) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if e.Action != "access_denied" {
		w.critical.Add(1)
		w.mu.Unlock()
		defer w.critical.Done()
		w.write(e)
		return
	}
	now := w.now()
	window := now.Truncate(time.Minute)
	if !window.Equal(w.minute) {
		if w.dropped > 0 {
			slog.Warn("audit events discarded", "count", w.dropped)
		}
		w.minute, w.count, w.dropped = window, 0, 0
	}
	if int(w.count) >= w.max {
		w.dropped++
		w.mu.Unlock()
		return
	}
	w.count++
	select {
	case w.ch <- e:
	default:
		w.dropped++
	}
	w.mu.Unlock()
}

// Close prevents new writes and waits for accepted events to be persisted.
func (w *writer) Close(ctx context.Context) error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.ch)
	}
	w.mu.Unlock()
	select {
	case <-w.done:
		w.cancel()
		return nil
	case <-ctx.Done():
		w.cancel()
		return ctx.Err()
	}
}
func (w *writer) run() {
	defer close(w.done)
	defer w.critical.Wait()
	for e := range w.ch {
		if w.ctx.Err() != nil {
			return
		}
		w.write(e)
	}
}
func (w *writer) write(e store.AuditEntry) {
	ctx, cancel := context.WithTimeout(w.ctx, 2*time.Second)
	defer cancel()
	if err := w.s.AppendAudit(ctx, e); err != nil {
		slog.Warn("audit write failed", "error", err)
	}
}
func Entry(action, actor, method, path string, status int) store.AuditEntry {
	return store.AuditEntry{ID: uuid.NewString(), Action: action, Actor: actor, Details: method + " " + path + " status=" + itoa(status), OccurredAt: time.Now().UTC()}
}
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
