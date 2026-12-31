package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/store"
)

func (s service) currentTrashQuery(r *http.Request, source interface {
	GetEntity(context.Context, string) (store.EntityVersion, error)
}) (catalog.Entry, store.TrashQuery, error) {
	ctx := r.Context()
	name := r.PathValue("entity")
	cached, _ := s.c.Get(name)
	cached.Version.Name = name
	cached.Schema.TenantScoped = auth.TenantRequired(ctx)
	e, err := currentEntry(r, source, cached)
	if err != nil {
		return e, store.TrashQuery{}, err
	}
	if e.Entity.Trash == nil {
		return e, store.TrashQuery{}, store.ErrNotFound
	}
	id, _ := auth.FromContext(ctx)
	restriction, _ := access(r, e, policy.RestoreOperation(e.Entity))
	return e, store.TrashQuery{Schema: e.Schema, Tenant: id.Tenant, Access: restriction}, nil
}

func (s service) writeTrash(w http.ResponseWriter, r *http.Request) {
	var respond func()
	err := s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
		e, q, err := s.currentTrashQuery(r, tx)
		if err != nil {
			return err
		}
		respond, err = s.mutateTrash(w, r, e, tx, q)
		return err
	})
	if err != nil {
		s.auditRecordDenial(r, err)
		httpx.Error(w, r, err)
		return
	}
	respond()
}

type trashItem struct {
	ID        string    `json:"id"`
	RecordID  string    `json:"record_id"`
	DeletedAt time.Time `json:"deleted_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Title     string    `json:"title,omitempty"`
}

func (s service) listTrash(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	params := r.URL.Query()
	var page store.TrashPage
	var entry catalog.Entry
	err := s.c.Store.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
		var q store.TrashQuery
		var err error
		entry, q, err = s.currentTrashQuery(r, view)
		if err != nil {
			return err
		}
		if display := entry.Entity.Display; display != nil && display.Title != "" {
			// Permission to restore does not include permission to read.
			q.Read, q.ReadEnabled = access(r, entry, "read")
		}
		q.Limit, err = readLimit(params)
		if err != nil {
			return err
		}
		state, err := view.GetSyncState(ctx)
		if err != nil {
			return err
		}
		box, err := cursorCipher(state.HMACSecret)
		if err != nil {
			return err
		}
		// The position can belong to a root hidden by the restore rule.
		scope := []byte("trash:" + q.Schema.Name)
		if token := params.Get("cursor"); token != "" {
			if len(token) > 256 {
				return store.ErrInvalidCursor
			}
			sealed, err := base64.RawURLEncoding.Strict().DecodeString(token)
			if err != nil {
				return store.ErrInvalidCursor
			}
			position, err := box.Open(nil, nil, sealed, scope)
			if err != nil {
				return store.ErrInvalidCursor
			}
			q.After = string(position)
		}
		page, err = view.ListTrash(ctx, q)
		if err == nil && page.Next != "" {
			page.Next = base64.RawURLEncoding.EncodeToString(box.Seal(nil, nil, []byte(page.Next), scope))
		}
		return err
	})
	if err != nil {
		s.auditRecordDenial(r, err)
		httpx.Error(w, r, err)
		return
	}
	items := make([]trashItem, 0, len(page.Roots))
	for _, root := range page.Roots {
		item := trashItem{ID: root.GroupID, RecordID: root.ID, DeletedAt: root.DeletedAt, ExpiresAt: root.ExpiresAt}
		if root.Readable {
			item.Title = trashTitle(root.Data, entry.Entity.Display.Title)
		}
		items = append(items, item)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": page.Next})
}

// trashTitle returns a simple value as a short line of text, or nothing.
func trashTitle(data []byte, field string) string {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var record map[string]any
	if decoder.Decode(&record) != nil {
		return ""
	}
	var title string
	switch value := record[field].(type) {
	case string:
		title = value
	case json.Number:
		title = value.String()
	case bool:
		title = strconv.FormatBool(value)
	default:
		return ""
	}
	title = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, title))
	runes := []rune(title)
	if len(runes) > 200 {
		title = string(runes[:200])
	}
	return title
}

func (s service) mutateTrash(w http.ResponseWriter, r *http.Request, e catalog.Entry, tx store.Tx, q store.TrashQuery) (func(), error) {
	group := r.PathValue("id")
	ctx := r.Context()
	root, err := tx.GetTrashRoot(ctx, q, group)
	if err != nil {
		return nil, err
	}
	action, status := "purge", http.StatusNoContent
	respond := func() { w.WriteHeader(http.StatusNoContent) }
	if r.Method == http.MethodPost {
		action = "restore"
		if err := tx.RestoreTrash(ctx, q, group); err != nil {
			if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrReferenced) {
				return nil, httpx.Fail(http.StatusConflict, "Conflict")
			}
			return nil, err
		}
		read, _ := access(r, e, "read")
		rec, err := tx.GetVisibleRecord(ctx, e.Schema, root.ID, read)
		switch {
		case err == nil:
			out, err := Render(e, rec)
			if err != nil {
				return nil, err
			}
			status = http.StatusOK
			respond = func() {
				w.Header().Set("ETag", etag(rec.Revision))
				httpx.JSON(w, http.StatusOK, out)
			}
		case !errors.Is(err, store.ErrNotFound):
			return nil, err
		}
	} else if err := tx.PurgeTrash(ctx, q, group); err != nil {
		return nil, err
	}
	actor := "anonymous"
	if id, ok := auth.FromContext(ctx); ok {
		actor = id.Subject
	}
	event := audit.Entry(action, actor, r.Method, r.URL.Path, status)
	event.Entity, event.EntityID = e.Version.Name, root.ID
	return respond, tx.AppendAudit(ctx, event)
}
