package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

type ListInput struct {
	Filter json.RawMessage `json:"filter"`
	Sort   string          `json:"sort"`
	Fields string          `json:"fields"`
	Limit  *int            `json:"limit"`
	Cursor string          `json:"cursor"`
	Count  bool            `json:"count"`
}

func (s service) list(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	if _, allowed := access(r, e, "read"); !allowed {
		return s.denied(w, r)
	}
	var in ListInput
	if r.Method == "POST" {
		if err := httpx.Decode(r.Body, &in); err != nil {
			return err
		}
	} else {
		q := r.URL.Query()
		in = ListInput{Filter: json.RawMessage(q.Get("filter")), Sort: q.Get("sort"), Fields: q.Get("fields"), Cursor: q.Get("cursor")}
		if q.Has("limit") {
			n, err := strconv.Atoi(q.Get("limit"))
			if err != nil || n < 1 {
				return httpx.Fail(400, "Invalid limit")
			}
			in.Limit = &n
		}
		if q.Has("count") {
			b, err := strconv.ParseBool(q.Get("count"))
			if err != nil {
				return httpx.Fail(400, "Invalid count")
			}
			in.Count = b
		}
	}
	limit := 20
	if in.Limit != nil {
		limit = *in.Limit
		if limit < 1 || limit > 200 {
			return httpx.Fail(400, "Invalid limit")
		}
	}
	release := s.c.Read()
	defer func() {
		if release != nil {
			release()
		}
	}()
	e, err := entry(s.c, e.Version.Name)
	if err != nil {
		return err
	}
	restriction, allowed := access(r, e, "read")
	if !allowed {
		return s.denied(w, r)
	}
	fq := store.FindQuery{Access: restriction, Schema: e.Schema, Limit: limit, Cursor: in.Cursor, Count: in.Count}
	if len(in.Filter) > 0 {
		fq.Filter, err = query.ParseFilter(in.Filter)
		if err != nil {
			return err
		}
		if err = fq.Filter.Validate(e.Entity); err != nil {
			return err
		}
	}
	fq.Sort, err = query.ParseSort(in.Sort)
	if err != nil {
		return err
	}
	if err = query.ValidateSort(fq.Sort, e.Entity); err != nil {
		return err
	}
	p, err := s.c.Store.Find(r.Context(), fq)
	release()
	release = nil
	if err != nil {
		return err
	}
	items := make([]Record, 0, len(p.Records))
	for _, rec := range p.Records {
		out, err := Render(e, rec)
		if err != nil {
			return err
		}
		if in.Fields != "" {
			selected := map[string]any{}
			for _, k := range strings.Split(in.Fields, ",") {
				if v, ok := out.Data[k]; ok {
					selected[k] = v
				}
			}
			out.Data = selected
		}
		items = append(items, out)
	}
	result := map[string]any{"items": items, "next_cursor": p.NextCursor}
	if p.Total != nil {
		result["total"] = *p.Total
	}
	httpx.JSON(w, 200, result)
	return nil
}
func (s service) schema(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	defer s.c.Read()()
	e, err := entry(s.c, e.Version.Name)
	if err != nil {
		return err
	}
	if !schemaAllowed(r, e) {
		return s.denied(w, r)
	}
	if r.URL.Query().Has("version") {
		v, err := strconv.Atoi(r.URL.Query().Get("version"))
		if err != nil || v < 1 {
			return httpx.Fail(400, "Invalid version")
		}
		version, err := s.c.Store.GetEntityVersion(r.Context(), e.Version.Name, v)
		if err != nil {
			return err
		}
		e, err = catalog.Compile(version)
		if err != nil {
			return err
		}
	}
	httpx.JSON(w, 200, json.RawMessage(e.Entity.Schema))
	return nil
}
