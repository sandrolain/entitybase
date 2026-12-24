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

func TestProjectTrashCascadeRestoreAndSyncConverges(t *testing.T) {
	f := setup(t, false)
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
	body, err := json.Marshal(defs)
	if err != nil {
		t.Fatal(err)
	}
	f.req(t, f.admin, "admin", "POST", "/_admin/v1/apply", string(body), "", http.StatusOK)

	create := func(user, entity, input string) (string, map[string]any) {
		t.Helper()
		w := f.req(t, f.data, user, "POST", "/api/v1/entities/"+entity, input, "", http.StatusCreated)
		var envelope struct {
			ID   string         `json:"id"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return w.Header().Get("Location"), envelope.Data
	}
	project, _ := create("owner", "projects", `{"name":"Trash example","members":["bob"],"status":"active"}`)
	projectID := strings.TrimPrefix(project, "/api/v1/entities/projects/")
	task, _ := create("other", "tasks", `{"project_id":"`+projectID+`","title":"Review","status":"todo"}`)
	taskID := strings.TrimPrefix(task, "/api/v1/entities/tasks/")
	reminder, _ := create("owner", "reminders", `{"task_id":"`+taskID+`","remind_at":"2026-12-25T09:00:00Z"}`)

	// Keep a client snapshot and cursors for all three entities.
	type change struct {
		Op     string         `json:"op"`
		Key    string         `json:"key"`
		Record map[string]any `json:"record"`
	}
	type page struct {
		Changes []change `json:"changes"`
		Cursor  string   `json:"cursor"`
	}
	local := map[string]map[string]change{"projects": {}, "tasks": {}, "reminders": {}}
	cursors := map[string]string{}
	fetch := func(entity, since string) page {
		t.Helper()
		path := "/api/v1/entities/" + entity + "/changes"
		if since != "" {
			path += "?since=" + since
		}
		w := f.req(t, f.data, "owner", "GET", path, "", "", http.StatusOK)
		var p page
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	apply := func(entity string, p page) {
		t.Helper()
		for _, c := range p.Changes {
			if c.Op == "remove" {
				delete(local[entity], c.Key)
			} else {
				local[entity][c.Key] = c
			}
		}
	}
	for _, entity := range []string{"projects", "tasks", "reminders"} {
		p := fetch(entity, "")
		apply(entity, p)
		cursors[entity] = p.Cursor
	}
	for entity, id := range map[string]string{"projects": projectID, "tasks": taskID, "reminders": strings.TrimPrefix(reminder, "/api/v1/entities/reminders/")} {
		found := false
		for _, item := range local[entity] {
			found = found || item.Record["id"] == id
		}
		if !found {
			t.Fatalf("initial sync missing %s %s", entity, id)
		}
	}

	f.req(t, f.data, "owner", "DELETE", project, "", "", http.StatusNoContent)
	for _, entity := range []string{"projects", "tasks", "reminders"} {
		p := fetch(entity, cursors[entity])
		apply(entity, p)
		cursors[entity] = p.Cursor
		if len(local[entity]) != 0 {
			t.Fatalf("%s client retained records after cascade: %v", entity, local[entity])
		}
	}

	// The deleted project ID is reserved while in the trash.
	f.req(t, f.data, "owner", "PUT", project, `{"name":"reuse","members":[],"status":"active"}`, "", http.StatusConflict)
	trash := f.req(t, f.data, "owner", "GET", "/api/v1/entities/projects/trash", "", "", http.StatusOK)
	var listed struct {
		Items []struct {
			ID       string `json:"id"`
			RecordID string `json:"record_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(trash.Body.Bytes(), &listed); err != nil || len(listed.Items) != 1 || listed.Items[0].RecordID != projectID {
		t.Fatalf("project trash: %s (%v)", trash.Body, err)
	}
	f.req(t, f.data, "owner", "POST", "/api/v1/entities/projects/trash/"+listed.Items[0].ID+"/restore", "", "", http.StatusOK)

	for _, entity := range []string{"projects", "tasks", "reminders"} {
		p := fetch(entity, cursors[entity])
		apply(entity, p)
		cursors[entity] = p.Cursor
		if len(local[entity]) != 1 {
			t.Fatalf("%s client did not converge after restore: %v", entity, local[entity])
		}
		for _, c := range p.Changes {
			if c.Op != "upsert" {
				t.Fatalf("restored %s change = %q, want upsert", entity, c.Op)
			}
		}
	}
	// Restored relation IDs are unchanged and each record resolves normally.
	var restoredTask, restoredReminder map[string]any
	for _, c := range local["tasks"] {
		restoredTask = c.Record
	}
	for _, c := range local["reminders"] {
		restoredReminder = c.Record
	}
	taskData, _ := restoredTask["data"].(map[string]any)
	reminderData, _ := restoredReminder["data"].(map[string]any)
	if restoredTask["id"] != taskID || taskData["project_id"] != projectID || reminderData["task_id"] != taskID {
		t.Fatalf("restored references changed: task=%v reminder=%v", restoredTask, restoredReminder)
	}
	f.req(t, f.data, "owner", "GET", project, "", "", http.StatusOK)
	f.req(t, f.data, "owner", "GET", task, "", "", http.StatusOK)
	f.req(t, f.data, "owner", "GET", reminder, "", "", http.StatusOK)
}
