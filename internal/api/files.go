package api

import (
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/files"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
)

const (
	maxFilesPerField    = 100
	fileSpaceCheckBytes = 8 << 20
	// transferIdle bounds a stalled upload or download, not its whole duration.
	transferIdle = 30 * time.Second
)

type fileMetadata struct {
	ID          string    `json:"id"`
	Field       string    `json:"field"`
	Name        string    `json:"name"`
	ContentType string    `json:"content_type"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256"`
	CreatedAt   time.Time `json:"created_at"`
}

func metadata(f store.File) fileMetadata {
	return fileMetadata{f.ID, f.Field, f.Name, f.ContentType, f.Size, f.SHA256, f.CreatedAt}
}

// POST /{id}/{a}/{b} is shared by uploads and trash restore to avoid
// overlapping ServeMux patterns.
func (s service) postNested(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("id") == "trash" && r.PathValue("b") == "restore" {
		r.SetPathValue("id", r.PathValue("a"))
		s.writeTrash(w, r)
		return
	}
	if r.PathValue("a") != "files" {
		httpx.WriteProblem(w, http.StatusNotFound, "Not Found")
		return
	}
	r.SetPathValue("field", r.PathValue("b"))
	s.handle(s.uploadFile)(w, r)
}

func (s service) filePrecheck(r *http.Request, e catalog.Entry, field string, requireDefinition bool) (store.Record, registry.FileField, error) {
	definition, ok := e.Entity.Files[field]
	if requireDefinition && !ok {
		return store.Record{}, registry.FileField{}, store.ErrNotFound
	}
	read, visible := access(r, e, "read")
	if !visible {
		return store.Record{}, registry.FileField{}, store.ErrNotFound
	}
	rec, err := s.c.Store.GetVisibleRecord(r.Context(), e.Schema, r.PathValue("id"), read)
	if err != nil {
		return store.Record{}, registry.FileField{}, err
	}
	restriction, allowed := access(r, e, "update")
	if !allowed {
		return store.Record{}, registry.FileField{}, &recordDenial{httpx.Fail(403, "Forbidden")}
	}
	if err := s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
		current, err := currentEntry(r, tx, e)
		if err != nil {
			return err
		}
		return requireMatch(r, tx, current, rec.ID, restriction, nil)
	}); err != nil {
		return store.Record{}, registry.FileField{}, err
	}
	return rec, definition, nil
}

func (s service) uploadFile(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	if s.blobs == nil || s.maxFileSize <= 0 {
		return store.ErrNotFound
	}
	field := r.PathValue("field")
	rec, definition, err := s.filePrecheck(r, e, field, true)
	if err != nil {
		return err
	}
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "multipart/form-data" {
		return httpx.Fail(415, "Unsupported Media Type")
	}
	if err := match(r, rec.Revision); err != nil {
		return err
	}
	if err := s.checkFileSpace(); err != nil {
		return err
	}
	maxSize := s.maxFileSize
	if definition.MaxSizeBytes > 0 && definition.MaxSizeBytes < maxSize {
		maxSize = definition.MaxSizeBytes
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return httpx.Fail(400, "Invalid multipart body")
	}
	part, err := mr.NextPart()
	if err != nil {
		return multipartReadError(err)
	}
	if part.FormName() != "file" || part.FileName() == "" {
		_ = part.Close()
		return httpx.Fail(400, "Expected one file part named file")
	}
	body := &recordedReader{r: httpx.ExtendingReader(w, part, transferIdle)}
	stream := &fileSpaceReader{r: body, check: s.checkFileSpace}
	blob, err := s.blobs.Save(r.Context(), stream, maxSize, definition.Types)
	closeErr := part.Close()
	if err != nil {
		return mapBlobError(err, body.err)
	}
	if err := s.checkFileSpace(); err != nil {
		_ = s.blobs.Remove(blob.ID)
		return err
	}
	if closeErr != nil {
		_ = s.blobs.Remove(blob.ID)
		if errors.Is(closeErr, syscall.ENOSPC) {
			return httpx.Fail(http.StatusInsufficientStorage, "Insufficient Storage")
		}
		return httpx.Fail(400, "Invalid multipart body")
	}
	if extra, err := mr.NextPart(); err != io.EOF {
		if extra != nil {
			_ = extra.Close()
		}
		_ = s.blobs.Remove(blob.ID)
		if err != nil && extra == nil {
			return multipartReadError(err)
		}
		return httpx.Fail(400, "Expected one file part named file")
	}
	if _, err := io.Copy(io.Discard, httpx.ExtendingReader(w, r.Body, transferIdle)); err != nil {
		_ = s.blobs.Remove(blob.ID)
		return multipartReadError(err)
	}
	name := safeFileName(part.FileName())
	file := store.File{ID: blob.ID, Entity: e.Version.Name, RecordID: rec.ID, Field: field, Name: name, ContentType: blob.ContentType, Size: blob.Size, SHA256: blob.SHA256, CreatedAt: time.Now().UTC()}
	var replaced []store.File
	err = s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
		current, err := currentEntry(r, tx, e)
		if err != nil {
			return err
		}
		currentDefinition, declared := current.Entity.Files[field]
		if !declared {
			return store.ErrNotFound
		}
		definition = currentDefinition
		currentLimit := s.maxFileSize
		if definition.MaxSizeBytes > 0 && definition.MaxSizeBytes < currentLimit {
			currentLimit = definition.MaxSizeBytes
		}
		if blob.Size > currentLimit {
			return httpx.Fail(413, "Request Entity Too Large")
		}
		if !fileTypeAllowed(blob.ContentType, definition.Types) {
			return httpx.Fail(415, "Unsupported Media Type")
		}
		if err = checkVersion(r, tx, current); err != nil {
			return err
		}
		read, _ := access(r, current, "read")
		old, err := tx.GetVisibleRecord(r.Context(), current.Schema, rec.ID, read)
		if err != nil {
			return err
		}
		if err := match(r, old.Revision); err != nil {
			return err
		}
		if old.Revision != rec.Revision {
			return errRetry
		}
		restriction, allowed := access(r, current, "update")
		if !allowed {
			return &recordDenial{httpx.Fail(403, "Forbidden")}
		}
		if err := requireMatch(r, tx, current, rec.ID, restriction, nil); err != nil {
			return err
		}
		if err := match(r, old.Revision); err != nil {
			return err
		}
		doc, err := Document(old)
		if err != nil {
			return err
		}
		if err := Validation(current.Entity.Validate(doc)); err != nil {
			return err
		}
		replaced, err = tx.ListFiles(r.Context(), current.Version.Name, rec.ID)
		if err != nil {
			return err
		}
		var inField []store.File
		for _, existing := range replaced {
			if existing.Field == field {
				inField = append(inField, existing)
			}
		}
		if definition.Multiple && len(inField) >= maxFilesPerField {
			return httpx.Fail(409, "Too many files")
		}
		if !definition.Multiple {
			for _, existing := range inField {
				if err := tx.RemoveFile(r.Context(), current.Version.Name, rec.ID, existing.ID); err != nil {
					return err
				}
			}
		}
		if err := tx.AddFile(r.Context(), file); err != nil {
			return err
		}
		old.UpdatedAt = time.Now().UTC()
		return tx.UpdateRecord(r.Context(), current.Version.Name, old, old.Revision)
	})
	if err != nil {
		_ = s.blobs.Remove(blob.ID)
		if errors.Is(err, errRetry) {
			return httpx.Fail(409, "Conflict")
		}
		return err
	}
	if !definition.Multiple {
		for _, old := range replaced {
			if old.Field == field {
				touchRemovedBlob(s.blobs, old.ID)
			}
		}
	}
	w.Header().Set("ETag", etag(rec.Revision+1))
	httpx.JSON(w, http.StatusCreated, metadata(file))
	return nil
}

func (s service) checkFileSpace() error {
	if s.minFree == 0 {
		return nil
	}
	free, err := AvailableFileSpace(s.blobs.Directory())
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			return httpx.Fail(http.StatusInsufficientStorage, "Insufficient Storage")
		}
		return err
	}
	if free < s.minFree {
		return httpx.Fail(http.StatusInsufficientStorage, "Insufficient Storage")
	}
	return nil
}

func multipartReadError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return err
	}
	return httpx.Fail(400, "Invalid multipart body")
}

// recordedReader remembers a failure of the request body, to tell it apart from
// a failure of the file store.
type recordedReader struct {
	r   io.Reader
	err error
}

func (r *recordedReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

// mapBlobError leaves a failure of the store as it is, so that it answers 500.
func mapBlobError(err, bodyErr error) error {
	switch {
	case errors.Is(err, syscall.ENOSPC):
		return httpx.Fail(http.StatusInsufficientStorage, "Insufficient Storage")
	case errors.Is(err, files.ErrTooLarge):
		return httpx.Fail(413, "Request Entity Too Large")
	case errors.Is(err, files.ErrType):
		return httpx.Fail(415, "Unsupported Media Type")
	case bodyErr != nil:
		return multipartReadError(bodyErr)
	default:
		return err
	}
}

type fileSpaceReader struct {
	r     io.Reader
	check func() error
	read  int64
}

func (r *fileSpaceReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.read += int64(n)
	if r.read >= fileSpaceCheckBytes {
		r.read %= fileSpaceCheckBytes
		if checkErr := r.check(); checkErr != nil {
			return n, checkErr
		}
	}
	return n, err
}
func fileTypeAllowed(actual string, types []string) bool {
	for _, typ := range types {
		if typ == actual || (strings.HasSuffix(typ, "/*") && strings.HasPrefix(actual, strings.TrimSuffix(typ, "*"))) {
			return true
		}
	}
	return len(types) == 0
}
func safeFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	var b strings.Builder
	for _, r := range name {
		if !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	name = b.String()
	for len(name) > 255 {
		_, n := utf8.DecodeRuneInString(name)
		name = name[n:]
	}
	if name == "" || name == "." {
		return "file"
	}
	return name
}

func (s service) listFiles(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	var out []fileMetadata
	denied := false
	err := s.c.Store.ReadSnapshot(r.Context(), func(view store.ReadSnapshot) error {
		current, err := currentEntry(r, view, e)
		if err != nil {
			return err
		}
		read, allowed := access(r, current, "read")
		if !allowed {
			denied = true
			return nil
		}
		if _, err = view.GetVisibleRecord(r.Context(), current.Schema, r.PathValue("id"), read); err != nil {
			return err
		}
		list, err := view.ListFiles(r.Context(), current.Version.Name, r.PathValue("id"))
		if err != nil {
			return err
		}
		out = make([]fileMetadata, 0, len(list))
		for _, f := range list {
			out = append(out, metadata(f))
		}
		return nil
	})
	if denied {
		return s.denied(w, r)
	}
	if err == nil {
		httpx.JSON(w, 200, map[string]any{"items": out})
	}
	return err
}

func (s service) downloadFile(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	if s.blobs == nil {
		return store.ErrNotFound
	}
	var f store.File
	denied := false
	err := s.c.Store.ReadSnapshot(r.Context(), func(view store.ReadSnapshot) error {
		current, err := currentEntry(r, view, e)
		if err != nil {
			return err
		}
		read, allowed := access(r, current, "read")
		if !allowed {
			denied = true
			return nil
		}
		if _, err = view.GetVisibleRecord(r.Context(), current.Schema, r.PathValue("id"), read); err != nil {
			return err
		}
		f, err = view.GetFile(r.Context(), current.Version.Name, r.PathValue("id"), r.PathValue("fileId"))
		return err
	})
	if denied {
		return s.denied(w, r)
	}
	if err != nil {
		return err
	}
	if f.Field != r.PathValue("field") {
		return store.ErrNotFound
	}
	body, err := s.blobs.Open(f.ID)
	if err != nil {
		return store.ErrNotFound
	}
	defer func() { _ = body.Close() }()
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": f.Name})
	w.Header().Set("Content-Type", f.ContentType)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(httpx.ExtendingWriter(w, transferIdle), r, f.Name, f.CreatedAt, body)
	return nil
}

func (s service) deleteFile(w http.ResponseWriter, r *http.Request, e catalog.Entry) error {
	if s.blobs == nil {
		return store.ErrNotFound
	}
	field := r.PathValue("field")
	rec, _, err := s.filePrecheck(r, e, field, false)
	if err != nil {
		return err
	}
	if err := match(r, rec.Revision); err != nil {
		return err
	}
	var removed store.File
	err = s.c.Store.WithTx(r.Context(), func(tx store.Tx) error {
		current, err := currentEntry(r, tx, e)
		if err != nil {
			return err
		}
		if err = checkVersion(r, tx, current); err != nil {
			return err
		}
		read, _ := access(r, current, "read")
		old, err := tx.GetVisibleRecord(r.Context(), current.Schema, rec.ID, read)
		if err != nil {
			return err
		}
		if err := match(r, old.Revision); err != nil {
			return err
		}
		if old.Revision != rec.Revision {
			return errRetry
		}
		restriction, allowed := access(r, current, "update")
		if !allowed {
			return &recordDenial{httpx.Fail(403, "Forbidden")}
		}
		if err := requireMatch(r, tx, current, rec.ID, restriction, nil); err != nil {
			return err
		}
		if err := match(r, old.Revision); err != nil {
			return err
		}
		removed, err = tx.GetFile(r.Context(), current.Version.Name, rec.ID, r.PathValue("fileId"))
		if err != nil {
			return err
		}
		if removed.Field != field {
			return store.ErrNotFound
		}
		if err := tx.RemoveFile(r.Context(), current.Version.Name, rec.ID, removed.ID); err != nil {
			return err
		}
		old.UpdatedAt = time.Now().UTC()
		return tx.UpdateRecord(r.Context(), current.Version.Name, old, old.Revision)
	})
	if err != nil {
		if errors.Is(err, errRetry) {
			return httpx.Fail(409, "Conflict")
		}
		return err
	}
	touchRemovedBlob(s.blobs, removed.ID)
	w.Header().Set("ETag", etag(rec.Revision+1))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func touchRemovedBlob(blobs *files.Store, id string) {
	if err := blobs.Touch(id); err != nil {
		slog.Warn("touch removed file blob", "blob_id", id, "error", err)
	}
}
