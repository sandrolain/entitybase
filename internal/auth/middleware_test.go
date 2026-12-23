package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/sandrolain/entitybase/internal/config"
)

func TestMiddleware(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.JWKSFile = filepath.Join(t.TempDir(), "jwks.json")
	writeKeys(t, cfg.JWKSFile, keySet(t, "key", pub))
	v, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	claims := testClaims(time.Now())
	admin := signed(t, "key", jwa.EdDSA(), priv, claims)
	claims["realm_access"] = map[string]any{"roles": []string{"reader"}}
	reader := signed(t, "key", jwa.EdDSA(), priv, claims)
	for _, tc := range []struct {
		name   string
		values []string
		admin  bool
		code   int
		roles  []string
	}{
		{"anonymous data with tenant", nil, false, 401, nil},
		{"anonymous admin", nil, true, 401, nil},
		{"reader admin", []string{"Bearer " + reader}, true, 403, nil},
		{"admin", []string{"Bearer " + admin}, true, 200, []string{"reader", "admin"}},
		{"reader data", []string{"bearer " + reader}, false, 200, []string{"reader"}},
		{"empty header", []string{""}, false, 401, nil},
		{"wrong scheme", []string{"Basic " + admin}, false, 401, nil},
		{"empty token", []string{"Bearer "}, false, 401, nil},
		{"invalid token", []string{"Bearer bad"}, false, 401, nil},
		{"repeated header", []string{"Bearer " + admin, "Bearer " + admin}, true, 401, nil},
		{"joined headers", []string{"Bearer " + admin + ", Bearer " + admin}, true, 401, nil},
		{"extra token", []string{"Bearer " + admin + " extra"}, false, 401, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := v.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id, ok := FromContext(r.Context())
				if ok != (tc.roles != nil) || !reflect.DeepEqual(id.Roles, tc.roles) {
					t.Errorf("unexpected identity: %#v, %v", id, ok)
				}
				if Disabled(r.Context()) {
					t.Error("unexpected disabled auth")
				}
				w.WriteHeader(200)
			}), tc.admin)
			r := httptest.NewRequest("GET", "/openapi.json", nil)
			for _, value := range tc.values {
				r.Header.Add("Authorization", value)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.code {
				t.Fatalf("status %d, want %d", w.Code, tc.code)
			}
			if tc.code == 401 && (w.Header().Get("WWW-Authenticate") != "Bearer" || w.Header().Get("Content-Type") != "application/problem+json" || w.Body.String() != "{\"type\":\"about:blank\",\"title\":\"Unauthorized\",\"status\":401}\n") {
				t.Fatal("unexpected unauthorized response")
			}
		})
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		w := httptest.NewRecorder()
		v.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), true).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	var deniedActor string
	var deniedStatus int
	deniedHandler := v.MiddlewareAudit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }), true, func(_ *http.Request, actor string, status int) { deniedActor, deniedStatus = actor, status })
	r := httptest.NewRequest("GET", "/admin?secret=hidden", nil)
	r.Header.Set("Authorization", "Bearer "+reader)
	w := httptest.NewRecorder()
	deniedHandler.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || deniedActor != "alice" || deniedStatus != http.StatusForbidden {
		t.Fatalf("denial audit: status=%d actor=%q event=%d", w.Code, deniedActor, deniedStatus)
	}
	cfg = config.DefaultAuthConfig()
	cfg.Disabled = true
	v, err = New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest("GET", "/openapi.json", nil)
	r.Header.Set("Authorization", "invalid")
	w = httptest.NewRecorder()
	v.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !Disabled(r.Context()) {
			t.Error("missing disabled marker")
		}
		if _, ok := FromContext(r.Context()); ok {
			t.Error("unexpected identity")
		}
		w.WriteHeader(200)
	}), true).ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestRateLimiterIPSubjectAndProbe(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.JWKSFile = filepath.Join(t.TempDir(), "keys.json")
	writeKeys(t, cfg.JWKSFile, keySet(t, "key", pub))
	v, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	claims := testClaims(time.Now())
	token := signed(t, "key", jwa.EdDSA(), priv, claims)
	l := NewLimiter(1, 1)
	h := l.Middleware(v, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), false)
	req := func(remote, authz string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/data", nil)
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-For", "198.51.100.10")
		if authz != "" {
			r.Header.Set("Authorization", authz)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := req("192.0.2.1:1000", "Bearer bad"); got.Code != 401 {
		t.Fatal(got.Code)
	}
	blocked := req("192.0.2.1:1001", "Bearer bad")
	if blocked.Code != 429 || blocked.Header().Get("Retry-After") == "" {
		t.Fatalf("invalid-token limit: %d %#v", blocked.Code, blocked.Header())
	}
	// A valid token is keyed by subject, shared across IPs, while probes are exempt.
	l = NewLimiter(1, 1)
	h = l.Middleware(v, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), false)
	if got := req("192.0.2.2:1", "Bearer "+token); got.Code != 204 {
		t.Fatal(got.Code)
	}
	if got := req("192.0.2.3:1", "Bearer "+token); got.Code != 429 {
		t.Fatalf("subject limit: %d", got.Code)
	}
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest("GET", "/healthz", nil)
		r.RemoteAddr = "192.0.2.4:1"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatalf("probe: %d", w.Code)
		}
	}
}

func TestLimiterBoundsAndExpiresBuckets(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	l := newLimiter(1, 1, 1, func() time.Time { return now })
	if r, _, _ := l.reserve("ip:first"); r == nil {
		t.Fatal("first bucket rejected")
	}
	if r, _, _ := l.reserve("ip:second"); r != nil {
		t.Fatal("bucket map exceeded configured bound")
	}
	now = now.Add(11 * time.Minute)
	if r, _, _ := l.reserve("ip:second"); r == nil {
		t.Fatal("idle bucket was not evicted")
	}
}
