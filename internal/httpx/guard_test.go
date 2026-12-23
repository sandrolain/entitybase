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
