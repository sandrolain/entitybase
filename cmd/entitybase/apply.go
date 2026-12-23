package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sandrolain/entitybase/internal/config"
	"github.com/spf13/cobra"
)

func applyCommand() *cobra.Command {
	var path, server, token string
	var force bool
	cmd := &cobra.Command{Use: "apply", Short: "Apply entity definitions", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) (runErr error) {
		if !cmd.Flags().Changed("token") {
			token = os.Getenv("ENTITYBASE_TOKEN")
		}
		defer func() {
			if runErr != nil && token != "" && strings.Contains(runErr.Error(), token) {
				runErr = errors.New(strings.ReplaceAll(runErr.Error(), token, "[redacted]"))
			}
		}()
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
		if token != "" {
			if req.URL.Scheme != "https" && (req.URL.Scheme != "http" || !config.IsLoopbackHost(req.URL.Hostname())) {
				return fmt.Errorf("bearer token requires HTTPS except on loopback")
			}
			req.Header.Set("Authorization", "Bearer "+token)
			client.CheckRedirect = func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return err
		}
		if token != "" {
			data = []byte(strings.ReplaceAll(string(data), token, "[redacted]"))
		}
		if resp.StatusCode >= 300 {
			return fmt.Errorf("apply failed (%d %s): %s", resp.StatusCode, http.StatusText(resp.StatusCode), strings.TrimSpace(string(data)))
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), string(data))
		return err
	}}
	cmd.Flags().StringVarP(&path, "file", "f", "", "definition file or directory")
	cmd.Flags().StringVar(&server, "server", "http://127.0.0.1:8081", "admin server")
	cmd.Flags().StringVar(&token, "token", "", "Bearer token (defaults to ENTITYBASE_TOKEN)")
	cmd.Flags().BoolVar(&force, "force", false, "mark incompatible records")
	_ = cmd.MarkFlagRequired("file")
	return cmd
}
