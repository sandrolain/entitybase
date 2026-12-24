package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectManagementExample(t *testing.T) {
	f := setup(t, false)
	mux := http.NewServeMux()
	mux.Handle("/_admin/", f.admin)
	mux.Handle("/api/", f.data)
	server := httptest.NewServer(mux)
	defer server.Close()

	paths, err := filepath.Glob(filepath.Join("..", "..", "deploy", "compose", "entities", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	defs := make([]json.RawMessage, 0, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		defs = append(defs, data)
	}
	if len(defs) != 3 {
		t.Fatalf("got %d example definitions, want 3", len(defs))
	}
	body, err := json.Marshal(defs)
	if err != nil {
		t.Fatal(err)
	}
	call := func(user, method, path, body string, want int) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token := f.tokens[user]; token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			data, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, user, resp.StatusCode, want, data)
		}
		return resp
	}
	resp := call("admin", http.MethodPost, "/_admin/v1/apply", string(body), http.StatusOK)
	_ = resp.Body.Close()

	created := func(user, entity, body string) string {
		t.Helper()
		resp := call(user, http.MethodPost, "/api/v1/entities/"+entity, body, http.StatusCreated)
		defer func() { _ = resp.Body.Close() }()
		return resp.Header.Get("Location")
	}
	project := created("owner", "projects", `{"name":"Example","members":["bob"],"status":"active"}`)
	otherProject := created("owner", "projects", `{"name":"Other","members":["bob"],"status":"active"}`)
	if project == "" {
		t.Fatal("project response has no Location")
	}
	call("owner", http.MethodGet, project, "", http.StatusOK)
	call("other", http.MethodGet, project, "", http.StatusOK)
	call("other", http.MethodPatch, project, `{"name":"changed"}`, http.StatusForbidden)
	call("other", http.MethodDelete, project, "", http.StatusForbidden)

	taskBody := `{"project_id":"` + strings.TrimPrefix(project, "/api/v1/entities/projects/") + `","title":"Review","status":"todo","assignee_id":"bob","due_at":"2026-12-25T10:00:00Z"}`
	task := created("other", "tasks", taskBody)
	call("owner", http.MethodGet, task, "", http.StatusOK)
	call("other", http.MethodPatch, task, `{"status":"doing"}`, http.StatusOK)
	call("other", http.MethodPatch, task, `{"project_id":"`+strings.TrimPrefix(otherProject, "/api/v1/entities/projects/")+`"}`, http.StatusForbidden)
	call("other", http.MethodDelete, task, "", http.StatusForbidden)

	reminderBody := `{"task_id":"` + strings.TrimPrefix(task, "/api/v1/entities/tasks/") + `","remind_at":"2026-12-25T09:00:00Z"}`
	call("owner", http.MethodPost, "/api/v1/entities/reminders", strings.TrimSuffix(reminderBody, "}")+`,"owner_id":"bob"}`, http.StatusUnprocessableEntity)
	reminder := created("owner", "reminders", reminderBody)
	call("other", http.MethodGet, reminder, "", http.StatusNotFound)
	call("other", http.MethodPatch, reminder, `{"remind_at":"2026-12-25T11:00:00Z"}`, http.StatusNotFound)
	call("other", http.MethodDelete, reminder, "", http.StatusNotFound)

	// A task deletion by its project owner cascades to its reminders.
	call("owner", http.MethodDelete, task, "", http.StatusNoContent)
	call("owner", http.MethodGet, reminder, "", http.StatusNotFound)

	task = created("other", "tasks", taskBody)
	reminderBody = `{"task_id":"` + strings.TrimPrefix(task, "/api/v1/entities/tasks/") + `","remind_at":"2026-12-25T09:00:00Z"}`
	reminder = created("owner", "reminders", reminderBody)
	call("owner", http.MethodDelete, project, "", http.StatusNoContent)
	call("owner", http.MethodGet, task, "", http.StatusNotFound)
	call("owner", http.MethodGet, reminder, "", http.StatusNotFound)

}
