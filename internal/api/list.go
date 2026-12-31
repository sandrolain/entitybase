package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/telemetry"
)

type ListInput struct {
	Filter json.RawMessage `json:"filter,omitempty"`
	Sort   string          `json:"sort"`
	Fields string          `json:"fields"`
	Limit  *int            `json:"limit"`
	Cursor string          `json:"cursor"`
	Count  bool            `json:"count"`
	Expand []string        `json:"expand"`
	// Search orders the results by relevance; Match is words or substring.
	Search *string `json:"search"`
	Match  string  `json:"match"`
}

type listReader interface {
	Find(context.Context, store.FindQuery) (store.Page, error)
}

func selectFields(out *Record, fields string) {
	if fields == "" {
		return
	}
	selected := map[string]any{}
	for _, k := range strings.Split(fields, ",") {
		if v, ok := out.Data[k]; ok {
			selected[k] = v
		}
	}
	out.Data = selected
}

func readLimit(q url.Values) (int, error) {
	if !q.Has("limit") {
		return 20, nil
	}
	n, err := strconv.Atoi(q.Get("limit"))
	if err != nil || n < 1 || n > 200 {
		return 0, httpx.Fail(400, "Invalid limit")
	}
	return n, nil
}

func (s service) list(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	var in ListInput
	if r.Method == "POST" {
		if err := httpx.Decode(r.Body, &in); err != nil {
			return err
		}
	} else {
		q := r.URL.Query()
		in = ListInput{Filter: json.RawMessage(q.Get("filter")), Sort: q.Get("sort"), Fields: q.Get("fields"), Cursor: q.Get("cursor"), Expand: q["expand"]}
		if len(in.Expand) == 1 {
			in.Expand = strings.Split(in.Expand[0], ",")
		}
		if q.Has("search") {
			text := q.Get("search")
			in.Search = &text
		}
		in.Match = q.Get("match")
		limit, err := readLimit(q)
		if err != nil {
			return err
		}
		in.Limit = &limit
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
	if in.Match != "" && in.Match != "words" && in.Match != "substring" || in.Match != "" && in.Search == nil {
		return httpx.Fail(400, "Invalid match")
	}
	release := s.c.Read()
	e, err := entry(s.c, e.Version.Name)
	if err != nil {
		release()
		return err
	}
	ctx := r.Context()
	var p store.Page
	var items []Record
	read := func(view listReader) error {
		root := e
		var paths [][]string
		var expander *recordExpander
		if len(in.Expand) > 0 {
			snapshot, ok := view.(store.ReadSnapshot)
			if !ok {
				return errors.New("expand needs a snapshot")
			}
			expander = newRecordExpander(r, snapshot, e.Schema.TenantScoped)
			root, err = expander.root(ctx, e.Version.Name)
			if err != nil {
				return err
			}
		}
		restriction, allowed := access(r, root, "read")
		if !allowed {
			return s.denied(w, r)
		}
		if expander != nil {
			paths, err = expander.parse(ctx, in.Expand, root)
			if err != nil {
				return err
			}
		}
		fq := store.FindQuery{Access: restriction, Schema: root.Schema, Limit: limit, Cursor: in.Cursor, Count: in.Count}
		if in.Search != nil {
			fq.Search = &store.Search{Text: *in.Search, Substring: in.Match == "substring"}
		}
		if len(in.Filter) > 0 {
			fq.Filter, err = query.ParseFilter(in.Filter)
			if err != nil {
				return err
			}
			if err = fq.Filter.Validate(root.Entity); err != nil {
				return err
			}
		}
		fq.Sort, err = query.ParseSort(in.Sort)
		if err != nil {
			return err
		}
		if err = query.ValidateSort(fq.Sort, root.Entity); err != nil {
			return err
		}
		started := time.Now()
		p, err = view.Find(ctx, fq)
		telemetry.RecordQuery(ctx, root.Version.Name, in.Search != nil, time.Since(started))
		if err != nil {
			return err
		}
		items = make([]Record, 0, len(p.Records))
		for _, rec := range p.Records {
			out, x := Render(root, rec)
			if x != nil {
				return x
			}
			selectFields(&out, in.Fields)
			items = append(items, out)
		}
		if expander != nil {
			return expander.records(ctx, root, items, p.Records, paths)
		}
		return nil
	}
	if len(in.Expand) > 0 {
		err = s.c.Store.ReadSnapshot(ctx, func(view store.ReadSnapshot) error { return read(view) })
	} else {
		err = read(s.c.Store)
	}
	release()
	if err != nil {
		return err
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
