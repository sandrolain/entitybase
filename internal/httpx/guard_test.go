package httpx

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequireJSON(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /x", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := wrap(mux, 1024)
	for contentType, code := range map[string]int{
		"": 415, "text/plain": 415, "application/x-www-form-urlencoded": 415,
		"application/json": 204, "application/json; charset=utf-8": 204,
	} {
		r := httptest.NewRequest("POST", "/x", strings.NewReader("{}"))
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Errorf("%q: %d, want %d", contentType, w.Code, code)
		}
	}
}

func TestMultipartAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, auth, origin string
		want                             bool
	}{
		{"upload", "POST", "/api/v1/entities/docs/42/files/image", "", "", true},
		{"authenticated browser upload", "POST", "/api/v1/entities/docs/42/files/image", "Bearer token", "https://foreign.example", true},
		{"browser upload denied", "POST", "/api/v1/entities/docs/42/files/image", "", "https://foreign.example", false},
		{"missing field", "POST", "/api/v1/entities/docs/42/files/", "", "", false},
		{"empty entity", "POST", "/api/v1/entities//42/files/image", "", "", false},
		{"extra segment", "POST", "/api/v1/entities/docs/42/files/image/extra", "", "", false},
		{"wrong method", "PUT", "/api/v1/entities/docs/42/files/image", "", "", false},
		{"other route", "POST", "/api/v1/entities/docs/42", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
			if tc.auth != "" {
				r.Header.Set("Authorization", tc.auth)
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if got := requireJSON(r); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestAdminPutAcceptsMergePatchContentType(t *testing.T) {
	r := httptest.NewRequest(http.MethodPut, "/_admin/v1/entities/items", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/merge-patch+json")
	if !requireJSON(r) {
		t.Fatal("administrative PUT rejected previously accepted content type")
	}
}

func TestLoopbackHost(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	serve := func(listen, host string) int {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		LoopbackHost(&net.TCPAddr{IP: net.ParseIP(listen)}, next).ServeHTTP(w, r)
		return w.Code
	}
	for host, code := range map[string]int{
		"localhost:8080": 204, "127.0.0.1": 204, "[::1]:8080": 204,
		"attacker.example": 421, "127.0.0.1.attacker.example:8080": 421, "": 421,
	} {
		if got := serve("127.0.0.1", host); got != code {
			t.Errorf("%q: %d, want %d", host, got, code)
		}
	}
	if got := serve("0.0.0.0", "attacker.example"); got != 204 {
		t.Errorf("public listener: %d", got)
	}
}

func TestBodylessAdminMutationRejectsBrowserRequests(t *testing.T) {
	mux := http.NewServeMux()
	routes := []struct{ method, path string }{
		{"POST", "/_admin/v1/entities/orders/enable"},
		{"DELETE", "/_admin/v1/entities/orders"},
		{"POST", "/_admin/v1/jwks/reload"},
		{"POST", "/_admin/v1/deliveries/123/retry"},
	}
	for _, route := range routes {
		mux.HandleFunc(route.method+" "+route.path, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	}
	h := wrap(mux, 1024)
	for _, route := range routes {
		for _, tc := range []struct {
			origin, site string
			want         int
		}{
			{"", "", 204}, {"", "none", 204}, {"", "same-origin", 204},
			{"https://foreign.example", "", 403}, {"null", "same-origin", 403},
			{"", "cross-site", 403}, {"", "same-site", 403},
		} {
			r := httptest.NewRequest(route.method, route.path, nil)
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.site != "" {
				r.Header.Set("Sec-Fetch-Site", tc.site)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Errorf("%s %s origin=%q site=%q: got %d want %d", route.method, route.path, tc.origin, tc.site, w.Code, tc.want)
			}
		}
	}
}

func TestBodylessRestore(t *testing.T) {
	for _, tc := range []struct {
		path, authorization string
		want                bool
	}{
		{"/api/v1/entities/notes/trash/1/restore", "Bearer t", true},
		{"/api/v1/entities/notes/1/secrets/passphrase/reveal", "Bearer t", true},
		{"/api/v1/entities/notes/1/secrets/passphrase/reveal", "", false},
		{"/api/v1/entities/notes/trash/1/restore", "", false},
		{"/api/v1/entities/notes", "Bearer t", false},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, nil)
		if tc.authorization != "" {
			r.Header.Set("Authorization", tc.authorization)
		}
		if got := requireJSON(r); got != tc.want {
			t.Errorf("%s with %q: got %v", tc.path, tc.authorization, got)
		}
	}
}

func TestPageOfTheSameListener(t *testing.T) {
	for _, tc := range []struct {
		origin, site string
		want         bool
	}{
		{"http://127.0.0.1:8080", "same-origin", true},
		{"http://127.0.0.1:8080", "cross-site", false},
		{"http://127.0.0.1:8080", "", false},
		{"http://127.0.0.1:9000", "same-origin", false},
		{"http://localhost:8080", "same-site", false},
		{"null", "same-origin", false},
		{"https://foreign.example", "cross-site", false},
	} {
		for path, contentType := range map[string]string{
			"/api/v1/entities/docs/42/files/image":          "multipart/form-data; boundary=x",
			"/api/v1/entities/docs/trash/1/restore":         "",
			"/api/v1/entities/docs/42/secrets/token/reveal": "",
		} {
			r := httptest.NewRequest(http.MethodPost, path, nil)
			r.Host = "127.0.0.1:8080"
			r.Header.Set("Origin", tc.origin)
			if tc.site != "" {
				r.Header.Set("Sec-Fetch-Site", tc.site)
			}
			if contentType != "" {
				r.Header.Set("Content-Type", contentType)
			}
			if got := requireJSON(r); got != tc.want {
				t.Errorf("%s origin=%q site=%q: got %v", path, tc.origin, tc.site, got)
			}
		}
	}
}
