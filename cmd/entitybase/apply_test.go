package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestApply(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"z", "a"} {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(`{"name":"`+name+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/_admin/v1/apply" || r.URL.Query().Get("force") != "true" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		var defs []struct{ Name string }
		if err := json.NewDecoder(r.Body).Decode(&defs); err != nil || len(defs) != 2 || defs[0].Name != "a" || defs[1].Name != "z" {
			t.Errorf("unexpected definitions: %+v %v", defs, err)
		}
		w.WriteHeader(409)
	}))
	defer server.Close()
	cmd := root()
	cmd.SetArgs([]string{"apply", "-f", dir, "--server", server.URL, "--force"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error")
	}
}
