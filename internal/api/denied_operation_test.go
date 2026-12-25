package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDeniedOperation(t *testing.T) {
	tests := []struct {
		name, method, path, want string
	}{
		{"query post is read", http.MethodPost, "/api/v1/entities/notes/query", "read"},
		{"trash list is restore", http.MethodGet, "/api/v1/entities/notes/trash", "restore"},
		{"trash restore is restore", http.MethodPost, "/api/v1/entities/notes/trash/abc/restore", "restore"},
		{"trash purge is restore", http.MethodDelete, "/api/v1/entities/notes/trash/abc", "restore"},
		{"upload restore field is update", http.MethodPost, "/api/v1/entities/notes/abc/files/restore/blob", "update"},
		{"upload query field is update", http.MethodPost, "/api/v1/entities/notes/abc/files/query/blob", "update"},
		{"upload trash field is update", http.MethodPost, "/api/v1/entities/notes/abc/files/trash/blob", "update"},
		{"ordinary post is create", http.MethodPost, "/api/v1/entities/notes", "create"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, tt.path, nil)
			if got := deniedOperation(r); got != tt.want {
				t.Fatalf("deniedOperation() = %q, want %q", got, tt.want)
			}
		})
	}
}
