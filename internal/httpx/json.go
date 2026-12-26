package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

type Failure struct {
	Code    int
	Message string
	Details map[string]any
}

func (e *Failure) Error() string             { return e.Message }
func Fail(code int, message string) *Failure { return &Failure{Code: code, Message: message} }
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func Error(w http.ResponseWriter, r *http.Request, err error) {
	var fail *Failure
	var qe *query.Error
	var tooLarge *http.MaxBytesError
	var unique *store.UniqueViolation
	switch {
	case errors.As(err, &fail):
		body := map[string]any{"type": "about:blank", "status": fail.Code, "title": fail.Message}
		for k, v := range fail.Details {
			body[k] = v
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(fail.Code)
		_ = json.NewEncoder(w).Encode(body)
	case errors.As(err, &unique):
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "about:blank", "status": http.StatusConflict, "title": "Unique constraint violation", "fields": unique.Fields})
	case errors.Is(err, store.ErrNotFound):
		WriteProblem(w, 404, "Not Found")
	case errors.Is(err, store.ErrGone):
		WriteProblem(w, 410, "Gone")
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrReferenced):
		WriteProblem(w, 409, "Conflict")
	case errors.Is(err, store.ErrInvalidRelation):
		WriteProblem(w, 422, err.Error())
	case errors.Is(err, store.ErrInvalidCursor), errors.Is(err, store.ErrInvalidSearch), errors.As(err, &qe):
		WriteProblem(w, 400, err.Error())
	case errors.As(err, &tooLarge):
		WriteProblem(w, 413, "Request Entity Too Large")
	default:
		slog.ErrorContext(r.Context(), "request failed", "error", err)
		WriteProblem(w, 500, "Internal Server Error")
	}
}
func Decode(rd io.Reader, v any) error {
	d := json.NewDecoder(rd)
	d.UseNumber()
	if err := d.Decode(v); err != nil {
		return bodyError(err)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return bodyError(err)
	}
	return nil
}
func bodyError(err error) error {
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return err
	}
	return Fail(400, "Invalid JSON")
}
