package httpx

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

func TestUploadBodyLimitAndTrackedUnwrap(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		maxUpload  int64
		want       int
	}{
		{"upload exception", "/api/v1/entities/docs/42/files/image", 2, http.StatusOK},
		{"disabled exception", "/api/v1/entities/docs/42/files/image", 0, http.StatusRequestEntityTooLarge},
		{"other route", "/api/v1/entities/docs/42", 2, http.StatusRequestEntityTooLarge},
		{"saturates on overflow", "/api/v1/entities/docs/42/files/image", int64(^uint64(0) >> 1), http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(Routes{Health: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), Register: func(m *http.ServeMux) {
				m.HandleFunc("POST /api/v1/entities/{entity}/{id}/files/{field}", func(w http.ResponseWriter, r *http.Request) {
					if _, ok := w.(interface{ Unwrap() http.ResponseWriter }); !ok {
						t.Fatal("tracked writer does not unwrap")
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						WriteBodyError(w, err)
						return
					}
					_, _ = w.Write(body)
				})
			}, MaxUpload: tc.maxUpload}, 1)
			r := httptest.NewRequest("POST", tc.path, strings.NewReader("123"))
			r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%q", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

func TestExtendingIOWithServerTimeouts(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(ExtendingReader(w, r.Body, 180*time.Millisecond))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out := ExtendingWriter(w, 180*time.Millisecond)
		for i := range body {
			if _, err := out.Write(body[i : i+1]); err != nil {
				return
			}
			time.Sleep(45 * time.Millisecond)
		}
	})
	s := httptest.NewUnstartedServer(h)
	s.Config.ReadTimeout = 80 * time.Millisecond
	s.Config.WriteTimeout = 80 * time.Millisecond
	s.Start()
	defer s.Close()

	pr, pw := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, s.URL, pr)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		for i := 0; i < 5; i++ {
			if _, err := pw.Write([]byte("x")); err != nil {
				result <- err
				return
			}
			time.Sleep(45 * time.Millisecond)
		}
		result <- pw.Close()
	}()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed despite progress: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || string(got) != "xxxxx" {
		t.Fatalf("status=%d body=%q", resp.StatusCode, got)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestExtendingReaderFailsAfterIdle(t *testing.T) {
	timedOut := make(chan struct{}, 1)
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(ExtendingReader(w, r.Body, 70*time.Millisecond)); err != nil {
			timedOut <- struct{}{}
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	s.Config.ReadTimeout = time.Second
	s.Config.WriteTimeout = time.Second
	s.Start()
	defer s.Close()

	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("first"))
		time.Sleep(150 * time.Millisecond)
		_, _ = pw.Write([]byte("late"))
		_ = pw.Close()
	}()
	req, err := http.NewRequest(http.MethodPost, s.URL, pr)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_ = resp.Body.Close()
	}
	select {
	case <-timedOut:
	case <-time.After(time.Second):
		t.Fatal("server did not stop the idle read")
	}
}
