package admin

import (
	"log/slog"
	"net/http"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/store"
)

// Handler returns the control plane handler.
func Handler(s store.Store, maxBody int64, catalogs ...*catalog.Catalog) http.Handler {
	ok := func(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }
	return httpx.New(httpx.Routes{
		Register: func(m *http.ServeMux) {
			if len(catalogs) > 0 {
				register(m, catalogs[0])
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
}
