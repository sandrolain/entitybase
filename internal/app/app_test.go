package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	adminpkg "github.com/sandrolain/entitybase/internal/admin"
	"github.com/sandrolain/entitybase/internal/adminui"
	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/files"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func TestFileCleanupRunsImmediatelyAndPeriodically(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), sqlite.Options{ReadPoolSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	blobRoot := filepath.Join(t.TempDir(), "files")
	blobs, err := files.Open(blobRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blobs.Close() }()
	oldOrphan := func() string {
		t.Helper()
		blob, err := blobs.Save(ctx, strings.NewReader("orphan"), 100, nil)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(blobRoot, blob.ID[len(blob.ID)-2:], blob.ID)
		old := time.Now().Add(-time.Hour)
		// The running cleanup may already have removed the new blob.
		if err := os.Chtimes(path, old, old); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return blob.ID
	}
	first := oldOrphan()
	// The grace must outlast a Save in progress, or the sweep removes its temporary file.
	stop := startFileCleanupEvery(ctx, db, blobs, 2*time.Second, 100*time.Millisecond)
	deadline := time.Now().Add(10 * time.Second)
	for {
		body, err := blobs.Open(first)
		if err != nil {
			break
		}
		_ = body.Close()
		if time.Now().After(deadline) {
			stop()
			t.Fatal("startup sweep did not remove orphan")
		}
		time.Sleep(time.Millisecond)
	}
	second := oldOrphan()
	deadline = time.Now().Add(10 * time.Second)
	for {
		body, err := blobs.Open(second)
		if err != nil {
			break
		}
		_ = body.Close()
		if time.Now().After(deadline) {
			stop()
			t.Fatal("periodic sweep did not remove orphan")
		}
		time.Sleep(time.Millisecond)
	}
	stop()
}

func TestAdminUIRoutingPreservesAuthenticationAndRateLimit(t *testing.T) {
	c := testConfig(t)
	c.Auth.Disabled = false
	c.Auth.Issuer = "https://issuer.example"
	c.Auth.Audience = "entitybase"
	c.Auth.AdminRole = "owner"
	c.Auth.Claims.Subject, c.Auth.Claims.Roles = "sub", "roles"
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import(pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := key.Set(jwk.KeyIDKey, "test"); err != nil {
		t.Fatal(err)
	}
	set := jwk.NewSet()
	if err := set.AddKey(key); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	c.Auth.JWKSFile = filepath.Join(c.DataDir, "keys.json")
	if err := os.WriteFile(c.Auth.JWKSFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.New(context.Background(), c.Auth)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(context.Background(), filepath.Join(c.DataDir, "entitybase.db"), sqlite.Options{ReadPoolSize: c.ReadPoolSize})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	cat, err := catalog.New(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	sink := audit.New(db)
	defer func() { _ = sink.Close(context.Background()) }()
	limiter := auth.NewLimiter(0.01, 2)
	adminHandler := adminpkg.HandlerWithReload(db, c.MaxBodySize, verifier, limiter, sink, nil, cat)
	ui, err := adminui.NewHandler(fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("admin ui")},
		"assets/app.js": &fstest.MapFile{Data: []byte("app")},
	}, config.UIConfig{}, config.AuthConfig{Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	h := routeAdminUI(ui, adminHandler)
	token := func(subject, role string) string {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"iss": c.Auth.Issuer, "aud": c.Auth.Audience, "exp": time.Now().Add(time.Hour).Unix(), "sub": subject, "roles": []string{role}})
		if err != nil {
			t.Fatal(err)
		}
		headers := jws.NewHeaders()
		if err := headers.Set(jws.KeyIDKey, "test"); err != nil {
			t.Fatal(err)
		}
		signed, err := jws.Sign(payload, jws.WithKey(jwa.EdDSA(), priv, jws.WithProtectedHeaders(headers)))
		if err != nil {
			t.Fatal(err)
		}
		return string(signed)
	}
	request := func(path, bearer, remote string) int {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr = remote
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	checks := []struct {
		path, bearer string
		want         int
	}{
		{"/ui/", "", http.StatusOK},
		{"/_admin/v1/entities", "", http.StatusUnauthorized},
		{"/_admin/v1/entities", token("reader", "reader"), http.StatusForbidden},
		{"/_admin/v1/entities", token("owner", "owner"), http.StatusOK},
		{"/openapi.json", "", http.StatusUnauthorized},
	}
	for i, tc := range checks {
		if got := request(tc.path, tc.bearer, "127.0.0.1:"+strconv.Itoa(40000+i)); got != tc.want {
			t.Errorf("%s status = %d, want %d", tc.path, got, tc.want)
		}
	}
	owner := token("limited-owner", "owner")
	remote := "127.0.0.1:41000"
	for i, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		if got := request("/_admin/v1/entities", owner, remote); got != want {
			t.Errorf("rate limit request %d status = %d, want %d", i+1, got, want)
		}
	}
}

func TestDataDirectoryLockSurvivesLockFileRemoval(t *testing.T) {
	dir := t.TempDir()
	first, err := lockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := first.Close(); err != nil {
			t.Errorf("close directory lock: %v", err)
		}
	}()

	// Older versions used a lock file. Removing it must not create a new
	// inode that another process can lock while the directory remains locked.
	lockFile := filepath.Join(dir, "entitybase.lock")
	if err := os.WriteFile(lockFile, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(lockFile); err != nil {
		t.Fatal(err)
	}
	second, err := lockDataDir(dir)
	if err == nil {
		_ = second.Close()
		t.Fatal("second process acquired lock after lock file removal")
	}
}

func testConfig(t *testing.T) config.Config {
	c := config.Defaults()
	c.Auth.Disabled = true
	c.DataDir = t.TempDir()
	c.DataAddress, c.AdminAddress = "127.0.0.1:0", "127.0.0.1:0"
	return c
}

func TestRequireUIAssets(t *testing.T) {
	for _, tc := range []struct {
		name     string
		enabled  bool
		included bool
		wantErr  bool
	}{
		{"disabled without assets", false, false, false},
		{"disabled with assets", false, true, false},
		{"enabled with assets", true, true, false},
		{"enabled without assets", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := requireUIAssets(tc.enabled, tc.included)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && (!strings.Contains(err.Error(), "ui.enabled") || !strings.Contains(err.Error(), "task build")) {
				t.Fatalf("unclear missing UI error: %v", err)
			}
		})
	}
}

func get(t *testing.T, addr net.Addr, path string) int {
	t.Helper()
	res, err := http.Get("http://" + addr.String() + path)
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode
}

func TestRunServesAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addresses := make(chan [2]net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, testConfig(t), "test", func(d, a net.Addr) { addresses <- [2]net.Addr{d, a} })
	}()

	select {
	case a := <-addresses:
		for _, check := range []struct {
			addr net.Addr
			path string
			code int
		}{{a[0], "/healthz", 204}, {a[0], "/readyz", 204}, {a[1], "/healthz", 204}, {a[1], "/readyz", 204}, {a[1], "/ui/", 404}} {
			if code := get(t, check.addr, check.path); code != check.code {
				t.Errorf("%s%s: %d", check.addr, check.path, code)
			}
		}
	case err := <-done:
		t.Fatal(err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not complete")
	}
}

func TestRouteAdminUIOnlyClaimsUIPaths(t *testing.T) {
	ui, err := adminui.NewHandler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ui")}}, config.UIConfig{}, config.AuthConfig{Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	adminCalls := 0
	adminHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		adminCalls++
		w.WriteHeader(http.StatusUnauthorized)
	})
	h := routeAdminUI(ui, adminHandler)
	for _, path := range []string{"/_admin/v1/entities", "/openapi.json", "/uix", "//ui/", "/_admin/../ui/"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s status = %d, want 401", path, w.Code)
		}
	}
	for _, path := range []string{"/ui/../_admin/v1/entities", "/ui/%2e%2e/_admin/v1/entities"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", path, w.Code)
		}
	}
	if adminCalls != 5 {
		t.Errorf("admin calls = %d, want 5", adminCalls)
	}
}

func TestRunFailsWhenAListenerCannotOpen(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	c := testConfig(t)
	c.AdminAddress = busy.Addr().String()
	if err := Run(context.Background(), c, "test"); err == nil {
		t.Fatal("expected error")
	}
}

func TestRunFailsWhenKeysCannotLoad(t *testing.T) {
	c := testConfig(t)
	c.Auth.Disabled = false
	c.Auth.Issuer = "https://issuer.example"
	c.Auth.Audience = "entitybase"
	c.Auth.AdminRole = "admin"
	c.Auth.JWKSFile = c.DataDir + "/missing.json"
	if err := Run(context.Background(), c, "test"); err == nil {
		t.Fatal("expected authentication startup error")
	}
}

const proxyCookie = "proxy-session-value"

func TestAuthenticatedListeners(t *testing.T) {
	logs, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = logs
	defer func() { os.Stderr = stderr; _ = logs.Close() }()
	c := testConfig(t)
	c.Auth.Disabled = false
	c.Auth.Issuer = "https://issuer.example"
	c.Auth.Audience = "entitybase"
	c.Auth.AdminRole = "owner"
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import(pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := key.Set(jwk.KeyIDKey, "test"); err != nil {
		t.Fatal(err)
	}
	set := jwk.NewSet()
	if err := set.AddKey(key); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	c.Auth.JWKSFile = filepath.Join(c.DataDir, "keys.json")
	if err := os.WriteFile(c.Auth.JWKSFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	token := func(role string) string {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"iss": c.Auth.Issuer, "aud": c.Auth.Audience, "exp": time.Now().Add(time.Hour).Unix(), "sub": "user", "roles": []string{role}})
		if err != nil {
			t.Fatal(err)
		}
		h := jws.NewHeaders()
		if err := h.Set(jws.KeyIDKey, "test"); err != nil {
			t.Fatal(err)
		}
		signed, err := jws.Sign(payload, jws.WithKey(jwa.EdDSA(), priv, jws.WithProtectedHeaders(h)))
		if err != nil {
			t.Fatal(err)
		}
		return string(signed)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addresses := make(chan [2]net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, c, "test", func(d, a net.Addr) { addresses <- [2]net.Addr{d, a} }) }()
	var a [2]net.Addr
	select {
	case a = <-addresses:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timeout")
	}
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("shutdown timeout")
			return
		}
		db, err := sqlite.Open(context.Background(), filepath.Join(c.DataDir, "entitybase.db"), sqlite.Options{})
		if err != nil {
			t.Error(err)
			return
		}
		defer func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		entries, err := db.ListAudit(context.Background(), 100)
		if err != nil {
			t.Error(err)
			return
		}
		denials := 0
		for _, entry := range entries {
			if entry.Action == "access_denied" {
				denials++
			}
			if strings.Contains(fmt.Sprintf("%+v", entry), proxyCookie) {
				t.Errorf("the audit log contains a cookie: %+v", entry)
			}
		}
		if denials != 7 {
			t.Errorf("shutdown audit: got %d denials, want 7", denials)
		}
		out, err := os.ReadFile(logs.Name())
		if err != nil || !strings.Contains(string(out), "listening") || strings.Contains(string(out), proxyCookie) {
			t.Errorf("logs are missing or contain a cookie: %v %s", err, out)
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+a[1].String()+"/_admin/v1/entities", strings.NewReader(`{"name":"orders","schema":{"type":"object","properties":{"name":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token("owner"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(resp.Body)
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if readErr != nil {
		t.Fatal(readErr)
	}
	if resp.StatusCode != 201 {
		t.Fatalf("publish: %d %s", resp.StatusCode, body)
	}

	for _, tc := range []struct {
		listener     int
		path, bearer string
		want         int
	}{
		{1, "/openapi.json", "", 401},
		{1, "/openapi.json", token("reader"), 403},
		{1, "/openapi.json", token("owner"), 200},
		{1, "/_admin/v1/entities", "", 401},
		{1, "/_admin/v1/entities", token("reader"), 403},
		{1, "/_admin/v1/entities/orders", "", 401},
		{1, "/_admin/v1/entities", token("owner"), 200},
		{0, "/api/v1/entities/orders", "", 401},
		{0, "/api/v1/entities/missing", "", 404},
		{0, "/api/v1/entities/missing", "bad", 401},
		{0, "/healthz", "", 204}, {0, "/readyz", "", 204},
		{1, "/healthz", "", 204}, {1, "/readyz", "", 204},
	} {
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+a[tc.listener].String()+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+tc.bearer)
		}
		// Browsers send the cookies of a proxy in front of the server.
		// They never replace the token, even when they contain a valid one.
		req.AddCookie(&http.Cookie{Name: "session", Value: proxyCookie})
		req.AddCookie(&http.Cookie{Name: "Authorization", Value: token("owner")})
		req.Close = true
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, readErr := io.Copy(io.Discard, resp.Body)
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if readErr != nil {
			t.Fatal(readErr)
		}
		if resp.StatusCode != tc.want {
			t.Errorf("%s: got %d want %d", tc.path, resp.StatusCode, tc.want)
		}
	}
}

func TestReloadOnHUPStopsWithLiveParentContext(t *testing.T) {
	ctx := context.Background()
	stop := startReloadOnHUP(ctx, nil)
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SIGHUP goroutine outlived stop")
	}
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
}

func TestTombstoneCleanupRunsPeriodicallyAndStops(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "entitybase.db"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.PublishEntity(ctx, store.EntitySchema{Name: "items"}, []byte(`{}`), "hash", ""); err != nil {
			return err
		}
		if err := tx.InsertRecord(ctx, "items", store.Record{ID: "gone", Data: []byte(`{}`)}); err != nil {
			return err
		}
		return tx.DeleteRecord(ctx, store.EntitySchema{Name: "items"}, "gone", 1)
	}); err != nil {
		t.Fatal(err)
	}
	stop := startTombstoneCleanupEvery(ctx, db, time.Nanosecond, 5*time.Millisecond)
	deadline := time.Now().Add(time.Second)
	for {
		_, err := db.ListChanges(ctx, store.ChangesQuery{Schema: store.EntitySchema{Name: "items"}, Incremental: true})
		if errors.Is(err, store.ErrGone) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("periodic tombstone cleanup did not run")
		}
		time.Sleep(time.Millisecond)
	}
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("tombstone cleanup goroutine outlived stop")
	}
	if ctx.Err() != nil {
		t.Fatalf("cleanup canceled parent context: %v", ctx.Err())
	}
}
