package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func applyCommand() *cobra.Command {
	var path, server string
	var force bool
	cmd := &cobra.Command{Use: "apply", Short: "Apply entity definitions", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		files := []string{path}
		if info.IsDir() {
			files, err = filepath.Glob(filepath.Join(path, "*.json"))
			if err != nil {
				return err
			}
		}
		if len(files) == 0 {
			return fmt.Errorf("no JSON definitions found")
		}
		defs := make([]json.RawMessage, 0, len(files))
		for _, file := range files {
			raw, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			defs = append(defs, raw)
		}
		body, err := json.Marshal(defs)
		if err != nil {
			return err
		}
		url := strings.TrimRight(server, "/") + "/_admin/v1/apply"
		if force {
			url += "?force=true"
		}
		req, err := http.NewRequestWithContext(cmd.Context(), http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		client := http.Client{Timeout: 30 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return err
		}
		if resp.StatusCode >= 300 {
			return fmt.Errorf("apply failed (%s): %s", resp.Status, strings.TrimSpace(string(data)))
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), string(data))
		return err
	}}
	cmd.Flags().StringVarP(&path, "file", "f", "", "definition file or directory")
	cmd.Flags().StringVar(&server, "server", "http://127.0.0.1:8081", "admin server")
	cmd.Flags().BoolVar(&force, "force", false, "mark incompatible records")
	_ = cmd.MarkFlagRequired("file")
	return cmd
}
