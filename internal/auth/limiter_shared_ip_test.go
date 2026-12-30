package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
)

func TestLimiterFailureBudgetOnlyChargesFailures(t *testing.T) {
	now := time.Now()
	l := newLimiter(1, 2, 10, func() time.Time { return now })
	for range 5 {
		if ok, _ := l.available("fail:x"); !ok {
			t.Fatal("checking the budget must not consume it")
		}
	}
	l.allow("fail:x")
	l.allow("fail:x")
	if ok, wait := l.available("fail:x"); ok || wait <= 0 {
		t.Fatalf("exhausted budget: ok=%v wait=%v", ok, wait)
	}
}

func TestAllowAnonymousIP(t *testing.T) {
	limiter := newLimiter(0, 1, 10, time.Now)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "192.0.2.4:1234"
	if !limiter.AllowAnonymousIP(httptest.NewRecorder(), request) {
		t.Fatal("first request refused")
	}
	response := httptest.NewRecorder()
	if limiter.AllowAnonymousIP(response, request) {
		t.Fatal("second request allowed")
	}
	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") == "" {
		t.Fatalf("response = %d, Retry-After=%q", response.Code, response.Header().Get("Retry-After"))
	}
	if limiter.buckets["ip:192.0.2.4"] == nil {
		t.Fatal("request was not charged to connection IP")
	}
	var nilLimiter *Limiter
	if !nilLimiter.AllowAnonymousIP(httptest.NewRecorder(), request) {
		t.Fatal("nil limiter refused request")
	}
}

func TestLimiterInvalidTokensAreLimitedByIP(t *testing.T) {
	now := time.Now()
	l := newLimiter(1, 2, 10, func() time.Time { return now })
	h := l.Middleware(&Verifier{}, http.NotFoundHandler(), false)
	var got []int
	for range 3 {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.Header.Set("Authorization", "Basic nope")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		got = append(got, w.Code)
	}
	if got[0] != 401 || got[1] != 401 || got[2] != 429 {
		t.Fatalf("statuses = %v", got)
	}
}

func TestLimiterReservesFailureBeforeConcurrentVerification(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.JWKSURL = "https://issuer.example/jwks"
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	keys := keySet(t, "key", pub)
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) > 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(keys)))}, nil
	})}
	v, err := New(context.Background(), cfg, WithHTTPClient(client))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(minRefreshInterval + time.Second)
	v.now = func() time.Time { return now }
	token := signed(t, "unknown", jwa.EdDSA(), priv, testClaims(now))
	l := newLimiter(1, 1, 100, func() time.Time { return now })
	h := l.Middleware(v, http.NotFoundHandler(), false)
	request := func() int {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	done := make(chan int, 1)
	go func() { done <- request() }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("verification did not start")
	}
	second := make(chan int, 1)
	go func() { second <- request() }()
	select {
	case code := <-second:
		if code != 429 {
			t.Fatalf("concurrent status %d", code)
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent request entered verification")
	}
	close(release)
	if code := <-done; code != 401 {
		t.Fatalf("first request: %d", code)
	}
}

func TestLimiterCachedSubjectOnlyRejectsAndRefunds(t *testing.T) {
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
	now := time.Now()
	token := signed(t, "key", jwa.EdDSA(), priv, testClaims(now))
	l := newLimiter(1, 1, 100, func() time.Time { return now })
	h := l.Middleware(v, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), false)
	request := func() int {
		r := httptest.NewRequest("GET", "/x", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := request(); got != 204 {
		t.Fatal(got)
	}
	if ok, _ := l.available("fail:" + remoteIP(httptest.NewRequest("GET", "/x", nil).RemoteAddr)); !ok {
		t.Fatal("valid token charged failure budget")
	}
	// If Verify runs now it will fail. A cached subject may only return 429.
	v.cache = nil
	if got := request(); got != 429 {
		t.Fatalf("cached rejection: %d", got)
	}
	now = now.Add(2 * time.Second)
	if got := request(); got != 401 {
		t.Fatalf("cached token authenticated: %d", got)
	}
}
