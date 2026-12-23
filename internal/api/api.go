package api

import (
	"net/http"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
)

// Handler returns the data plane handler.
func Handler(maxBody int64, catalogs ...*catalog.Catalog) http.Handler {
	return httpx.New(httpx.Routes{Health: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }),
		Register: func(m *http.ServeMux) {
			if len(catalogs) == 0 {
				return
			}
			s := service{catalogs[0]}
			base := "/api/v1/entities/{entity}"
			m.HandleFunc("POST "+base, s.handle(s.create))
			m.HandleFunc("GET "+base, s.handle(s.list))
			m.HandleFunc("POST "+base+"/query", s.handle(s.list))
			m.HandleFunc("GET "+base+"/schema", s.handle(s.schema))
			m.HandleFunc("GET "+base+"/{id}", s.handle(s.get))
			m.HandleFunc("PATCH "+base+"/{id}", s.handle(s.patch))
			m.HandleFunc("DELETE "+base+"/{id}", s.handle(s.remove))
		}}, maxBody)
}

type service struct{ c *catalog.Catalog }
type action func(http.ResponseWriter, *http.Request, catalog.Entry) error

func (s service) handle(fn action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		e, ok := s.c.Get(r.PathValue("entity"))
		if !ok {
			httpx.WriteProblem(w, 404, "Not Found")
			return
		}
		if e.Version.Status != "active" {
			httpx.WriteProblem(w, 409, "Entity disabled")
			return
		}
		if err := fn(w, r, e); err != nil {
			httpx.Error(w, r, err)
		}
	}
}
