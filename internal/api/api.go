package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	fileblob "github.com/sandrolain/entitybase/internal/files"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/telemetry"
)

// Service returns the data API without authentication: the caller must have put
// a verified identity in the request context.
func Service(maxBody int64, tenantClaim string, sink audit.Sink, catalogs ...*catalog.Catalog) http.Handler {
	return ServiceWithFiles(maxBody, tenantClaim, sink, nil, 0, catalogs...)
}

// ServiceWithFiles returns the data API with optional file upload support.
func ServiceWithFiles(maxBody int64, tenantClaim string, sink audit.Sink, blobs *fileblob.Store, maxFileSize int64, catalogs ...*catalog.Catalog) http.Handler {
	return serviceHandler(maxBody, tenantClaim, sink, blobs, maxFileSize, 0, nil, catalogs...)
}

func serviceHandler(maxBody int64, tenantClaim string, sink audit.Sink, blobs *fileblob.Store, maxFileSize, minFree int64, keys *secrets.Keyring, catalogs ...*catalog.Catalog) http.Handler {
	base := httpx.New(httpx.Routes{Health: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }),
		Ready: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if len(catalogs) > 0 && catalogs[0].Store.Ping(r.Context()) != nil {
				httpx.WriteProblem(w, http.StatusServiceUnavailable, "Service Unavailable")
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}),
		MaxUpload: maxFileSize,
		Register: func(m *http.ServeMux) {
			if len(catalogs) == 0 {
				return
			}
			s := service{c: catalogs[0], sink: sink, blobs: blobs, maxFileSize: maxFileSize, minFree: minFree, keys: keys}
			m.HandleFunc("GET /api/v1/entities", s.listEntities)
			base := "/api/v1/entities/{entity}"
			m.HandleFunc("POST /api/v1/batch", s.batch)
			m.HandleFunc("POST "+base, s.handle(s.create))
			m.HandleFunc("GET "+base, s.handle(s.list))
			m.HandleFunc("POST "+base+"/query", s.handle(s.list))
			m.HandleFunc("GET "+base+"/schema", s.handle(s.schema))
			m.HandleFunc("GET "+base+"/metadata", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "no-store")
				s.handle(s.metadata)(w, r)
			})
			m.HandleFunc("GET "+base+"/changes", s.changes(tenantClaim))
			m.HandleFunc("GET "+base+"/trash", s.listTrash)
			m.HandleFunc("POST "+base+"/{id}/{a}/{b}", s.postNested)
			m.HandleFunc("DELETE "+base+"/trash/{id}", s.writeTrash)
			m.HandleFunc("GET "+base+"/{id}", s.handle(s.get))
			m.HandleFunc("GET "+base+"/{id}/permissions", s.handle(s.permissions))
			m.HandleFunc("PUT "+base+"/{id}", s.handle(s.create))
			m.HandleFunc("PATCH "+base+"/{id}", s.handle(s.patch))
			m.HandleFunc("DELETE "+base+"/{id}", s.handle(s.remove))
			m.HandleFunc("GET "+base+"/{id}/files", s.handle(s.listFiles))
			m.HandleFunc("GET "+base+"/{id}/files/{field}/{fileId}", s.handle(s.downloadFile))
			m.HandleFunc("DELETE "+base+"/{id}/files/{field}/{fileId}", s.handle(s.deleteFile))
			m.HandleFunc("GET "+base+"/{id}/secrets", s.handle(s.listSecrets))
			m.HandleFunc("PUT "+base+"/{id}/secrets/{field}", s.handle(s.putSecret))
			m.HandleFunc("DELETE "+base+"/{id}/secrets/{field}", s.handle(s.deleteSecret))
			m.HandleFunc("POST "+base+"/{id}/secrets/{field}/reveal", s.handle(s.revealSecret))
			m.HandleFunc("POST "+base+"/secrets/reveal", s.handle(s.revealSecrets))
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
	return protect(base, verifier, limiter, sink, catalogs...)
}

// HandlerWithFiles enables file endpoints while preserving the original constructors for callers without a file store.
func HandlerWithFiles(maxBody int64, verifier *auth.Verifier, limiter *auth.Limiter, sink audit.Sink, blobs *fileblob.Store, maxFileSize int64, catalogs ...*catalog.Catalog) http.Handler {
	return HandlerWithFilesMinFree(maxBody, verifier, limiter, sink, blobs, maxFileSize, 0, catalogs...)
}

// HandlerWithFilesMinFree enables uploads with a free-space threshold.
func HandlerWithFilesMinFree(maxBody int64, verifier *auth.Verifier, limiter *auth.Limiter, sink audit.Sink, blobs *fileblob.Store, maxFileSize, minFree int64, catalogs ...*catalog.Catalog) http.Handler {
	return HandlerWithSecrets(maxBody, verifier, limiter, sink, blobs, maxFileSize, minFree, nil, catalogs...)
}

// HandlerWithSecrets also enables secret fields. A nil keyring leaves them unavailable.
func HandlerWithSecrets(maxBody int64, verifier *auth.Verifier, limiter *auth.Limiter, sink audit.Sink, blobs *fileblob.Store, maxFileSize, minFree int64, keys *secrets.Keyring, catalogs ...*catalog.Catalog) http.Handler {
	base := serviceHandler(maxBody, verifier.TenantClaim(), sink, blobs, maxFileSize, minFree, keys, catalogs...)
	return protect(base, verifier, limiter, sink, catalogs...)
}
func protect(base http.Handler, verifier *auth.Verifier, limiter *auth.Limiter, sink audit.Sink, catalogs ...*catalog.Catalog) http.Handler {
	denied := func(r *http.Request, actor string, status int) {
		entity := requestEntity(r)
		if len(catalogs) > 0 {
			if _, ok := catalogs[0].Get(entity); ok {
				telemetry.RecordAccessDenied(r.Context(), entity, deniedOperation(r), status)
			}
		}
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
	c           *catalog.Catalog
	sink        audit.Sink
	blobs       *fileblob.Store
	maxFileSize int64
	minFree     int64
	keys        *secrets.Keyring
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
	entity := r.PathValue("entity")
	if _, ok := s.c.Get(entity); !ok {
		entity = ""
	}
	return deniedSink(w, r, s.sink, entity)
}
func deniedSink(w http.ResponseWriter, r *http.Request, sink audit.Sink, entities ...string) error {
	entity := ""
	if len(entities) > 0 {
		entity = entities[0]
	}
	return deniedOn(w, r, sink, r.URL.Path, entity, deniedOperation(r))
}

func deniedOn(w http.ResponseWriter, r *http.Request, sink audit.Sink, path, entity, operation string) error {
	id, ok := auth.FromContext(r.Context())
	status := http.StatusForbidden
	if sink != nil {
		actor := "anonymous"
		if ok {
			actor = id.Subject
		} else {
			status = http.StatusUnauthorized
		}
		sink.Record(audit.Entry("access_denied", actor, r.Method, path, status))
	} else if !ok {
		status = http.StatusUnauthorized
	}
	if entity != "" {
		telemetry.RecordAccessDenied(r.Context(), entity, operation, status)
	}
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		return httpx.Fail(401, "Unauthorized")
	}
	return httpx.Fail(403, "Forbidden")
}

func deniedOperation(r *http.Request) string {
	path := strings.TrimSuffix(r.URL.Path, "/")
	const prefix = "/api/v1/entities/"
	rest := strings.TrimPrefix(path, prefix)
	_, rest, hasEntity := strings.Cut(rest, "/")
	segments := strings.Split(rest, "/")
	if n := len(segments); hasEntity && n > 1 && segments[n-1] == "reveal" && (rest == "secrets/reveal" || n == 4 && segments[1] == "secrets") {
		return "reveal"
	}
	if hasEntity && len(segments) == 3 && segments[1] == "secrets" {
		return "update"
	}
	if hasEntity && len(segments) > 0 && (segments[0] == "trash" || (len(segments) == 2 && segments[1] == "restore")) {
		return "restore"
	}
	if hasEntity && len(segments) == 1 && segments[0] == "query" && r.Method == http.MethodPost {
		return "read"
	}
	if strings.Contains(path, "/files/") && (r.Method == http.MethodPost || r.Method == http.MethodDelete) {
		return "update"
	}
	switch r.Method {
	case http.MethodGet:
		return "read"
	case http.MethodPost, http.MethodPut:
		return "create"
	case http.MethodPatch:
		return "update"
	case http.MethodDelete:
		return "delete"
	default:
		return "read"
	}
}

func requestEntity(r *http.Request) string {
	if entity := r.PathValue("entity"); entity != "" {
		return entity
	}
	const prefix = "/api/v1/entities/"
	path := strings.TrimPrefix(r.URL.Path, prefix)
	if path == r.URL.Path {
		return ""
	}
	entity, _, _ := strings.Cut(path, "/")
	return entity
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
	s.auditDenial(r, err, r.PathValue("entity"), deniedOperation(r), r.PathValue("id") != "")
}

// deniedPath names the target of a request whose path does not.
func deniedPath(r *http.Request, entity, operation string) string {
	if r.PathValue("entity") != "" {
		return r.URL.Path
	}
	return r.URL.Path + " " + operation + " " + entity
}

func (s service) auditDenial(r *http.Request, err error, entity, operation string, record bool) {
	if auth.Disabled(r.Context()) {
		return
	}
	status := 0
	var denial *recordDenial
	if errors.As(err, &denial) {
		status = http.StatusForbidden
	} else if record && errors.Is(err, store.ErrNotFound) {
		status = http.StatusNotFound
	}
	if status != 0 {
		actor := "anonymous"
		if id, ok := auth.FromContext(r.Context()); ok {
			actor = id.Subject
		}
		if s.sink != nil {
			s.sink.Record(audit.Entry("access_denied", actor, r.Method, deniedPath(r, entity, operation), status))
		}
		if _, ok := s.c.Get(entity); ok {
			telemetry.RecordAccessDenied(r.Context(), entity, operation, status)
		}
	}
}
