package api

import (
	"errors"
	"net/http"

	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

// Service returns the data API without authentication: the caller must have put
// a verified identity in the request context.
func Service(maxBody int64, tenantClaim string, sink audit.Sink, catalogs ...*catalog.Catalog) http.Handler {
	base := httpx.New(httpx.Routes{Health: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }),
		Ready: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if len(catalogs) > 0 && catalogs[0].Store.Ping(r.Context()) != nil {
				httpx.WriteProblem(w, http.StatusServiceUnavailable, "Service Unavailable")
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}),
		Register: func(m *http.ServeMux) {
			if len(catalogs) == 0 {
				return
			}
			s := service{catalogs[0], sink}
			base := "/api/v1/entities/{entity}"
			m.HandleFunc("POST "+base, s.handle(s.create))
			m.HandleFunc("GET "+base, s.handle(s.list))
			m.HandleFunc("POST "+base+"/query", s.handle(s.list))
			m.HandleFunc("GET "+base+"/schema", s.handle(s.schema))
			m.HandleFunc("GET "+base+"/changes", s.changes(tenantClaim))
			m.HandleFunc("GET "+base+"/trash", s.listTrash)
			m.HandleFunc("POST "+base+"/trash/{id}/restore", s.writeTrash)
			m.HandleFunc("DELETE "+base+"/trash/{id}", s.writeTrash)
			m.HandleFunc("GET "+base+"/{id}", s.handle(s.get))
			m.HandleFunc("PUT "+base+"/{id}", s.handle(s.create))
			m.HandleFunc("PATCH "+base+"/{id}", s.handle(s.patch))
			m.HandleFunc("DELETE "+base+"/{id}", s.handle(s.remove))
		}}, maxBody)
	return base
}

// SchemaVisible reports whether the caller may perform any operation on an entity.
func SchemaVisible(r *http.Request, e catalog.Entry) bool { return schemaAllowed(r, e) }

// Handler returns the data plane handler.
func Handler(maxBody int64, verifier *auth.Verifier, catalogs ...*catalog.Catalog) http.Handler {
	return HandlerWithOptions(maxBody, verifier, nil, nil, catalogs...)
}
func HandlerWithOptions(maxBody int64, verifier *auth.Verifier, limiter *auth.Limiter, sink audit.Sink, catalogs ...*catalog.Catalog) http.Handler {
	base := Service(maxBody, verifier.TenantClaim(), sink, catalogs...)
	denied := func(r *http.Request, actor string, status int) {
		if sink != nil {
			sink.Record(audit.Entry("access_denied", actor, r.Method, r.URL.Path, status))
		}
	}
	if limiter != nil {
		return limiter.MiddlewareAudit(verifier, base, false, denied)
	}
	return verifier.MiddlewareAudit(base, false, denied)
}

type service struct {
	c    *catalog.Catalog
	sink audit.Sink
}
type action func(http.ResponseWriter, *http.Request, catalog.Entry) error

func (s service) handle(fn action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		e, ok := s.c.Get(r.PathValue("entity"))
		if !ok {
			s.auditRecordDenial(r, store.ErrNotFound)
			httpx.WriteProblem(w, 404, "Not Found")
			return
		}
		if e.Version.Status != "active" {
			httpx.WriteProblem(w, 409, "Entity disabled")
			return
		}
		if err := fn(w, r, e); err != nil {
			s.auditRecordDenial(r, err)
			httpx.Error(w, r, err)
		}
	}
}

// access returns the record restriction and whether the operation is available to the caller.
func access(r *http.Request, e catalog.Entry, op string) (*store.Access, bool) {
	id, authenticated := auth.FromContext(r.Context())
	return policy.Decide(e.Entity, op, policy.Identity{Subject: id.Subject, Roles: id.Roles, Tenant: id.Tenant, Present: authenticated}, auth.TenantRequired(r.Context()), auth.Disabled(r.Context()))
}

func (s service) denied(w http.ResponseWriter, r *http.Request) error {
	return deniedSink(w, r, s.sink)
}
func deniedSink(w http.ResponseWriter, r *http.Request, sink audit.Sink) error {
	id, ok := auth.FromContext(r.Context())
	if sink != nil {
		actor := "anonymous"
		status := 403
		if ok {
			actor = id.Subject
		} else {
			status = 401
		}
		sink.Record(audit.Entry("access_denied", actor, r.Method, r.URL.Path, status))
	}
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		return httpx.Fail(401, "Unauthorized")
	}
	return httpx.Fail(403, "Forbidden")
}

func schemaAllowed(r *http.Request, e catalog.Entry) bool {
	for _, op := range registry.Operations() {
		if op == "restore" && e.Entity.Trash == nil {
			continue
		}
		if _, ok := access(r, e, op); ok {
			return true
		}
	}
	return false
}

func (s service) auditRecordDenial(r *http.Request, err error) {
	if s.sink == nil || auth.Disabled(r.Context()) {
		return
	}
	status := 0
	var denial *recordDenial
	if errors.As(err, &denial) {
		status = http.StatusForbidden
	} else if r.PathValue("id") != "" && errors.Is(err, store.ErrNotFound) {
		status = http.StatusNotFound
	}
	if status != 0 {
		actor := "anonymous"
		if id, ok := auth.FromContext(r.Context()); ok {
			actor = id.Subject
		}
		s.sink.Record(audit.Entry("access_denied", actor, r.Method, r.URL.Path, status))
	}
}
