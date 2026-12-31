package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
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
func Error(w http.ResponseWriter, r *http.Request, err error) { ErrorWith(w, r, err, nil) }

// ErrorWith adds members to the problem of an error.
func ErrorWith(w http.ResponseWriter, r *http.Request, err error, members map[string]any) {
	status, title, details := problem(r, err)
	var fail *Failure
	if len(members) == 0 && details == nil && !errors.As(err, &fail) {
		WriteProblem(w, status, title)
		return
	}
	body := map[string]any{"type": "about:blank", "status": status, "title": title}
	maps.Copy(body, details)
	maps.Copy(body, members)
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func problem(r *http.Request, err error) (int, string, map[string]any) {
	var fail *Failure
	var qe *query.Error
	var tooLarge *http.MaxBytesError
	var unique *store.UniqueViolation
	switch {
	case errors.As(err, &fail):
		return fail.Code, fail.Message, fail.Details
	case errors.As(err, &unique):
		return http.StatusConflict, "Unique constraint violation", map[string]any{"fields": unique.Fields}
	case errors.Is(err, store.ErrNotFound):
		return 404, "Not Found", nil
	case errors.Is(err, store.ErrGone):
		return 410, "Gone", nil
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrReferenced):
		return 409, "Conflict", nil
	case errors.Is(err, store.ErrInvalidRelation):
		return 422, err.Error(), nil
	case errors.Is(err, store.ErrInvalidCursor), errors.Is(err, store.ErrInvalidSearch), errors.As(err, &qe):
		return 400, err.Error(), nil
	case errors.As(err, &tooLarge):
		return 413, "Request Entity Too Large", nil
	default:
		slog.ErrorContext(r.Context(), "request failed", "error", err)
		return 500, "Internal Server Error", nil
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
