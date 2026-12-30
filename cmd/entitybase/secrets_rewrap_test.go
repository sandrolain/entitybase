package main

import (
	"testing"
)

func TestSecretsRewrapCommand(t *testing.T) {
	cmd := secretsRewrapCommand()
	if cmd.Use != "rewrap" {
		t.Fatalf("Use = %q", cmd.Use)
	}
	if err := cmd.Args(cmd, []string{"extra"}); err == nil {
		t.Fatal("command accepted a positional argument")
	}
	if cmd.Flags().Lookup("config") == nil {
		t.Fatal("missing --config flag")
	}
}
