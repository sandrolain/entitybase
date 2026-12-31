package api

import (
	"errors"
	"net/http"
	"sort"

	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

type entityItem struct {
	Name       string   `json:"name"`
	Label      string   `json:"label"`
	Operations []string `json:"operations"`
}

func possibleOperations(r *http.Request, e catalog.Entry) []string {
	var out []string
	id, authenticated := auth.FromContext(r.Context())
	identity := policy.Identity{Subject: id.Subject, Roles: id.Roles, Tenant: id.Tenant, Present: authenticated}
	for _, op := range registry.Operations() {
		if op == "restore" && e.Entity.Trash == nil || op == "reveal" && len(e.Entity.Secrets) == 0 {
			continue
		}
		check := op
		if op == "restore" {
			check = policy.RestoreOperation(e.Entity)
		}
		if _, ok := access(r, e, check); !ok {
			continue
		}
		if auth.Disabled(r.Context()) {
			out = append(out, op)
			continue
		}
		result, _ := policy.Evaluate(e.Entity, check, id.Roles, e.Schema.TenantScoped, identity)
		if result != "no" {
			out = append(out, op)
		}
	}
	return out
}

func (s service) listEntities(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	items := make([]entityItem, 0)
	err := s.c.Store.ReadSnapshot(r.Context(), func(view store.ReadSnapshot) error {
		for _, cached := range s.c.Entries() {
			version, err := view.GetEntity(r.Context(), cached.Version.Name)
			if err == store.ErrNotFound {
				continue
			}
			if err != nil {
				return err
			}
			if version.Status != "active" {
				continue
			}
			e, err := currentEntry(r, view, cached)
			if err != nil {
				return err
			}
			ops := possibleOperations(r, e)
			if len(ops) == 0 {
				continue
			}
			label := e.Entity.Name
			if e.Entity.Display != nil {
				if e.Entity.Display.Label != nil {
					label = *e.Entity.Display.Label
				}
			}
			items = append(items, entityItem{Name: e.Version.Name, Label: label, Operations: ops})
		}
		return nil
	})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items})
}

type relationMetadata struct {
	Field      string `json:"field"`
	Entity     string `json:"entity"`
	Kind       string `json:"kind"`
	Accessible bool   `json:"accessible"`
}

type displayMetadata struct {
	Label   *string  `json:"label"`
	Title   *string  `json:"title"`
	Columns []string `json:"columns"`
	Order   []string `json:"order"`
}

type secretMetadata struct {
	Field   string `json:"field"`
	Mode    string `json:"mode"`
	MaxSize int64  `json:"max_size"`
}

type fileFieldMetadata struct {
	Field        string   `json:"field"`
	MaxSize      int64    `json:"max_size"`
	MaxCount     int      `json:"max_count"`
	ContentTypes []string `json:"content_types"`
}

func (s service) metadata(w http.ResponseWriter, r *http.Request, cached catalog.Entry) error {
	w.Header().Set("Cache-Control", "no-store")
	var result map[string]any
	denied := false
	err := s.c.Store.ReadSnapshot(r.Context(), func(view store.ReadSnapshot) error {
		e, err := currentEntry(r, view, cached)
		if err != nil {
			return err
		}
		ops := possibleOperations(r, e)
		if len(ops) == 0 {
			denied = true
			httpx.Error(w, r, s.denied(w, r))
			return nil
		}
		label := e.Entity.Name
		if e.Entity.Display != nil {
			if e.Entity.Display.Label != nil {
				label = *e.Entity.Display.Label
			}
		}
		relations := make([]relationMetadata, 0, len(e.Entity.Relations))
		fields := make([]string, 0, len(e.Entity.Relations))
		for field := range e.Entity.Relations {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		for _, field := range fields {
			relation := e.Entity.Relations[field]
			accessible := false
			if targetVersion, getErr := view.GetEntity(r.Context(), relation.Entity); getErr == nil && targetVersion.Status == "active" {
				if target, compileErr := catalog.Compile(targetVersion); compileErr == nil {
					target.Schema.TenantScoped = e.Schema.TenantScoped
					accessible = len(possibleOperations(r, target)) > 0
				}
			}
			entity := relation.Entity
			if !accessible {
				entity = ""
			}
			relations = append(relations, relationMetadata{Field: field, Entity: entity, Kind: relation.Kind, Accessible: accessible})
		}
		files := make([]fileFieldMetadata, 0, len(e.Entity.Files))
		for field, file := range e.Entity.Files {
			maxCount := 1
			if file.Multiple {
				maxCount = 0
			}
			files = append(files, fileFieldMetadata{Field: field, MaxSize: file.MaxSizeBytes, MaxCount: maxCount, ContentTypes: append([]string{}, file.Types...)})
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Field < files[j].Field })
		secrets := make([]secretMetadata, 0, len(e.Entity.Secrets))
		for field, secret := range e.Entity.Secrets {
			secrets = append(secrets, secretMetadata{Field: field, Mode: secret.Mode, MaxSize: secret.MaxSizeBytes})
		}
		sort.Slice(secrets, func(i, j int) bool { return secrets[i].Field < secrets[j].Field })
		indexes := make([]map[string]any, 0, len(e.Entity.Indexes))
		for _, index := range e.Entity.Indexes {
			indexes = append(indexes, map[string]any{"fields": index.Fields, "array": index.Array, "fold": index.Fold})
		}
		result = map[string]any{"name": e.Version.Name, "version": e.Version.Version, "label": label, "schema": e.Entity.Schema, "relations": relations, "files": files, "secrets": secrets, "search": append([]string{}, e.Entity.Search...), "indexes": indexes, "unindexed": e.Entity.Query.Unindexed, "trash": e.Entity.Trash != nil, "assigned": append([]string{}, e.Entity.AssignedFields()...), "operations": ops}
		display := displayMetadata{Columns: []string{}, Order: []string{}}
		if d := e.Entity.Display; d != nil {
			display.Label = d.Label
			if d.Title != "" {
				display.Title = &d.Title
			}
			display.Columns, display.Order = append(display.Columns, d.Columns...), append(display.Order, d.Order...)
		}
		result["display"] = display
		return nil
	})
	if err == nil && !denied {
		httpx.JSON(w, http.StatusOK, result)
	}
	return err
}

type permissionOperations struct {
	Read   bool `json:"read"`
	Update bool `json:"update"`
	Delete bool `json:"delete"`
	Reveal bool `json:"reveal"`
}

func (s service) permissions(w http.ResponseWriter, r *http.Request, cached catalog.Entry) error {
	w.Header().Set("Cache-Control", "no-store")
	var operations permissionOperations
	err := s.c.Store.ReadSnapshot(r.Context(), func(view store.ReadSnapshot) error {
		e, err := currentEntry(r, view, cached)
		if err != nil {
			return err
		}
		read, allowed := access(r, e, "read")
		if !allowed {
			return store.ErrNotFound
		}
		if _, err = view.GetVisibleRecord(r.Context(), e.Schema, r.PathValue("id"), read); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return store.ErrNotFound
			}
			return err
		}
		operations.Read = true
		for _, op := range []string{"update", "delete", "reveal"} {
			if op == "reveal" && len(e.Entity.Secrets) == 0 {
				continue
			}
			restriction, allowed := access(r, e, op)
			if !allowed {
				continue
			}
			matched := true
			if restriction != nil {
				matched, err = view.Match(r.Context(), e.Schema, r.PathValue("id"), restriction, nil)
				if err != nil {
					return err
				}
			}
			switch op {
			case "update":
				operations.Update = matched
			case "delete":
				operations.Delete = matched
			case "reveal":
				operations.Reveal = matched
			}
		}
		return nil
	})
	if err == nil {
		httpx.JSON(w, http.StatusOK, map[string]any{"operations": operations})
	}
	return err
}
