package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func recordsCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "records", Short: "Import and export records", Args: cobra.NoArgs}
	cmd.AddCommand(recordsExportCommand())
	cmd.AddCommand(recordsImportCommand())
	return cmd
}

type recordsFlags struct {
	server     string
	output     string
	connection connectionFlags
}

func bindRecordsFlags(cmd *cobra.Command, f *recordsFlags) {
	cmd.Flags().StringVar(&f.server, "server", "http://127.0.0.1:8080", "server URL")
	cmd.Flags().StringVar(&f.output, "output", "", "output file")
	bindConnectionFlags(cmd, &f.connection)
	_ = cmd.MarkFlagRequired("output")
}

func (f recordsFlags) client(cmd *cobra.Command) (*recordsAPIClient, error) {
	token, err := f.connection.tokenSource(cmd)
	if err != nil {
		return nil, err
	}
	return newRecordsAPIClient(f.server, token, secretTransport)
}

func validateRecordExportArgs(output string, entities []string) error {
	if output == "-" {
		return errors.New("--output must be a file; stdout is not supported")
	}
	seen := make(map[string]bool, len(entities))
	for _, entity := range entities {
		if seen[entity] {
			return fmt.Errorf("repeated entity %q", entity)
		}
		seen[entity] = true
	}
	if _, err := os.Lstat(output); err == nil {
		return fmt.Errorf("output file already exists: %s", output)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check output file: %w", err)
	}
	return nil
}
