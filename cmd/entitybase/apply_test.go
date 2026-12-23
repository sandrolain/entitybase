package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApply(t *testing.T) {
	t.Setenv("ENTITYBASE_TOKEN", "")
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

func TestApplyToken(t *testing.T) {
	file := filepath.Join(t.TempDir(), "entity.json")
	if err := os.WriteFile(file, []byte(`{"name":"test"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, env, flag, want string
	}{
		{"env", "env-secret", "", "env-secret"},
		{"flag", "env-secret", "flag-secret", "flag-secret"},
		{"none", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENTITYBASE_TOKEN", tc.env)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				want := tc.want
				if want != "" {
					want = "Bearer " + want
				}
				if r.Header.Get("Authorization") != want {
					t.Error("unexpected authorization header")
				}
				_, _ = w.Write([]byte(tc.want))
			}))
			defer server.Close()
			cmd := root()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			args := []string{"apply", "-f", file, "--server", server.URL}
			if tc.flag != "" {
				args = append(args, "--token", tc.flag)
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && strings.Contains(out.String(), tc.want) {
				t.Fatal("token leaked")
			}
		})
	}
	t.Setenv("ENTITYBASE_TOKEN", "env-secret")
	var out bytes.Buffer
	cmd := root()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"apply", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "env-secret") {
		t.Fatal("token leaked in help")
	}
	cmd = root()
	cmd.SetArgs([]string{"apply", "-f", file, "--server", "http://example.com"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "requires HTTPS") {
		t.Fatal("expected insecure server rejection")
	}
}
