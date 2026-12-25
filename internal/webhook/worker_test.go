package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func setup(t *testing.T, target string) (*sqlite.DB, *catalog.Catalog, store.Delivery) {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "outbox.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	definition := []byte(`{"name":"items","schema":{"type":"object","properties":{"value":{"type":"string"}}},"webhooks":[{"name":"hook","events":["create"],"url":"` + target + `","secretEnv":"HOOK_SECRET"}]}`)
	e, err := registry.Parse(definition)
	if err != nil {
		t.Fatal(err)
	}
	c, err := catalog.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Publish(ctx, []string{"items"}, func(tx store.Tx) error {
		_, err := tx.PublishEntity(ctx, catalog.Schema(e), definition, e.Hash(), "test")
		if err != nil {
			return err
		}
		return tx.InsertRecord(ctx, "items", store.Record{ID: "record-1", Revision: 1, SchemaVersion: 1, Data: []byte(`{"value":"hello"}`)})
	}, e); err != nil {
		t.Fatal(err)
	}
	due, err := db.DueDeliveries(ctx, time.Now().Add(time.Second), 50)
	if err != nil || len(due) != 1 {
		t.Fatalf("due=%+v err=%v", due, err)
	}
	return db, c, due[0]
}

func TestDeliverySignatureAndSuccess(t *testing.T) {
	t.Setenv("HOOK_SECRET", "test-secret")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request headers/method: %s %+v", r.Method, r.Header)
		}
		if r.Header.Get("X-Entitybase-Event-Id") == "" {
			t.Error("missing event id")
		}
		ts := r.Header.Get("X-Entitybase-Timestamp")
		if _, err := strconv.ParseInt(ts, 10, 64); err != nil {
			t.Errorf("timestamp=%q", ts)
		}
		mac := hmac.New(sha256.New, []byte("test-secret"))
		_, _ = mac.Write([]byte(ts + "."))
		_, _ = mac.Write(body)
		if got, want := r.Header.Get("X-Entitybase-Signature"), "v1="+hex.EncodeToString(mac.Sum(nil)); got != want {
			t.Errorf("signature=%s want %s", got, want)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil || payload["record_id"] != "record-1" || payload["record"].(map[string]any)["value"] != "hello" {
			t.Errorf("payload=%s err=%v", body, err)
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	db, c, d := setup(t, server.URL)
	New(db, c, nil).deliver(context.Background(), d)
	left, err := db.DueDeliveries(context.Background(), time.Now().Add(time.Second), 50)
	if err != nil || len(left) != 0 {
		t.Fatalf("delivery not completed: %+v %v", left, err)
	}
}

func TestDeliveryUsesActiveStoreDefinition(t *testing.T) {
	t.Setenv("HOOK_SECRET", "test-secret")
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	db, _, d := setup(t, server.URL)
	defer func() { _ = db.Close() }()
	staleDB, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "stale.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = staleDB.Close() }()
	staleCatalog, err := catalog.New(context.Background(), staleDB)
	if err != nil {
		t.Fatal(err)
	}
	New(db, staleCatalog, nil).deliver(context.Background(), d)
	if !called {
		t.Fatal("delivery did not use active store definition")
	}
}

func TestPurgeDeliveriesUsesLastFailureTime(t *testing.T) {
	t.Setenv("HOOK_SECRET", "test-secret")
	db, _, d := setup(t, "http://127.0.0.1:1")
	defer func() { _ = db.Close() }()
	if err := db.FailDelivery(context.Background(), d.ID, "failed", time.Now().UTC().Add(-8*24*time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeDeliveries(context.Background(), time.Now().UTC().Add(-7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	remaining, err := db.ListDeliveries(context.Background(), "failed", 10)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("failed delivery not purged: %+v err=%v", remaining, err)
	}
}

func TestRetryFinalRedirectAndMissingSecret(t *testing.T) {
	redirected := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected = true }))
	defer server.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, server.URL, http.StatusFound) }))
	defer redirect.Close()
	t.Setenv("HOOK_SECRET", "s")
	db, c, d := setup(t, redirect.URL)
	w := New(db, c, nil)
	w.deliver(context.Background(), d)
	failed, err := db.ListDeliveries(context.Background(), "pending", 10)
	if err != nil || len(failed) != 1 || failed[0].Attempts != 1 || failed[0].LastError != "webhook returned HTTP 302" || redirected {
		t.Fatalf("retry=%+v redirected=%v err=%v", failed, redirected, err)
	}
	// Recreate the worker to model process restart; the persisted row remains eligible after backoff.
	if err := db.FailDelivery(context.Background(), d.ID, "retry", time.Now().Add(-time.Second), false); err != nil {
		t.Fatal(err)
	}
	due, err := db.DueDeliveries(context.Background(), time.Now(), 10)
	if err != nil || len(due) != 1 || due[0].Attempts != 2 {
		t.Fatalf("restart due=%+v err=%v", due, err)
	}
	for i := 0; i < 7; i++ {
		if err := db.FailDelivery(context.Background(), d.ID, "retry", time.Now(), false); err != nil {
			t.Fatal(err)
		}
	}
	due, err = db.DueDeliveries(context.Background(), time.Now().Add(time.Second), 10)
	if err != nil || len(due) != 1 || due[0].Attempts != 9 {
		t.Fatalf("attempt 9=%+v err=%v", due, err)
	}
	w.fail(context.Background(), due[0], "failure", false)
	final, err := db.ListDeliveries(context.Background(), "failed", 10)
	if err != nil || len(final) != 1 || final[0].Attempts != 10 {
		t.Fatalf("final=%+v err=%v", final, err)
	}

	// A missing secret is retryable and never appears in LastError.
	t.Setenv("HOOK_SECRET", "s")
	db2, c2, d2 := setup(t, "http://127.0.0.1:1")
	t.Setenv("HOOK_SECRET", "")
	New(db2, c2, nil).deliver(context.Background(), d2)
	miss, _ := db2.ListDeliveries(context.Background(), "pending", 10)
	if len(miss) != 1 || miss[0].Attempts != 1 || strings.Contains(miss[0].LastError, "secret") == false {
		t.Fatalf("missing secret outcome=%+v", miss)
	}
}

func TestShutdownDoesNotCountInterruptedAttempt(t *testing.T) {
	t.Setenv("HOOK_SECRET", "s")
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	db, c, _ := setup(t, server.URL)
	w := New(db, c, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop")
	}
	pending, err := db.DueDeliveries(context.Background(), time.Now().Add(time.Second), 10)
	if err != nil || len(pending) != 1 || pending[0].Attempts != 0 {
		t.Fatalf("interrupted delivery counted: %+v %v", pending, err)
	}
}

type pendingCountingStore struct {
	store.Store
	count atomic.Int64
}

func (s *pendingCountingStore) PendingDeliveries(ctx context.Context) (int64, error) {
	s.count.Add(1)
	return s.Store.PendingDeliveries(ctx)
}

func TestPendingSamplingRunsDuringBlockedDelivery(t *testing.T) {
	t.Setenv("HOOK_SECRET", "s")
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	db, c, _ := setup(t, server.URL)
	counted := &pendingCountingStore{Store: db}
	w := New(counted, c, nil)
	w.pendingInterval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("delivery did not block")
	}
	deadline := time.After(2 * time.Second)
	for counted.count.Load() < 2 {
		select {
		case <-deadline:
			t.Fatalf("pending sampled only %d time(s) during blocked delivery", counted.count.Load())
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not join observer")
	}
}
