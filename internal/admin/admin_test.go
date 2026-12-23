package admin

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/sandrolain/entitybase/internal/store"
)

type pingStore struct {
	store.Store
	err error
}

func (s pingStore) Ping(context.Context) error { return s.err }

func TestReady(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{{nil, 204}, {errors.New("down"), 503}} {
		w := httptest.NewRecorder()
		Handler(pingStore{err: tc.err}, 1024).ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
		if w.Code != tc.code {
			t.Fatalf("err=%v code=%d", tc.err, w.Code)
		}
		if tc.err != nil && w.Header().Get("Content-Type") != "application/problem+json" {
			t.Fatalf("content type %q", w.Header().Get("Content-Type"))
		}
	}
}
