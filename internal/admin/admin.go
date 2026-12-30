package admin

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/store"
)

// Handler returns the control plane handler.
func Handler(s store.Store, maxBody int64, verifier *auth.Verifier, catalogs ...*catalog.Catalog) http.Handler {
	return HandlerWithOptions(s, maxBody, verifier, nil, nil, catalogs...)
}
func HandlerWithOptions(s store.Store, maxBody int64, verifier *auth.Verifier, limiter *auth.Limiter, sink audit.Sink, catalogs ...*catalog.Catalog) http.Handler {
	return HandlerWithReload(s, maxBody, verifier, limiter, sink, nil, catalogs...)
}

// HandlerWithReload wires the control plane with a reload operation that may
// refresh multiple authentication audiences.
func HandlerWithReload(s store.Store, maxBody int64, verifier *auth.Verifier, limiter *auth.Limiter, sink audit.Sink, reload func(context.Context) error, catalogs ...*catalog.Catalog) http.Handler {
	return HandlerWithSecrets(s, maxBody, verifier, limiter, sink, reload, false, catalogs...)
}

// HandlerWithSecrets also tells whether the server has a key for secret fields.
func HandlerWithSecrets(s store.Store, maxBody int64, verifier *auth.Verifier, limiter *auth.Limiter, sink audit.Sink, reload func(context.Context) error, secretsReady bool, catalogs ...*catalog.Catalog) http.Handler {
	ok := func(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }
	base := httpx.New(httpx.Routes{
		Register: func(m *http.ServeMux) {
			if len(catalogs) > 0 {
				register(m, s, catalogs[0], verifier, sink, reload, secretsReady)
			}
		},
		Health: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ok(w) }),
		Ready: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := s.Ping(r.Context()); err != nil {
				slog.WarnContext(r.Context(), "store not ready", "error", err)
				httpx.WriteProblem(w, http.StatusServiceUnavailable, "Service Unavailable")
				return
			}
			ok(w)
		}),
	}, maxBody)
	denied := func(r *http.Request, actor string, status int) {
		if sink != nil {
			sink.Record(audit.Entry("access_denied", actor, r.Method, r.URL.Path, status))
		}
	}
	if limiter != nil {
		return limiter.MiddlewareAudit(verifier, base, true, denied)
	}
	return verifier.MiddlewareAudit(base, true, denied)
}
