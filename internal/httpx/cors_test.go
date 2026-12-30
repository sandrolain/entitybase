package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCORSPreflightBypassesHandler(t *testing.T) {
	calls := 0
	h := CORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
	}), []string{"http://localhost:5173"})
	r := httptest.NewRequest(http.MethodOptions, "/api/v1/entities/items", nil)
	r.Header.Set("Origin", "http://localhost:5173")
	r.Header.Set("Access-Control-Request-Method", "PATCH")
	r.Header.Set("Access-Control-Request-Headers", "authorization, if-match")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || calls != 0 {
		t.Fatalf("preflight status=%d handler calls=%d", w.Code, calls)
	}
	for key, want := range map[string]string{
		"Access-Control-Allow-Origin":   "http://localhost:5173",
		"Access-Control-Allow-Methods":  "GET, HEAD, POST, PUT, PATCH, DELETE",
		"Access-Control-Allow-Headers":  "Authorization, Content-Type, If-Match, MCP-Protocol-Version, Mcp-Session-Id, Last-Event-ID",
		"Access-Control-Max-Age":        "600",
		"Access-Control-Expose-Headers": "ETag, Location, Retry-After, WWW-Authenticate",
		"Vary":                          "Origin",
	} {
		if got := w.Header().Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("credentials must not be enabled")
	}
}

func TestCORSAllowsHeadPreflight(t *testing.T) {
	h := CORS(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), []string{"http://localhost:5173"})
	r := httptest.NewRequest(http.MethodOptions, "/", nil)
	r.Header.Set("Origin", "http://localhost:5173")
	r.Header.Set("Access-Control-Request-Method", "HEAD")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Fatalf("HEAD preflight status=%d headers=%v", w.Code, w.Header())
	}
}

func TestCORSActualResponsesAndDeniedOrigins(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			h := CORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("ETag", `"v1"`)
				w.Header().Set("Location", "/resource/1")
				w.Header().Set("Retry-After", "30")
				WriteProblem(w, status, http.StatusText(status))
			}), []string{"http://localhost:5173"})
			for _, tc := range []struct {
				origin string
				cors   bool
			}{
				{"http://localhost:5173", true},
				{"http://localhost:5174", false},
			} {
				t.Run(tc.origin, func(t *testing.T) {
					r := httptest.NewRequest(http.MethodGet, "/api/v1/entities/items", nil)
					r.Header.Set("Origin", tc.origin)
					w := httptest.NewRecorder()
					h.ServeHTTP(w, r)
					if w.Code != status {
						t.Fatalf("status=%d", w.Code)
					}
					if tc.cors {
						if w.Header().Get("Access-Control-Allow-Origin") != tc.origin || w.Header().Get("Access-Control-Expose-Headers") != "ETag, Location, Retry-After, WWW-Authenticate" || w.Header().Get("Vary") != "Origin" {
							t.Fatalf("missing CORS response headers: %#v", w.Header())
						}
						for _, key := range []string{"ETag", "Location", "Retry-After"} {
							if w.Header().Get(key) == "" {
								t.Errorf("missing %s response header", key)
							}
						}
					} else if w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Access-Control-Expose-Headers") != "" || w.Header().Get("Vary") != "Origin" {
						t.Fatalf("disallowed origin received CORS headers: %#v", w.Header())
					}
				})
			}
		})
	}
}

func TestCORSDisabledIsTransparent(t *testing.T) {
	h := CORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), nil)
	r := httptest.NewRequest(http.MethodOptions, "/", nil)
	r.Header.Set("Origin", "http://localhost:5173")
	r.Header.Set("Access-Control-Request-Method", "GET")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("disabled CORS response: status=%d headers=%#v", w.Code, w.Header())
	}
}
