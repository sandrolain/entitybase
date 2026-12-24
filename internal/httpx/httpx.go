// Package httpx contains the HTTP plumbing shared by the data and admin listeners.
package httpx

import (
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// Problem is an RFC 9457 problem details document.
type Problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
}

// Routes are the handlers of a listener. A nil Ready leaves /readyz unregistered.
type Routes struct {
	Health    http.Handler
	Ready     http.Handler
	Register  func(*http.ServeMux)
	MaxUpload int64
}

// WriteProblem writes a problem+json response.
func WriteProblem(w http.ResponseWriter, status int, title string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	// The status is already sent: an encoding failure means the client is gone.
	_ = json.NewEncoder(w).Encode(Problem{Type: "about:blank", Title: title, Status: status})
}

// WriteBodyError reports a failure to read a request body: 413 when the body
// exceeds the limit set by New, 400 otherwise.
func WriteBodyError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	status := http.StatusBadRequest
	if errors.As(err, &tooLarge) {
		status = http.StatusRequestEntityTooLarge
	}
	WriteProblem(w, status, http.StatusText(status))
}

// New builds the handler of a listener. Bodies are limited to maxBody bytes and
// are streamed: handlers that read them report errors with WriteBodyError.
func New(routes Routes, maxBody int64) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", routes.Health)
	if routes.Ready != nil {
		mux.Handle("GET /readyz", routes.Ready)
	}
	if routes.Register != nil {
		routes.Register(mux)
	}
	return wrapWithUploadLimit(mux, maxBody, routes.MaxUpload)
}

func wrap(mux *http.ServeMux, maxBody int64) http.Handler {
	return wrapWithUploadLimit(mux, maxBody, 0)
}

func wrapWithUploadLimit(mux *http.ServeMux, maxBody, maxUpload int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" || len(id) > 128 {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-ID", id)
		tw := &tracked{ResponseWriter: w}
		defer func() {
			value := recover()
			if value == nil {
				return
			}
			if value == http.ErrAbortHandler {
				panic(value)
			}
			slog.ErrorContext(r.Context(), "http handler panic", "panic", value, "request_id", id)
			if tw.wrote {
				// Abort, so that the client does not take a partial response as complete.
				panic(http.ErrAbortHandler)
			}
			WriteProblem(w, http.StatusInternalServerError, "Internal Server Error")
		}()
		bodyLimit := maxBody
		if maxUpload > 0 && isUploadRoute(r) {
			if maxUpload > math.MaxInt64-(1<<20) {
				bodyLimit = math.MaxInt64
			} else {
				bodyLimit = maxUpload + (1 << 20)
			}
		}
		if r.ContentLength > bodyLimit {
			WriteProblem(w, http.StatusRequestEntityTooLarge, "Request Entity Too Large")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
		if _, pattern := mux.Handler(r); pattern == "" {
			status := http.StatusNotFound
			if allow := allowed(mux, r); allow != "" {
				w.Header().Set("Allow", allow)
				status = http.StatusMethodNotAllowed
			}
			WriteProblem(w, status, http.StatusText(status))
			return
		}
		if bodylessAdminMutation(r) && browserMutation(r) {
			WriteProblem(w, http.StatusForbidden, "Forbidden")
			return
		}
		if !requireJSON(r) {
			WriteProblem(w, http.StatusUnsupportedMediaType, "Unsupported Media Type")
			return
		}
		// ServeHTTP, not the handler returned above, so that path values are set.
		mux.ServeHTTP(tw, r)
	})
}

// allowed lists the methods registered for the request path.
func allowed(mux *http.ServeMux, r *http.Request) string {
	var methods []string
	for _, method := range []string{"DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"} {
		probe := r.Clone(r.Context())
		probe.Method = method
		if _, pattern := mux.Handler(probe); pattern != "" {
			methods = append(methods, method)
		}
	}
	return strings.Join(methods, ", ")
}

type tracked struct {
	http.ResponseWriter
	wrote bool
}

func (w *tracked) WriteHeader(status int) {
	w.wrote = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *tracked) Write(p []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *tracked) Unwrap() http.ResponseWriter { return w.ResponseWriter }
