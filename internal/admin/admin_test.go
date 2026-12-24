package admin

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/store"
)

type deliveryTestStore struct {
	store.Store
	status string
	limit  int
	tenant *string
}

func (s *deliveryTestStore) ListDeliveriesForTenant(_ context.Context, status string, limit int, tenant *string) ([]store.Delivery, error) {
	s.status, s.limit, s.tenant = status, limit, tenant
	return []store.Delivery{{ID: "id", Entity: "items", Webhook: "hook", Event: "update", RecordID: "r", TenantID: "secret-tenant", Revision: 3, Data: []byte(`{"secret":"record"}`), OccurredAt: time.Unix(1, 0).UTC(), Attempts: 2, NextAttempt: time.Unix(2, 0).UTC(), Status: status, LastError: "bad"}}, nil
}

func TestAdminDeliveryListStatusLimitAndRedaction(t *testing.T) {
	s := &deliveryTestStore{}
	service := deliveryService{store: s}
	w := httptest.NewRecorder()
	service.list(w, httptest.NewRequest("GET", "/_admin/v1/deliveries?limit=999", nil))
	if w.Code != 200 || s.status != "failed" || s.limit != 200 || s.tenant != nil {
		t.Fatalf("status=%d store=(%q,%d,%v)", w.Code, s.status, s.limit, s.tenant)
	}
	for _, forbidden := range []string{"secret-tenant", `"record"`, `"data"`} {
		if strings.Contains(w.Body.String(), forbidden) {
			t.Fatalf("response leaks %q: %s", forbidden, w.Body.String())
		}
	}
	for _, key := range []string{`"id"`, `"entity"`, `"record_id"`, `"occurred_at"`, `"next_attempt"`, `"last_error"`} {
		if !strings.Contains(w.Body.String(), key) {
			t.Errorf("response missing %s: %s", key, w.Body.String())
		}
	}
	w = httptest.NewRecorder()
	service.list(w, httptest.NewRequest("GET", "/_admin/v1/deliveries?status=done", nil))
	if w.Code != 400 {
		t.Fatalf("invalid status code=%d", w.Code)
	}
}

type pingStore struct {
	store.Store
	err error
}

func (s pingStore) Ping(context.Context) error { return s.err }

func TestReady(t *testing.T) {
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = true
	verifier, err := auth.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		err  error
		code int
	}{{nil, 204}, {errors.New("down"), 503}} {
		w := httptest.NewRecorder()
		Handler(pingStore{err: tc.err}, 1024, verifier).ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
		if w.Code != tc.code {
			t.Fatalf("err=%v code=%d", tc.err, w.Code)
		}
		if tc.err != nil && w.Header().Get("Content-Type") != "application/problem+json" {
			t.Fatalf("content type %q", w.Header().Get("Content-Type"))
		}
	}
}
