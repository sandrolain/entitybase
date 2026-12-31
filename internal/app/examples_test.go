package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/ruletest"
	"github.com/sandrolain/entitybase/internal/secrets"
)

const repositoryRoot = "../.."

func readDefinitions(t *testing.T, pattern string) []json.RawMessage {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(repositoryRoot, pattern))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no definitions match %s", pattern)
	}
	definitions := make([]json.RawMessage, 0, len(files))
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		definitions = append(definitions, raw)
	}
	return definitions
}

// publish applies the definitions together on a new server, as the CLI does,
// then checks the backup of the result.
func publish(t *testing.T, definitions []json.RawMessage) {
	t.Helper()
	t.Setenv("ENTITYBASE_WEBHOOK_SECRET", "test-secret")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	admin := make(chan net.Addr, 1)
	done := make(chan error, 1)
	c := testConfig(t)
	c.Secrets.KeyFile = filepath.Join(t.TempDir(), "secrets.keys")
	writeKeys(t, c.Secrets.KeyFile, secrets.GenerateKey())
	go func() {
		done <- run(ctx, c, "test", func(_, a net.Addr) { admin <- a })
	}()
	var addr net.Addr
	select {
	case addr = <-admin:
	case err := <-done:
		t.Fatal(err)
	}
	body, err := json.Marshal(definitions)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Post("http://"+addr.String()+"/_admin/v1/apply", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := io.ReadAll(res.Body)
	if closeErr := res.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode >= 300 {
		t.Errorf("apply = %d: %s", res.StatusCode, answer)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not complete")
	}
	// Every definition must leave a database that can be saved and restored.
	backup := filepath.Join(t.TempDir(), "backup.db")
	if err := Backup(context.Background(), c, backup); err != nil {
		t.Fatal(err)
	}
	if err := Restore(context.Background(), c, backup); err != nil {
		t.Fatal(err)
	}
}

func TestBundledDefinitions(t *testing.T) {
	directories, err := filepath.Glob(filepath.Join(repositoryRoot, "examples", "*", "entities"))
	if err != nil {
		t.Fatal(err)
	}
	if len(directories) == 0 {
		t.Fatal("no examples found")
	}
	patterns := []string{"deploy/compose/entities/*.json", "deploy/compose/spa/note.json"}
	for _, directory := range directories {
		relative, err := filepath.Rel(repositoryRoot, directory)
		if err != nil {
			t.Fatal(err)
		}
		patterns = append(patterns, filepath.Join(relative, "*.json"))
	}
	for _, pattern := range patterns {
		t.Run(pattern, func(t *testing.T) { publish(t, readDefinitions(t, pattern)) })
	}
}

// The rule tests of this example must also pass when tenants are configured.
func TestMultiTenantExampleRules(t *testing.T) {
	for _, raw := range readDefinitions(t, "examples/multi-tenant/entities/*.json") {
		entity, err := registry.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		failures, err := ruletest.Run(context.Background(), entity, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(failures) > 0 {
			t.Errorf("%s: %+v", entity.Name, failures)
		}
	}
}

func TestDocumentedDefinitions(t *testing.T) {
	block := regexp.MustCompile("(?s)```json\n(\\{\n  \"name\": .*?\n\\})\n```")
	found := 0
	for _, file := range []string{"README.md", "docs/getting-started.md", "docs/definitions.md"} {
		raw, err := os.ReadFile(filepath.Join(repositoryRoot, file))
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range block.FindAllSubmatch(raw, -1) {
			found++
			t.Run(file, func(t *testing.T) { publish(t, []json.RawMessage{match[1]}) })
		}
	}
	if found < 2 {
		t.Fatalf("found %d complete definitions, want at least 2", found)
	}
}
