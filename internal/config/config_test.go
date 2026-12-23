package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsAndOverrides(t *testing.T) {
	for _, key := range []string{"DATA_ADDRESS", "ADMIN_ADDRESS", "DATA_DIR", "READ_POOL_SIZE", "SYNCHRONOUS"} {
		t.Setenv("ENTITYBASE_"+key, "")
	}
	// Empty environment values are explicit overrides; clear them before checking defaults.
	for _, key := range []string{"DATA_ADDRESS", "ADMIN_ADDRESS", "DATA_DIR", "READ_POOL_SIZE", "SYNCHRONOUS"} {
		_ = os.Unsetenv("ENTITYBASE_" + key)
	}
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.DataAddress != "127.0.0.1:8080" || c.ReadPoolSize != 4 {
		t.Fatalf("unexpected defaults: %#v", c)
	}
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err = os.WriteFile(p, []byte("data_dir: ./custom\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENTITYBASE_DATA_DIR", "./env")
	c, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "./env" {
		t.Fatalf("override not applied: %q", c.DataDir)
	}
}
func TestLoadRejectsUnknownAndInvalid(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(p, []byte("unknown: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("expected unknown field error")
	}
	c := Defaults()
	c.Synchronous = "OFF"
	if c.Validate() == nil {
		t.Fatal("expected validation error")
	}
}
