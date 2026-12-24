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
	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/document"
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
	restriction, allowed := access(r, e, "read")
	if !allowed {
		release()
		return s.denied(w, r)
	}
	rec, err := s.c.Store.GetVisibleRecord(r.Context(), e.Schema, r.PathValue("id"), restriction)
	release()
	if err != nil {
		return err
	}
	return writeRecord(w, e, rec, 200)
}
func (s service) create(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	if _, allowed := access(r, e, "create"); !allowed {
		return s.denied(w, r)
	}
	identity, _ := auth.FromContext(r.Context())
	var input map[string]any
	clientID := r.Method == http.MethodPut
	var id uuid.UUID
	var err error
	if clientID {
		if _, present := r.Header[http.CanonicalHeaderKey("If-Match")]; present {
			return httpx.Fail(http.StatusPreconditionFailed, "Precondition failed")
		}
		raw := r.PathValue("id")
		id, err = uuid.Parse(raw)
		if err != nil || id.Version() != 7 || id.Variant() != uuid.RFC4122 || id.String() != raw {
			return httpx.Fail(400, "Expected canonical UUIDv7")
		}
	} else {
		id, err = uuid.NewV7()
		if err != nil {
			return err
		}
	}
	if err := httpx.Decode(r.Body, &input); err != nil {
		return err
	}
	if input == nil {
		return httpx.Fail(400, "Expected object")
	}
	var fingerprint [32]byte
	if clientID {
		fingerprint, err = createFingerprint(input, identity.Subject, identity.Tenant)
		if err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	rec := store.Record{ID: id.String(), TenantID: identity.Tenant, Revision: 1, CreatedAt: now, UpdatedAt: now}
	var readable bool
	status := http.StatusCreated
	for {
		e, err = activeEntry(s.c, e.Version.Name)
		if err != nil {
			return err
		}
		restriction, allowed := access(r, e, "create")
		if !allowed {
			return s.denied(w, r)
		}
		err = s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
			if err := checkVersion(r, tx, e); err != nil {
				return err
			}
			doc, violations := e.Entity.PrepareCreateInput(input, identity.Subject, identity.Tenant)
			if !clientID {
				if err := Validation(violations); err != nil {
					return err
				}
				if err := Validation(e.Entity.Validate(doc)); err != nil {
					return err
				}
			}
			rec.SchemaVersion = e.Version.Version
			rec.Data, err = json.Marshal(doc)
			if err != nil {
				return err
			}
			if err := requireProposedMatch(r, tx, e, rec, restriction, nil); err != nil {
				return err
			}
			if clientID {
				existing, err := tx.CheckCreate(r.Context(), e.Version.Name, rec.ID, fingerprint)
				if err == nil {
					rec = existing
					status = http.StatusOK
					readable, err = canRead(r, tx, e, rec.ID)
					return err
				}
				if !errors.Is(err, store.ErrNotFound) {
					return err
				}
				if err := Validation(violations); err != nil {
					return err
				}
				if err := Validation(e.Entity.Validate(doc)); err != nil {
					return err
				}
			}
			if err := tx.InsertRecord(r.Context(), e.Version.Name, rec); err != nil {
				return err
			}
			if clientID {
				if err := tx.InsertCreateFingerprint(r.Context(), e.Version.Name, rec.ID, fingerprint); err != nil {
					return err
				}
			}
			readable, err = canRead(r, tx, e, rec.ID)
			return err
		})
		if errors.Is(err, errRetry) {
			continue
		}
		if err != nil {
			return err
		}
		break
	}
	location := r.URL.Path
	if !clientID {
		location += "/" + rec.ID
	}
	w.Header().Set("Location", location)
	if status == http.StatusOK {
		// A retry returns the current record without validating it again.
		rec.InvalidSince = 0
	}
	return writeMutation(w, e, rec, status, readable)
}
func Patch(c *catalog.Catalog, w http.ResponseWriter, r *http.Request, e catalog.Entry, admin bool, sinks ...audit.Sink) error {
	var patch map[string]any
	var err error
	var readable bool
	var rec store.Record
	if !admin && auth.Disabled(r.Context()) {
		patch, err = decodePatch(r)
		if err != nil {
			return err
		}
	}
	for {
		release := c.Read()
		e, err = entry(c, e.Version.Name)
		if err == nil {
			if admin {
				rec, err = c.Store.GetRecord(r.Context(), e.Version.Name, r.PathValue("id"))
				if err == nil {
					err = checkCorrection(r, rec)
				}
			} else {
				restriction, _ := access(r, e, "read")
				rec, err = c.Store.GetVisibleRecord(r.Context(), e.Schema, r.PathValue("id"), restriction)
			}
		}
		release()
		if err != nil {
			return err
		}
		var restriction *store.Access
		if !admin {
			var allowed bool
			restriction, allowed = access(r, e, "update")
			if !allowed {
				var sink audit.Sink
				if len(sinks) > 0 {
					sink = sinks[0]
				}
				return deniedSink(w, r, sink)
			}
		}
		if err = match(r, rec.Revision); err != nil {
			return err
		}
		if patch == nil {
			patch, err = decodePatch(r)
			if err != nil {
				return err
			}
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
		document.Merge(doc, patch)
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
			if admin {
				if err := checkCorrection(r, old); err != nil {
					return err
				}
			}
			if old.Revision != rec.Revision {
				return errRetry
			}
			if !admin {
				if err := requireMatch(r, tx, e, rec.ID, restriction, nil); err != nil {
					return err
				}
				if err := requireProposedMatch(r, tx, e, rec, restriction, old.Data); err != nil {
					return err
				}
			}
			if err := tx.UpdateRecord(r.Context(), e.Version.Name, rec, rec.Revision); err != nil {
				return err
			}
			if admin {
				readable = true
				identity, ok := auth.FromContext(r.Context())
				actor := "anonymous"
				if ok {
					actor = identity.Subject
				}
				return tx.AppendAudit(r.Context(), store.AuditEntry{ID: uuid.NewString(), Action: "correct", Entity: e.Version.Name, EntityID: rec.ID, Actor: actor, OccurredAt: time.Now().UTC()})
			}
			readable, err = canRead(r, tx, e, rec.ID)
			return err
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
	return writeMutation(w, e, rec, 200, readable)
}
func checkCorrection(r *http.Request, rec store.Record) error {
	if auth.TenantRequired(r.Context()) {
		identity, ok := auth.FromContext(r.Context())
		if !ok || identity.Tenant == "" || rec.TenantID != identity.Tenant {
			return store.ErrNotFound
		}
	}
	if rec.InvalidSince == 0 {
		return store.ErrConflict
	}
	return nil
}
func (s service) patch(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	if _, allowed := access(r, e, "update"); !allowed {
		return s.denied(w, r)
	}
	return Patch(s.c, w, r, e, false, s.sink)
}
func (s service) remove(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	if _, allowed := access(r, e, "delete"); !allowed {
		return s.denied(w, r)
	}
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
			read, _ := access(r, e, "read")
			rec, err := tx.GetVisibleRecord(r.Context(), e.Schema, r.PathValue("id"), read)
			if err != nil {
				return err
			}
			restriction, allowed := access(r, e, "delete")
			if !allowed {
				return s.denied(w, r)
			}
			if err := requireMatch(r, tx, e, rec.ID, restriction, nil); err != nil {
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

func decodePatch(r *http.Request) (map[string]any, error) {
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (typ != "application/json" && typ != "application/merge-patch+json") {
		return nil, httpx.Fail(415, "Unsupported Media Type")
	}
	var patchValue any
	if err = httpx.Decode(r.Body, &patchValue); err != nil {
		return nil, err
	}
	patch, ok := patchValue.(map[string]any)
	if !ok {
		return nil, Validation([]registry.Violation{{Path: "", Message: "Expected object"}})
	}
	return patch, nil
}
func requireMatch(r *http.Request, tx store.Tx, e catalog.Entry, id string, restriction *store.Access, old []byte) error {
	if restriction == nil {
		return nil
	}
	matched, err := tx.Match(r.Context(), e.Schema, id, restriction, old)
	if err != nil {
		return err
	}
	if !matched {
		return &recordDenial{httpx.Fail(403, "Forbidden")}
	}
	return nil
}

func requireProposedMatch(r *http.Request, tx store.Tx, e catalog.Entry, rec store.Record, restriction *store.Access, old []byte) error {
	if restriction == nil {
		return nil
	}
	matched, err := tx.MatchProposed(r.Context(), e.Schema, rec.TenantID, rec.Data, restriction, old)
	if err != nil {
		return err
	}
	if !matched {
		return &recordDenial{httpx.Fail(403, "Forbidden")}
	}
	return nil
}

type recordDenial struct{ *httpx.Failure }

func (e *recordDenial) Unwrap() error { return e.Failure }

func canRead(r *http.Request, tx store.Tx, e catalog.Entry, id string) (bool, error) {
	restriction, allowed := access(r, e, "read")
	if !allowed || restriction == nil {
		return allowed, nil
	}
	return tx.Match(r.Context(), e.Schema, id, restriction, nil)
}
func writeMutation(w http.ResponseWriter, e catalog.Entry, rec store.Record, status int, readable bool) error {
	if readable {
		return writeRecord(w, e, rec, status)
	}
	w.Header().Set("ETag", etag(rec.Revision))
	httpx.JSON(w, status, map[string]any{"id": rec.ID, "revision": rec.Revision, "schema_version": rec.SchemaVersion, "created_at": rec.CreatedAt, "updated_at": rec.UpdatedAt})
	return nil
}
