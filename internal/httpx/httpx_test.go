package httpx

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serve(h http.Handler, method, path string, body io.Reader) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, body)
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
	}
	h.ServeHTTP(w, r)
	return w
}

func assertProblem(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	var p Problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	if w.Code != status || p.Status != status || w.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("code=%d problem=%+v headers=%v", w.Code, p, w.Header())
	}
}

func TestRouting(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := New(Routes{Health: ok}, 8)

	if w := serve(h, "GET", "/healthz", nil); w.Code != 204 || w.Header().Get("X-Request-ID") == "" {
		t.Fatalf("health: %d %v", w.Code, w.Header())
	}
	assertProblem(t, serve(h, "GET", "/readyz", nil), 404)
	assertProblem(t, serve(h, "GET", "/health", nil), 404)
	w := serve(h, "POST", "/healthz", nil)
	assertProblem(t, w, 405)
	if got := w.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow=%q", got)
	}
	assertProblem(t, serve(h, "GET", "/healthz", strings.NewReader("123456789")), 413)
}

func TestBodyWithoutLengthAndPathValues(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /items/{id}", func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			WriteBodyError(w, err)
			return
		}
		_, _ = io.WriteString(w, r.PathValue("id"))
	})
	h := wrap(mux, 4)

	if w := serve(h, "POST", "/items/a1", strings.NewReader("ok")); w.Body.String() != "a1" {
		t.Fatalf("path value: %q", w.Body.String())
	}
	// Wrapping the reader hides its length, as with a chunked request.
	assertProblem(t, serve(h, "POST", "/items/a1", io.MultiReader(strings.NewReader("123456789"))), 413)
}

func TestPanic(t *testing.T) {
	h := New(Routes{Health: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("secret detail") })}, 8)
	w := serve(h, "GET", "/healthz", nil)
	assertProblem(t, w, 500)
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatal("panic detail leaked")
	}
}
