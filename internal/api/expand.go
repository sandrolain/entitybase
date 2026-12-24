package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

const maxExpandedRecords = 1000
const maxExpandedBytes = 10 << 20

func (e *recordExpander) entity(ctx context.Context, name string) (catalog.Entry, error) {
	if entry, ok := e.entries[name]; ok {
		return entry, nil
	}
	version, err := e.view.GetEntity(ctx, name)
	if err != nil {
		return catalog.Entry{}, err
	}
	entry, err := catalog.Compile(version)
	if err == nil {
		entry.Schema.TenantScoped = e.tenantScoped
		e.entries[name] = entry
	}
	return entry, err
}

func (e *recordExpander) root(ctx context.Context, name string) (catalog.Entry, error) {
	entry, err := e.entity(ctx, name)
	if err == nil && entry.Version.Status != "active" {
		return entry, httpx.Fail(409, "Entity disabled")
	}
	return entry, err
}

func (e *recordExpander) parse(ctx context.Context, paths []string, root catalog.Entry) ([][]string, error) {
	if len(paths) > 10 {
		return nil, httpx.Fail(400, "Too many expand paths")
	}
	seen := map[string]bool{}
	out := [][]string{}
	for _, raw := range paths {
		parts := strings.Split(raw, ".")
		if raw == "" || len(parts) > 2 {
			return nil, httpx.Fail(400, "Invalid expand path")
		}
		cur := root
		if len(parts) == 1 || root.Schema.Relations[parts[0]].Entity != "" {
			for i, p := range parts {
				rel, ok := cur.Schema.Relations[p]
				if !ok {
					return nil, httpx.Fail(400, "Unknown expand path")
				}
				if i == 0 && len(parts) == 2 {
					var err error
					cur, err = e.entity(ctx, rel.Entity)
					if errors.Is(err, store.ErrNotFound) {
						return nil, httpx.Fail(400, "Unknown expand path")
					}
					if err != nil {
						return nil, err
					}
				}
			}
		} else {
			child, err := e.entity(ctx, parts[0])
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			if err != nil || child.Schema.Relations[parts[1]].Entity != root.Version.Name {
				return nil, httpx.Fail(400, "Unknown expand path")
			}
		}
		if !seen[raw] {
			out = append(out, parts)
			seen[raw] = true
		}
	}
	return out, nil
}
func (e *recordExpander) records(ctx context.Context, root catalog.Entry, roots []Record, raw []store.Record, paths [][]string) error {
	parents := make([]*Record, len(roots))
	for i := range roots {
		parents[i] = &roots[i]
	}
	return e.expand(ctx, root, parents, raw, paths)
}

type recordExpander struct {
	entries        map[string]catalog.Entry
	tenantScoped   bool
	request        *http.Request
	view           store.ReadSnapshot
	remaining      int
	remainingBytes int
}

func newRecordExpander(r *http.Request, view store.ReadSnapshot, tenantScoped bool) *recordExpander {
	return &recordExpander{entries: make(map[string]catalog.Entry), request: r, view: view, tenantScoped: tenantScoped, remaining: maxExpandedRecords, remainingBytes: maxExpandedBytes}
}

func (e *recordExpander) consume(rec store.Record) error {
	if len(rec.Data) > e.remainingBytes {
		return httpx.Fail(400, "Expanded document size limit exceeded")
	}
	e.remainingBytes -= len(rec.Data)
	return nil
}

func (e *recordExpander) expand(ctx context.Context, source catalog.Entry, parents []*Record, raw []store.Record, paths [][]string) error {
	children := make(map[string][][]string)
	for _, path := range paths {
		field := path[0]
		if len(path) == 2 && source.Schema.Relations[field].Entity == "" {
			child := e.entries[field]
			if err := e.expandInverse(ctx, child, path[1], strings.Join(path, "."), parents); err != nil {
				return err
			}
			continue
		}
		nested := children[field]
		if len(path) > 1 {
			nested = append(nested, path[1:])
		}
		children[field] = nested
	}
	for _, path := range paths {
		field := path[0]
		nested, ok := children[field]
		if !ok {
			continue
		}
		delete(children, field)
		rel := source.Schema.Relations[field]
		target, err := e.entity(ctx, rel.Entity)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		references := make([][]string, len(parents))
		var found map[string]store.Record
		if err == nil && target.Version.Status == "active" {
			restriction, allowed := access(e.request, target, "read")
			if allowed {
				for i, rec := range raw {
					doc, err := Document(rec)
					if err != nil {
						return err
					}
					references[i] = relationIDs(doc[field], rel.Kind)
				}
				var err error
				found, err = e.lookup(ctx, target, references, restriction)
				if err != nil {
					return err
				}
			}
		}

		var next []*Record
		var nextRaw []store.Record
		for i, ids := range references {
			values := []*Record{}
			for _, id := range ids {
				related, ok := found[id]
				if !ok {
					continue
				}
				if e.remaining == 0 {
					return httpx.Fail(400, "Expanded record limit exceeded")
				}
				e.remaining--
				if err := e.consume(related); err != nil {
					return err
				}
				out, err := Render(target, related)
				if err != nil {
					return err
				}
				values = append(values, &out)
				next = append(next, &out)
				nextRaw = append(nextRaw, related)
			}
			if rel.Kind == "many" {
				setExpanded(parents[i], field, values)
			} else if len(values) > 0 {
				setExpanded(parents[i], field, values[0])
			}
		}
		if len(next) > 0 && len(nested) > 0 {
			if err := e.expand(ctx, target, next, nextRaw, nested); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *recordExpander) expandInverse(ctx context.Context, child catalog.Entry, field, key string, parents []*Record) error {
	items := make([][]store.Record, len(parents))
	truncated := make([]bool, len(parents))
	if len(parents) == 0 {
		return nil
	}
	if child.Version.Status == "active" {
		restriction, allowed := access(e.request, child, "read")
		if allowed {
			ids := make([]string, len(parents))
			for i, p := range parents {
				ids[i] = p.ID
			}
			for start := 0; start < len(ids); start += 100 {
				end := min(start+100, len(ids))
				cursor := ""
				for {
					filters := make([]*query.Filter, 0, end-start)
					for i := start; i < end; i++ {
						if len(items[i]) >= 101 {
							continue
						}
						if child.Schema.Relations[field].Kind == "many" {
							filters = append(filters, &query.Filter{Field: field, Op: "contains", Value: ids[i]})
						} else {
							filters = append(filters, &query.Filter{Field: field, Op: "eq", Value: ids[i]})
						}
					}
					if len(filters) == 0 {
						break
					}
					filter := filters[0]
					if len(filters) > 1 {
						filter = &query.Filter{Or: filters}
					}
					page, err := e.view.Find(ctx, store.FindQuery{Schema: child.Schema, Filter: filter, Access: restriction, Limit: 200, Cursor: cursor})
					if err != nil {
						return err
					}
					for _, rec := range page.Records {
						doc, err := Document(rec)
						if err != nil {
							return err
						}
						for i := start; i < end; i++ {
							if hasRelationID(doc[field], child.Schema.Relations[field].Kind, ids[i]) && len(items[i]) < 101 {
								items[i] = append(items[i], rec)
								if len(items[i]) == 101 {
									break
								}
							}
						}
						allFull := true
						for i := start; i < end; i++ {
							if len(items[i]) < 101 {
								allFull = false
								break
							}
						}
						if allFull {
							break
						}
					}
					allFull := true
					for i := start; i < end; i++ {
						if len(items[i]) < 101 {
							allFull = false
							break
						}
					}
					if allFull {
						break
					}
					if page.NextCursor == "" {
						break
					}
					cursor = page.NextCursor
				}
			}
		}
	}
	for i, parent := range parents {
		if len(items[i]) > 100 {
			truncated[i] = true
			items[i] = items[i][:100]
		}
		out := make([]*Record, 0, len(items[i]))
		for _, rec := range items[i] {
			if e.remaining == 0 {
				return httpx.Fail(400, "Expanded record limit exceeded")
			}
			e.remaining--
			if err := e.consume(rec); err != nil {
				return err
			}
			rendered, err := Render(child, rec)
			if err != nil {
				return err
			}
			out = append(out, &rendered)
		}
		setExpanded(parent, key, map[string]any{"items": out, "truncated": truncated[i]})
	}
	return nil
}

func hasRelationID(v any, kind, id string) bool {
	for _, got := range relationIDs(v, kind) {
		if got == id {
			return true
		}
	}
	return false
}

func setExpanded(parent *Record, field string, value any) {
	if parent.Expand == nil {
		parent.Expand = map[string]any{}
	}
	parent.Expand[field] = value
}

func (e *recordExpander) lookup(ctx context.Context, target catalog.Entry, references [][]string, restriction *store.Access) (map[string]store.Record, error) {
	var ids []string
	seen := map[string]bool{}
	for _, row := range references {
		for _, id := range row {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	found := map[string]store.Record{}
	loadedBytes := 0
	for batch := range slices.Chunk(ids, 1) {
		records, err := e.view.GetVisibleRecords(ctx, target.Schema, batch, restriction)
		if err != nil {
			return nil, err
		}
		if len(records)+len(found) > e.remaining {
			return nil, httpx.Fail(400, "Expanded record limit exceeded")
		}
		for id, rec := range records {
			loadedBytes += len(rec.Data)
			if loadedBytes > e.remainingBytes {
				return nil, httpx.Fail(400, "Expanded document size limit exceeded")
			}
			found[id] = rec
		}
	}
	return found, nil
}
func relationIDs(v any, kind string) []string {
	out := []string{}
	add := func(x any) {
		if id, ok := x.(string); ok && id != "" {
			out = append(out, id)
		}
	}
	if kind == "many" {
		if a, ok := v.([]any); ok {
			for _, x := range a {
				add(x)
			}
		}
	} else {
		add(v)
	}
	return out
}
