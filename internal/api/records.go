package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

type Record struct {
	ID            string               `json:"id"`
	Revision      int                  `json:"revision"`
	SchemaVersion int                  `json:"schema_version"`
	CreatedAt     time.Time            `json:"created_at"`
	UpdatedAt     time.Time            `json:"updated_at"`
	Data          map[string]any       `json:"data"`
	Warnings      []registry.Violation `json:"warnings,omitempty"`
}

func Document(r store.Record) (map[string]any, error) {
	var doc map[string]any
	err := httpx.Decode(bytes.NewReader(r.Data), &doc)
	return doc, err
}
func Render(e catalog.Entry, r store.Record) (Record, error) {
	doc, err := Document(r)
	out := Record{r.ID, r.Revision, r.SchemaVersion, r.CreatedAt, r.UpdatedAt, doc, nil}
	if err == nil && r.InvalidSince != 0 {
		out.Warnings = e.Entity.Validate(doc)
	}
	return out, err
}
func Validation(v []registry.Violation) error {
	if len(v) == 0 {
		return nil
	}
	return &httpx.Failure{Code: 422, Message: "Validation failed", Details: map[string]any{"errors": v}}
}
func etag(n int) string { return fmt.Sprintf("%q", strconv.Itoa(n)) }
func match(r *http.Request, n int) error {
	if h := r.Header.Get("If-Match"); h != "" && h != "*" && h != etag(n) {
		return httpx.Fail(412, "Precondition Failed")
	}
	return nil
}
func writeRecord(w http.ResponseWriter, e catalog.Entry, r store.Record, status int) error {
	out, err := Render(e, r)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(r.Revision))
	httpx.JSON(w, status, out)
	return nil
}
func (s service) get(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	release := s.c.Read()
	e, err := entry(s.c, e.Version.Name)
	if err != nil {
		release()
		return err
	}
	rec, err := s.c.Store.GetRecord(r.Context(), e.Version.Name, r.PathValue("id"))
	release()
	if err != nil {
		return err
	}
	return writeRecord(w, e, rec, 200)
}
func (s service) create(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	var input map[string]any
	if err := httpx.Decode(r.Body, &input); err != nil {
		return err
	}
	if input == nil {
		return httpx.Fail(400, "Expected object")
	}
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	rec := store.Record{ID: id.String(), Revision: 1, CreatedAt: now, UpdatedAt: now}
	for {
		e, err = activeEntry(s.c, e.Version.Name)
		if err != nil {
			return err
		}
		doc, v := e.Entity.PrepareCreate(input)
		if err = Validation(v); err != nil {
			return err
		}
		rec.SchemaVersion = e.Version.Version
		rec.Data, err = json.Marshal(doc)
		if err != nil {
			return err
		}
		err = s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
			if err := checkVersion(r, tx, e); err != nil {
				return err
			}
			return tx.InsertRecord(r.Context(), e.Version.Name, rec)
		})
		if errors.Is(err, errRetry) {
			continue
		}
		if err != nil {
			return err
		}
		break
	}
	w.Header().Set("Location", r.URL.Path+"/"+rec.ID)
	return writeRecord(w, e, rec, 201)
}
func Merge(doc, patch map[string]any) {
	for k, v := range patch {
		if v == nil {
			delete(doc, k)
			continue
		}
		if obj, ok := v.(map[string]any); ok {
			old, ok := doc[k].(map[string]any)
			if !ok {
				old = map[string]any{}
			}
			Merge(old, obj)
			doc[k] = old
		} else {
			doc[k] = v
		}
	}
}
func Patch(c *catalog.Catalog, w http.ResponseWriter, r *http.Request, e catalog.Entry, admin bool) error {
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (typ != "application/json" && typ != "application/merge-patch+json") {
		return httpx.Fail(415, "Unsupported Media Type")
	}
	var patchValue any
	if err = httpx.Decode(r.Body, &patchValue); err != nil {
		return err
	}
	patch, ok := patchValue.(map[string]any)
	if !ok {
		return Validation([]registry.Violation{{Path: "", Message: "Expected object"}})
	}
	var rec store.Record
	for {
		release := c.Read()
		e, err = entry(c, e.Version.Name)
		if err == nil {
			rec, err = c.Store.GetRecord(r.Context(), e.Version.Name, r.PathValue("id"))
		}
		release()
		if err != nil {
			return err
		}
		if err = match(r, rec.Revision); err != nil {
			return err
		}
		if !admin {
			if err = Validation(e.Entity.CheckPatch(patch)); err != nil {
				return err
			}
		}
		doc, err := Document(rec)
		if err != nil {
			return err
		}
		Merge(doc, patch)
		if err = Validation(e.Entity.Validate(doc)); err != nil {
			return err
		}
		rec.Data, err = json.Marshal(doc)
		if err != nil {
			return err
		}
		rec.InvalidSince = 0
		rec.SchemaVersion = e.Version.Version
		rec.UpdatedAt = time.Now().UTC()
		err = c.Store.WithTx(r.Context(), func(tx store.Tx) error {
			if err := checkVersion(r, tx, e); err != nil {
				return err
			}
			old, err := tx.GetRecord(r.Context(), e.Version.Name, rec.ID)
			if err != nil {
				return err
			}
			if old.Revision != rec.Revision {
				return errRetry
			}
			return tx.UpdateRecord(r.Context(), e.Version.Name, rec, rec.Revision)
		})
		if errors.Is(err, errRetry) {
			continue
		}
		if err != nil {
			return err
		}
		rec.Revision++
		break
	}
	return writeRecord(w, e, rec, 200)
}
func (s service) patch(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	return Patch(s.c, w, r, e, false)
}
func (s service) remove(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	var err error
	for {
		e, err = activeEntry(s.c, e.Version.Name)
		if err != nil {
			return err
		}
		err = s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
			if err := checkVersion(r, tx, e); err != nil {
				return err
			}
			rec, err := tx.GetRecord(r.Context(), e.Version.Name, r.PathValue("id"))
			if err != nil {
				return err
			}
			if err = match(r, rec.Revision); err != nil {
				return err
			}
			return tx.DeleteRecord(r.Context(), e.Version.Name, rec.ID, rec.Revision)
		})
		if !errors.Is(err, errRetry) {
			break
		}
	}
	if err == nil {
		w.WriteHeader(204)
	}
	return err
}

var errRetry = errors.New("schema or record changed")

func entry(c *catalog.Catalog, name string) (catalog.Entry, error) {
	e, ok := c.Get(name)
	if !ok {
		return e, store.ErrNotFound
	}
	if e.Version.Status != "active" {
		return e, httpx.Fail(409, "Entity disabled")
	}
	return e, nil
}
func activeEntry(c *catalog.Catalog, name string) (catalog.Entry, error) {
	defer c.Read()()
	return entry(c, name)
}
func checkVersion(r *http.Request, tx store.Tx, e catalog.Entry) error {
	v, err := tx.GetEntity(r.Context(), e.Version.Name)
	if err != nil {
		return err
	}
	if v.Version != e.Version.Version || v.Status != e.Version.Status {
		return errRetry
	}
	return nil
}
