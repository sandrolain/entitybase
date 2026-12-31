package api_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEntityMetadataAndRecordPermissions(t *testing.T) {
	f := setup(t, false)
	f.publish(t, definition, 201)
	created := f.create(t, "owner", "draft", 201)
	var record map[string]any
	if err := json.Unmarshal(created.Body.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	id, _ := record["id"].(string)
	if id == "" {
		t.Fatal("create response has no record id")
	}
	permissions := f.req(t, f.data, "owner", "GET", base+"/"+id+"/permissions", "", "", 200)
	var got map[string]map[string]bool
	if err := json.Unmarshal(permissions.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"read": true, "update": true, "delete": true, "reveal": false}
	for operation, value := range want {
		if got["operations"][operation] != value {
			t.Errorf("%s permission=%v, want %v", operation, got["operations"][operation], value)
		}
	}
	updated := f.req(t, f.data, "owner", "PATCH", base+"/"+id, `{"state":"submitted"}`, created.Header().Get("ETag"), 200)
	if updated.Header().Get("ETag") == "" {
		t.Fatal("PATCH response has no ETag")
	}
	permissions = f.req(t, f.data, "owner", "GET", base+"/"+id+"/permissions", "", "", 200)
	if err := json.Unmarshal(permissions.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["operations"]["update"] || got["operations"]["delete"] {
		t.Fatalf("permissions did not evaluate rules on the current record: %s", permissions.Body.String())
	}
	f.req(t, f.data, "owner", "DELETE", base+"/"+id, "", updated.Header().Get("ETag"), 403)
	f.req(t, f.data, "other", "GET", base+"/"+id+"/permissions", "", "", 404)
	metadata := f.req(t, f.data, "owner", "GET", base+"/metadata", "", "", 200)
	if metadata.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("metadata Cache-Control=%q", metadata.Header().Get("Cache-Control"))
	}
	if strings.Contains(metadata.Body.String(), `"rules"`) || strings.Contains(metadata.Body.String(), `"defaults"`) {
		t.Fatal("metadata exposed definition-only fields")
	}
	entities := f.req(t, f.data, "", "GET", "/api/v1/entities", "", "", 200)
	if entities.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("entities Cache-Control=%q", entities.Header().Get("Cache-Control"))
	}
	var list struct {
		Items []any `json:"items"`
	}
	if err := json.Unmarshal(entities.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("anonymous caller saw inaccessible entities: %s", entities.Body.String())
	}
}

func TestMetadataArraysFilesAndPublicRead(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"assets","schema":{"type":"object","properties":{"title":{"type":"string"}}},"files":{"attachment":{"multiple":true,"maxSize":"2MB","types":["image/png","image/jpeg"]}},"rules":{"read":"public"}}`, 201)
	w := f.req(t, f.data, "", "GET", "/api/v1/entities/assets/metadata", "", "", 200)
	var got struct {
		Files []struct {
			Field        string   `json:"field"`
			MaxSize      int64    `json:"max_size"`
			MaxCount     int      `json:"max_count"`
			ContentTypes []string `json:"content_types"`
		} `json:"files"`
		Secrets   []any    `json:"secrets"`
		Relations []any    `json:"relations"`
		Indexes   []any    `json:"indexes"`
		Search    []string `json:"search"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Files == nil || got.Secrets == nil || got.Relations == nil || got.Indexes == nil || got.Search == nil {
		t.Fatalf("metadata arrays must be non-null: %s", w.Body.String())
	}
	if len(got.Files) != 1 || got.Files[0].MaxSize != 2<<20 || got.Files[0].MaxCount != 0 || strings.Join(got.Files[0].ContentTypes, ",") != "image/png,image/jpeg" {
		t.Fatalf("file limits missing or malformed: %s", w.Body.String())
	}
	list := f.req(t, f.data, "", "GET", "/api/v1/entities", "", "", 200)
	if !strings.Contains(list.Body.String(), `"name":"assets"`) || !strings.Contains(list.Body.String(), `"label":"assets"`) {
		t.Fatalf("public entity without display label should use its name: %s", list.Body.String())
	}
}

func TestMetadataDeniedAndHiddenRecordPermissions(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"private","schema":{"type":"object","properties":{"owner":{"type":"string"},"state":{"type":"string"}}},"defaults":{"owner":"$auth.sub"},"rules":{"read":"owner = $auth.sub"}}`, 201)
	denied := f.req(t, f.data, "", "GET", "/api/v1/entities/private/metadata", "", "", 401)
	if strings.Count(denied.Body.String(), `"status":401`) != 1 {
		t.Fatalf("denial should write one problem response: %s", denied.Body.String())
	}
}
