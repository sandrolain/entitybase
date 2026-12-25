package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDatabaseCommandProcess(t *testing.T) {
	if os.Getenv("ENTITYBASE_TEST_COMMAND") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			cmd := root()
			cmd.SetArgs(os.Args[i+1:])
			if err := cmd.Execute(); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	t.Fatal("missing command")
}

func TestDatabaseCommandsWithRunningServer(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	config := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(config, []byte(fmt.Sprintf("data_dir: %q\ndata_address: '127.0.0.1:0'\nadmin_address: '127.0.0.1:0'\nauth:\n  disabled: true\n", dataDir)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	process := func(args ...string) *exec.Cmd {
		argv := append([]string{"-test.run=^TestDatabaseCommandProcess$", "--"}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], append(argv, "--config", config)...)
		cmd.Env = append(os.Environ(), "ENTITYBASE_TEST_COMMAND=1")
		return cmd
	}
	server := process("serve")
	log, err := server.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if server.ProcessState == nil {
			_ = server.Process.Kill()
			_ = server.Wait()
		}
	})
	ready := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(log)
		var output strings.Builder
		for scanner.Scan() {
			line := scanner.Text()
			if strings.Contains(line, "listening") {
				ready <- nil
				return
			}
			fmt.Fprintln(&output, line)
		}
		ready <- fmt.Errorf("server exited before listening: %s (%v)", output.String(), scanner.Err())
	}()
	select {
	case err := <-ready:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	run := func(want string, args ...string) {
		t.Helper()
		out, err := process(args...).CombinedOutput()
		if want == "" && err != nil || want != "" && (err == nil || !bytes.Contains(out, []byte(want))) {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run("locked by another entitybase process", "serve")
	backup := filepath.Join(dir, "backup ' ? #.db")
	run("", "backup", backup)
	if _, err := os.Stat(backup + ".files"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty backup created files directory: %v", err)
	}
	run("already exists", "backup", backup)
	occupied := filepath.Join(dir, "occupied.db")
	if err := os.Mkdir(occupied+".files", 0700); err != nil {
		t.Fatal(err)
	}
	run("already exists", "backup", occupied)
	run("locked by another entitybase process", "restore", backup)
	if err := server.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := server.Wait(); !errors.As(err, &exit) {
		t.Fatalf("expected killed process, got %v", err)
	}
	if info, err := os.Stat(dataDir); err != nil || !info.IsDir() {
		t.Fatalf("data directory after server exit: %v", err)
	}
	run("", "restore", backup)
	if _, err := os.Stat(filepath.Join(dataDir, "entitybase.db.bak")); err != nil {
		t.Fatal(err)
	}
}
