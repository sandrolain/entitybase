package api

import (
	"net/http"

	"github.com/sandrolain/entitybase/internal/httpx"
)

// Handler returns the data plane handler.
func Handler(maxBody int64) http.Handler {
	return httpx.New(httpx.Routes{Health: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})}, maxBody)
}
