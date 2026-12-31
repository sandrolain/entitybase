package adminui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/sandrolain/entitybase/internal/config"
)

func TestHasIndexHTML(t *testing.T) {
	for _, tt := range []struct {
		name string
		fs   fstest.MapFS
		want bool
	}{
		{"present", fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("index")}}, true},
		{"placeholder only", fstest.MapFS{".gitkeep": &fstest.MapFile{}}, false},
		{"index is directory", fstest.MapFS{"index.html/asset.js": &fstest.MapFile{Data: []byte("asset")}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasIndexHTML(tt.fs); got != tt.want {
				t.Errorf("hasIndexHTML() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewHandlerRequiresIndex(t *testing.T) {
	if _, err := NewHandler(fstest.MapFS{}, config.UIConfig{}, config.AuthConfig{Disabled: true}); err == nil {
		t.Fatal("expected missing index error")
	}
}

func uiFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":            &fstest.MapFile{Data: []byte("<html>ok</html>")},
		"licenses.txt":          &fstest.MapFile{Data: []byte("react MIT")},
		".gitkeep":              &fstest.MapFile{Data: []byte("hidden")},
		"assets/app.js":         &fstest.MapFile{Data: []byte("const ok = true;")},
		"assets/site.css":       &fstest.MapFile{Data: []byte("body {}")},
		"assets/icon.svg":       &fstest.MapFile{Data: []byte("<svg/>")},
		"assets/logo.png":       &fstest.MapFile{Data: []byte("png")},
		"assets/font.woff2":     &fstest.MapFile{Data: []byte("font")},
		"assets/unknown.xyz":    &fstest.MapFile{Data: []byte("opaque")},
		"assets/sub/deep.js":    &fstest.MapFile{Data: []byte("deep")},
		"assets/directory/file": &fstest.MapFile{Data: []byte("child")},
	}
}

func TestNewHandlerRoutesHeadersAndCache(t *testing.T) {
	auth := config.AuthConfig{Issuer: "https://issuer.example/", Audience: "api-audience"}
	ui := config.UIConfig{ClientID: "client", AuthorizationURL: "https://issuer.example/authorize", TokenURL: "https://tokens.example:8443/token", Scopes: []string{"openid", "profile"}, AudienceParameter: "audience"}
	h, err := NewHandler(uiFS(), ui, auth)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, method string
		status       int
		contentType  string
		cache        string
	}{
		{"/ui", http.MethodGet, http.StatusPermanentRedirect, "", ""},
		{"/ui/", http.MethodGet, http.StatusOK, "text/html; charset=utf-8", "no-cache"},
		{"/ui/config.json", http.MethodGet, http.StatusOK, "application/json", "no-store"},
		{"/ui/licenses.txt", http.MethodGet, http.StatusOK, "text/plain; charset=utf-8", "no-cache"},
		{"/ui/assets/app.js", http.MethodGet, http.StatusOK, "text/javascript; charset=utf-8", "public, max-age=31536000, immutable"},
		{"/ui/assets/site.css", http.MethodGet, http.StatusOK, "text/css; charset=utf-8", "public, max-age=31536000, immutable"},
		{"/ui/assets/icon.svg", http.MethodGet, http.StatusOK, "image/svg+xml", "public, max-age=31536000, immutable"},
		{"/ui/assets/logo.png", http.MethodGet, http.StatusOK, "image/png", "public, max-age=31536000, immutable"},
		{"/ui/assets/font.woff2", http.MethodGet, http.StatusOK, "font/woff2", "public, max-age=31536000, immutable"},
		{"/ui/assets/unknown.xyz", http.MethodGet, http.StatusOK, "application/octet-stream", "public, max-age=31536000, immutable"},
		{"/ui/.gitkeep", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/ui/assets", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/ui/assets/missing.js", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/ui/assets/../index.html", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/ui/assets/%2e%2e/index.html", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/ui/assets/sub%2fdeep.js", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/elsewhere", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/ui/", http.MethodPost, http.StatusMethodNotAllowed, "application/problem+json", ""},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			if tc.contentType != "" && w.Header().Get("Content-Type") != tc.contentType {
				t.Errorf("Content-Type = %q, want %q", w.Header().Get("Content-Type"), tc.contentType)
			}
			if tc.cache != "" && w.Header().Get("Cache-Control") != tc.cache {
				t.Errorf("Cache-Control = %q, want %q", w.Header().Get("Cache-Control"), tc.cache)
			}
			for key, want := range map[string]string{
				"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY",
				"Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin",
			} {
				if got := w.Header().Get(key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
			if !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'self' https://tokens.example:8443;") {
				t.Errorf("unexpected CSP: %s", w.Header().Get("Content-Security-Policy"))
			}
			if tc.method == http.MethodPost && w.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("Allow = %q", w.Header().Get("Allow"))
			}
		})
	}

	r := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("index response has no ETag")
	}
	r = httptest.NewRequest(http.MethodGet, "/ui/", nil)
	r.Header.Set("If-None-Match", etag)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotModified {
		t.Fatalf("conditional index status = %d", w.Code)
	}
	r = httptest.NewRequest(http.MethodHead, "/ui/assets/app.js", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("HEAD status=%d body=%q", w.Code, w.Body.String())
	}
	r = httptest.NewRequest(http.MethodGet, "/ui/licenses.txt", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	licenseETag := w.Header().Get("ETag")
	if w.Body.String() != "react MIT" || licenseETag == "" {
		t.Fatalf("licenses response body=%q ETag=%q", w.Body.String(), licenseETag)
	}
	r = httptest.NewRequest(http.MethodGet, "/ui/licenses.txt", nil)
	r.Header.Set("If-None-Match", licenseETag)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotModified {
		t.Fatalf("conditional licenses status = %d", w.Code)
	}
	for _, condition := range []string{`W/` + etag, `"other", ` + etag, "*"} {
		r = httptest.NewRequest(http.MethodGet, "/ui/", nil)
		r.Header.Set("If-None-Match", condition)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusNotModified {
			t.Errorf("If-None-Match %q status = %d, want 304", condition, w.Code)
		}
	}
}

func TestHandlerLicensesOptionalAndRootIsNotServed(t *testing.T) {
	assets := fstest.MapFS{
		"index.html":      &fstest.MapFile{Data: []byte("index")},
		"secret.txt":      &fstest.MapFile{Data: []byte("secret")},
		"assets/asset.js": &fstest.MapFile{Data: []byte("asset")},
	}
	h, err := NewHandler(assets, config.UIConfig{}, config.AuthConfig{Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/ui/licenses.txt", "/ui/secret.txt"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, route, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", route, w.Code)
		}
	}
}

func TestConfigJSONContainsOnlyAllowedFields(t *testing.T) {
	ui := config.UIConfig{ClientID: "client", AuthorizationURL: "https://issuer.example/auth", TokenURL: "https://issuer.example/token", Scopes: []string{"openid"}, AudienceParameter: "aud"}
	active, err := NewHandler(uiFS(), ui, config.AuthConfig{Issuer: "https://issuer.example", Audience: "api", AdminRole: "secret-role"})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	active.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/config.json", nil))
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"auth_disabled", "writes", "issuer", "client_id", "authorization_url", "token_url", "scopes", "audience", "audience_parameter"} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing config key %q", key)
		}
	}
	if len(got) != 9 || got["writes"] != false || strings.Contains(w.Body.String(), "secret-role") || strings.Contains(w.Body.String(), "jwks") || strings.Contains(w.Body.String(), "claims") {
		t.Fatalf("unexpected config fields: %s", w.Body.String())
	}

	ui.Writes = true
	disabled, err := NewHandler(uiFS(), ui, config.AuthConfig{Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	disabled.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/config.json", nil))
	if strings.TrimSpace(w.Body.String()) != `{"auth_disabled":true,"writes":true}` {
		t.Fatalf("disabled config = %s", w.Body.String())
	}
	if strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'self' ") {
		t.Fatalf("disabled CSP contains external origin: %s", w.Header().Get("Content-Security-Policy"))
	}
}

func TestNewHandlerRejectsUnsafeTokenOrigins(t *testing.T) {
	for _, tokenURL := range []string{"https://a;script-src */token", "https://[::1]/token", "https://host.example:abc/token", "https://host.example:0/token", "https://host.example:65536/token"} {
		t.Run(tokenURL, func(t *testing.T) {
			ui := config.UIConfig{TokenURL: tokenURL}
			if _, err := NewHandler(uiFS(), ui, config.AuthConfig{}); err == nil {
				t.Fatal("expected invalid token origin error")
			}
		})
	}
}

func TestHandlerServesConcurrentRequests(t *testing.T) {
	h, err := NewHandler(uiFS(), config.UIConfig{}, config.AuthConfig{Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/assets/app.js", nil))
			if w.Code != http.StatusOK || w.Body.String() != "const ok = true;" {
				t.Errorf("concurrent asset request: %d %q", w.Code, w.Body)
			}
		})
	}
	wg.Wait()
}

func TestHandlerServesLoginCallback(t *testing.T) {
	h, err := NewHandler(uiFS(), config.UIConfig{}, config.AuthConfig{Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/?code=a%2Fb%3D&state=c%20d", nil))
	if w.Code != http.StatusOK || w.Body.String() != "<html>ok</html>" {
		t.Fatalf("login callback: %d %q", w.Code, w.Body)
	}
}

func dashboardFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":         &fstest.MapFile{Data: []byte("<html>dashboard</html>")},
		"licenses.txt":       &fstest.MapFile{Data: []byte("dashboard MIT")},
		"assets/app.js":      &fstest.MapFile{Data: []byte("const dashboard = true;")},
		"assets/chart.svg":   &fstest.MapFile{Data: []byte("<svg/>")},
		"assets/sub/deep.js": &fstest.MapFile{Data: []byte("deep")},
	}
}

func dashboardConfig() config.DashboardConfig {
	return config.DashboardConfig{ClientID: "dashboard-client", AuthorizationURL: "https://issuer.example/authorize", TokenURL: "https://tokens.example:8443/token", Scopes: []string{"openid", "profile"}, AudienceParameter: "resource"}
}

func TestDashboardHandlerRoutesHeadersAndCache(t *testing.T) {
	auth := config.AuthConfig{Issuer: "https://issuer.example/", Audience: "api-audience"}
	h, err := NewDashboardHandler(dashboardFS(), dashboardConfig(), auth)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, method string
		status       int
		contentType  string
		cache        string
	}{
		{"/app", http.MethodGet, http.StatusPermanentRedirect, "", ""},
		{"/app/", http.MethodGet, http.StatusOK, "text/html; charset=utf-8", "no-cache"},
		{"/app/config.json", http.MethodGet, http.StatusOK, "application/json", "no-store"},
		{"/app/licenses.txt", http.MethodGet, http.StatusOK, "text/plain; charset=utf-8", "no-cache"},
		{"/app/assets/app.js", http.MethodGet, http.StatusOK, "text/javascript; charset=utf-8", "public, max-age=31536000, immutable"},
		{"/app/assets/chart.svg", http.MethodGet, http.StatusOK, "image/svg+xml", "public, max-age=31536000, immutable"},
		{"/app/assets/missing.js", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/app/assets/sub", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/app/assets/../index.html", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/app/assets/%2e%2e/index.html", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/ui/", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/ui/config.json", http.MethodGet, http.StatusNotFound, "application/problem+json", ""},
		{"/app/", http.MethodPost, http.StatusMethodNotAllowed, "application/problem+json", ""},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			if tc.status == http.StatusPermanentRedirect && w.Header().Get("Location") != "/app/" {
				t.Errorf("Location = %q, want /app/", w.Header().Get("Location"))
			}
			if tc.contentType != "" && w.Header().Get("Content-Type") != tc.contentType {
				t.Errorf("Content-Type = %q, want %q", w.Header().Get("Content-Type"), tc.contentType)
			}
			if tc.cache != "" && w.Header().Get("Cache-Control") != tc.cache {
				t.Errorf("Cache-Control = %q, want %q", w.Header().Get("Cache-Control"), tc.cache)
			}
			for key, want := range map[string]string{
				"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY",
				"Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin",
			} {
				if got := w.Header().Get(key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
			if tc.method == http.MethodPost && w.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("Allow = %q", w.Header().Get("Allow"))
			}
		})
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/app/", nil))
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "img-src 'self' blob:; connect-src 'self' https://tokens.example:8443;") || !strings.Contains(csp, "require-trusted-types-for 'script'") {
		t.Errorf("dashboard CSP = %s", csp)
	}
	if strings.Contains(csp, "'unsafe") || strings.Contains(csp, "*") {
		t.Errorf("dashboard CSP is too broad: %s", csp)
	}
	etag := w.Header().Get("ETag")
	r := httptest.NewRequest(http.MethodGet, "/app/", nil)
	r.Header.Set("If-None-Match", etag)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if etag == "" || w.Code != http.StatusNotModified {
		t.Fatalf("conditional dashboard index status = %d", w.Code)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/app/assets/app.js", nil))
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("HEAD status=%d body=%q", w.Code, w.Body.String())
	}
}

func TestUIHandlerCSPDoesNotAllowBlobImages(t *testing.T) {
	h, err := NewHandler(uiFS(), config.UIConfig{}, config.AuthConfig{Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/", nil))
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "img-src 'self'; connect-src 'self';") || strings.Contains(csp, "blob:") {
		t.Fatalf("admin UI CSP = %s", csp)
	}
}

func TestDashboardConfigJSONHasNoWritesOrSecrets(t *testing.T) {
	auth := config.AuthConfig{Issuer: "https://issuer.example", Audience: "api", AdminRole: "secret-role", Claims: config.ClaimsConfig{Roles: "claims-roles"}}
	h, err := NewDashboardHandler(dashboardFS(), dashboardConfig(), auth)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/app/config.json", nil))
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []string{"auth_disabled", "issuer", "client_id", "authorization_url", "token_url", "scopes", "audience", "audience_parameter"}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("missing config key %q", key)
		}
	}
	if len(got) != len(want) || strings.Contains(w.Body.String(), "writes") || strings.Contains(w.Body.String(), "secret-role") || strings.Contains(w.Body.String(), "claims-roles") {
		t.Fatalf("unexpected dashboard config: %s", w.Body.String())
	}
	if got["client_id"] != "dashboard-client" || got["audience_parameter"] != "resource" || got["audience"] != "api" {
		t.Fatalf("dashboard config values: %s", w.Body.String())
	}

	disabled, err := NewDashboardHandler(dashboardFS(), dashboardConfig(), config.AuthConfig{Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	disabled.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/app/config.json", nil))
	if strings.TrimSpace(w.Body.String()) != `{"auth_disabled":true}` {
		t.Fatalf("disabled dashboard config = %s", w.Body.String())
	}
	if strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'self' ") {
		t.Fatalf("disabled dashboard CSP contains external origin: %s", w.Header().Get("Content-Security-Policy"))
	}
}

func TestNewDashboardHandlerRequiresIndexAndSafeTokenOrigin(t *testing.T) {
	if _, err := NewDashboardHandler(fstest.MapFS{}, config.DashboardConfig{}, config.AuthConfig{Disabled: true}); err == nil {
		t.Fatal("expected missing index error")
	}
	for _, tokenURL := range []string{"https://a;script-src */token", "https://[::1]/token", "https://host.example:0/token"} {
		dash := config.DashboardConfig{TokenURL: tokenURL}
		_, err := NewDashboardHandler(dashboardFS(), dash, config.AuthConfig{Issuer: "https://issuer.example", Audience: "api"})
		if err == nil || !strings.Contains(err.Error(), "dashboard") {
			t.Errorf("token URL %q error = %v, want dashboard origin error", tokenURL, err)
		}
	}
}

func TestDashboardAssetsMatchBuildOutput(t *testing.T) {
	_, ok := DashboardAssets()
	_, err := os.Stat("dist-app/index.html")
	if ok != (err == nil) {
		t.Fatalf("DashboardAssets() present = %v, but dist-app/index.html on disk: %v", ok, err)
	}
}
