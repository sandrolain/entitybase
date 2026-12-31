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
	if bodylessAdminMutation(r) && r.ContentLength == 0 {
		return true
	}
	if bodylessRestore(r) {
		return true
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodPatch {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return false
	}
	if mediaType == "multipart/form-data" {
		return isUploadRoute(r) && (r.Header.Get("Authorization") != "" || !browserMutation(r) || samePage(r))
	}
	return mediaType == "application/json" || mediaType == "application/merge-patch+json" || (r.Method == http.MethodPatch && mediaType == "application/json-patch+json")
}

// isUploadRoute recognizes only POST /api/v1/entities/{entity}/{id}/files/{field}.
func isUploadRoute(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/api/v1/entities/")
	if !ok {
		return false
	}
	parts := strings.Split(path, "/")
	return len(parts) == 4 && parts[0] != "" && parts[1] != "" && parts[2] == "files" && parts[3] != ""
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

// bodylessAdminMutation identifies the administrative routes exempt from JSON.
func bodylessAdminMutation(r *http.Request) bool {
	if r.Method == http.MethodPost && r.URL.Path == "/_admin/v1/jwks/reload" {
		return true
	}
	if r.Method == http.MethodPost {
		if id, ok := strings.CutPrefix(r.URL.Path, "/_admin/v1/deliveries/"); ok {
			id, ok = strings.CutSuffix(id, "/retry")
			return ok && id != "" && !strings.Contains(id, "/")
		}
	}
	name, ok := strings.CutPrefix(r.URL.Path, "/_admin/v1/entities/")
	if !ok {
		return false
	}
	if r.Method == http.MethodDelete {
		return name != "" && !strings.Contains(name, "/")
	}
	entity, ok := strings.CutSuffix(name, "/enable")
	return r.Method == http.MethodPost && ok && entity != "" && !strings.Contains(entity, "/")
}

func browserMutation(r *http.Request) bool {
	if len(r.Header.Values("Origin")) != 0 {
		return true
	}
	for _, site := range r.Header.Values("Sec-Fetch-Site") {
		if site != "none" && site != "same-origin" {
			return true
		}
	}
	return false
}

// samePage reports whether the browser certifies that the request comes from a
// page of this same listener, such as the dashboard. A page cannot set the
// header itself, and LoopbackHost keeps rebound names out.
func samePage(r *http.Request) bool {
	site, origin := r.Header.Values("Sec-Fetch-Site"), r.Header.Values("Origin")
	return len(site) == 1 && site[0] == "same-origin" && len(origin) == 1 &&
		(origin[0] == "http://"+r.Host || origin[0] == "https://"+r.Host)
}

// bodylessRestore exempts a trash restore or a reveal without a body, when it
// is authenticated or sent by a page of this listener: a browser cannot send
// Authorization cross origin without a preflight.
func bodylessRestore(r *http.Request) bool {
	if r.Method != http.MethodPost || r.ContentLength != 0 || r.Header.Get("Authorization") == "" && !samePage(r) {
		return false
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/api/v1/entities/")
	parts := strings.Split(path, "/")
	if !ok {
		return false
	}
	if len(parts) == 4 && parts[1] == "trash" && parts[3] == "restore" {
		return true
	}
	return len(parts) == 5 && parts[1] != "" && parts[2] == "secrets" && parts[3] != "" && parts[4] == "reveal"
}
