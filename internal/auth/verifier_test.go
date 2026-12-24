package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"github.com/sandrolain/entitybase/internal/config"
)

func testConfig() config.AuthConfig {
	cfg := config.DefaultAuthConfig()
	cfg.Disabled = false
	cfg.Issuer = "https://issuer.example"
	cfg.Audience = "entitybase"
	cfg.AdminRole = "admin"
	cfg.Claims.Roles = "realm_access.roles"
	cfg.Claims.Tenant = "org.id"
	return cfg
}

func testClaims(now time.Time) map[string]any {
	return map[string]any{"iss": "https://issuer.example", "aud": []string{"other", "entitybase"}, "exp": now.Add(time.Hour).Unix(), "sub": "alice", "realm_access": map[string]any{"roles": []string{"reader", "admin"}}, "org": map[string]any{"id": "tenant-a"}}
}

func keySet(t *testing.T, kid string, public any) []byte {
	t.Helper()
	key, err := jwk.Import(public)
	if err != nil {
		t.Fatal(err)
	}
	if err := key.Set(jwk.KeyIDKey, kid); err != nil {
		t.Fatal(err)
	}
	set := jwk.NewSet()
	if err := set.AddKey(key); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func signed(t *testing.T, kid string, alg jwa.SignatureAlgorithm, key any, claims map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	headers := jws.NewHeaders()
	if kid != "" {
		if err := headers.Set(jws.KeyIDKey, kid); err != nil {
			t.Fatal(err)
		}
	}
	token, err := jws.Sign(payload, jws.WithKey(alg, key, jws.WithProtectedHeaders(headers)))
	if err != nil {
		t.Fatal(err)
	}
	return string(token)
}

func writeKeys(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestVerify(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.JWKSFile = filepath.Join(t.TempDir(), "jwks.json")
	writeKeys(t, cfg.JWKSFile, keySet(t, "first", &private.PublicKey))
	verifier, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	verifier.now = func() time.Time { return now }
	token := signed(t, "first", jwa.RS256(), private, testClaims(now))
	id, err := verifier.Verify(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	want := Identity{Subject: "alice", Roles: []string{"reader", "admin"}, Tenant: "tenant-a"}
	if !reflect.DeepEqual(id, want) {
		t.Fatalf("identity = %#v", id)
	}
	for _, tc := range []struct {
		name, claim string
		value       any
	}{
		{"expired", "exp", now.Add(-time.Minute).Unix()},
		{"missing exp", "exp", nil},
		{"future nbf", "nbf", now.Add(time.Minute).Unix()},
		{"issuer", "iss", "wrong"},
		{"audience", "aud", "wrong"},
		{"missing tenant", "org", nil},
		{"empty subject", "sub", ""},
		{"wrong roles type", "realm_access", map[string]any{"roles": []any{"reader", 42}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := testClaims(now)
			if tc.value == nil {
				delete(claims, tc.claim)
			} else {
				claims[tc.claim] = tc.value
			}
			bad := signed(t, "first", jwa.RS256(), private, claims)
			if _, err := verifier.Verify(ctx, bad); err == nil || strings.Contains(err.Error(), bad) {
				t.Fatalf("expected sanitized rejection, got %v", err)
			}
		})
	}
	publicBytes, err := x509.MarshalPKIXPublicKey(&private.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(testClaims(now))
	if err != nil {
		t.Fatal(err)
	}
	none := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"first"}`)) + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"none":                 none,
		"HS256 confusion":      signed(t, "first", jwa.HS256(), publicBytes, testClaims(now)),
		"unknown kid":          signed(t, "other", jwa.RS256(), private, testClaims(now)),
		"missing kid":          signed(t, "", jwa.RS256(), private, testClaims(now)),
		"wrong key type":       signed(t, "first", jwa.ES256(), ec, testClaims(now)),
		"disallowed algorithm": signed(t, "first", jwa.RS384(), private, testClaims(now)),
		"invalid signature":    token[:strings.LastIndex(token, ".")+1] + base64.RawURLEncoding.EncodeToString([]byte("wrong")),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := verifier.Verify(ctx, bad); err == nil || strings.Contains(err.Error(), bad) {
				t.Fatalf("expected sanitized rejection, got %v", err)
			}
		})
	}
}

func TestReloadAllRefreshesMultipleAudiences(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "jwks.json")
	first, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	writeKeys(t, path, keySet(t, "first", &first.PublicKey))
	base := testConfig()
	base.JWKSFile = path
	rest, err := New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	mcpConfig := base
	mcpConfig.Audience = "mcp"
	mcp, err := New(ctx, mcpConfig)
	if err != nil {
		t.Fatal(err)
	}
	second, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	writeKeys(t, path, keySet(t, "second", &second.PublicKey))
	if err := ReloadAll(ctx, rest, mcp); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	claims := testClaims(now)
	claims["aud"] = "entitybase"
	if _, err := rest.Verify(ctx, signed(t, "second", jwa.RS256(), second, claims)); err != nil {
		t.Fatalf("REST verifier not reloaded: %v", err)
	}
	claims["aud"] = "mcp"
	if _, err := mcp.Verify(ctx, signed(t, "second", jwa.RS256(), second, claims)); err != nil {
		t.Fatalf("MCP verifier not reloaded: %v", err)
	}
}

func TestOtherAlgorithmsAndFileReload(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.JWKSFile = filepath.Join(t.TempDir(), "jwks.json")
	writeKeys(t, cfg.JWKSFile, keySet(t, "ec", &ec.PublicKey))
	v, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ecToken := signed(t, "ec", jwa.ES256(), ec, testClaims(now))
	edToken := signed(t, "ed", jwa.EdDSA(), priv, testClaims(now))
	if _, err := v.Verify(ctx, ecToken); err != nil {
		t.Fatal(err)
	}
	writeKeys(t, cfg.JWKSFile, []byte("invalid"))
	if err := v.Reload(ctx); err == nil {
		t.Fatal("expected reload failure")
	}
	if _, err := v.Verify(ctx, ecToken); err != nil {
		t.Fatal(err)
	}
	writeKeys(t, cfg.JWKSFile, keySet(t, "ed", pub))
	if err := v.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(ctx, edToken); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(ctx, ecToken); err == nil {
		t.Fatal("retired key accepted")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestURLRotationAndStale(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	start := now
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, priv2, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	first := keySet(t, "first", pub1)
	second := keySet(t, "second", pub2)
	data := first
	failed := false
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		if failed {
			return nil, errors.New("offline")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	cfg := testConfig()
	cfg.JWKSURL = "https://issuer.example/jwks"
	cfg.RefreshInterval = time.Minute
	cfg.MaxStale = 2 * time.Minute
	v, err := New(ctx, cfg, WithHTTPClient(client))
	if err != nil {
		t.Fatal(err)
	}
	v.now = func() time.Time { return now }
	v.cache.loadedAt = start
	v.cache.attemptedAt = start
	old := signed(t, "first", jwa.EdDSA(), priv1, testClaims(start))
	rotated := signed(t, "second", jwa.EdDSA(), priv2, testClaims(start))
	unknown := signed(t, "unknown", jwa.EdDSA(), priv2, testClaims(start))
	if _, err := v.Verify(ctx, old); err != nil {
		t.Fatal(err)
	}
	data = second
	if _, err := v.Verify(ctx, rotated); err == nil {
		t.Fatal("refresh happened inside minimum interval")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
	now = start.Add(10 * time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Go(func() {
			if _, err := v.Verify(ctx, rotated); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatalf("rotation fetched %d times", calls.Load())
	}
	if _, err := v.Verify(ctx, old); err == nil {
		t.Fatal("retired key accepted")
	}
	if _, err := v.Verify(ctx, unknown); err == nil {
		t.Fatal("unknown key accepted")
	}
	if calls.Load() != 2 {
		t.Fatal("unknown kid bypassed rate limit")
	}
	failed = true
	now = start.Add(80 * time.Second)
	if _, err := v.Verify(ctx, rotated); err != nil {
		t.Fatalf("stale key rejected: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatal("scheduled refresh did not run")
	}
	if _, err := v.Verify(ctx, rotated); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatal("failure retry was not rate limited")
	}
	now = start.Add(131 * time.Second)
	if _, err := v.Verify(ctx, rotated); err == nil {
		t.Fatal("key accepted beyond max_stale")
	}
	failed = false
	if err := v.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(ctx, rotated); err != nil {
		t.Fatal(err)
	}
}

func TestURLLimits(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response func() *http.Response
	}{
		{"oversize", func() *http.Response {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", maxJWKSBytes+1)))}
		}},
		{"insecure redirect", func() *http.Response {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"http://localhost/jwks"}}, Body: io.NopCloser(strings.NewReader(""))}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.JWKSURL = "https://issuer.example/jwks"
			var calls int
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { calls++; return tc.response(), nil })}
			if _, err := New(context.Background(), cfg, WithHTTPClient(client)); err == nil {
				t.Fatal("expected rejected response")
			}
			if calls != 1 {
				t.Fatalf("calls = %d", calls)
			}
		})
	}
}

func TestSharedRefreshSurvivesRequesterCancellation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	first, second := keySet(t, "first", pub), keySet(t, "second", pub)
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		data := first
		if calls.Add(1) > 1 {
			close(started)
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-release:
				data = second
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	cfg := testConfig()
	cfg.JWKSURL = "https://issuer.example/jwks"
	v, err := New(context.Background(), cfg, WithHTTPClient(client))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(minRefreshInterval + time.Second)
	v.now = func() time.Time { return now }
	token := signed(t, "second", jwa.EdDSA(), priv, testClaims(now))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := v.Verify(ctx, token); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("refresh did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled caller did not return")
	}
	close(release)
	if _, err := v.Verify(context.Background(), token); err != nil {
		t.Fatalf("shared refresh failed: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("fetches: %d", calls.Load())
	}
}
