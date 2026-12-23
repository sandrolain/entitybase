package httpx

import (
	"mime"
	"net"
	"net/http"
	"strings"
)

// Until authentication exists these two checks are what keeps a web page opened
// in a local browser from using the API.

// requireJSON rejects bodies a browser may send cross origin without a preflight.
func requireJSON(r *http.Request) bool {
	if r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodPatch {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && (mediaType == "application/json" || mediaType == "application/merge-patch+json")
}

// LoopbackHost protects a listener bound to loopback against DNS rebinding, by
// accepting only loopback names in the Host header. Other listeners are
// returned unchanged, because their public names are not known.
func LoopbackHost(listen net.Addr, next http.Handler) http.Handler {
	tcp, ok := listen.(*net.TCPAddr)
	if !ok || !tcp.IP.IsLoopback() {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		host = strings.Trim(host, "[]")
		if ip := net.ParseIP(host); !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
			WriteProblem(w, http.StatusMisdirectedRequest, "Misdirected Request")
			return
		}
		next.ServeHTTP(w, r)
	})
}
