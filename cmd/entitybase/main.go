// Command entitybase runs the entitybase server.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/sandrolain/entitybase/internal/app"
	"github.com/sandrolain/entitybase/internal/config"
)

var version = "dev"

func main() {
	if err := root().Execute(); err != nil {
		os.Exit(1)
	}
}

func root() *cobra.Command {
	cmd := &cobra.Command{Use: "entitybase", SilenceUsage: true}

	var configPath string
	serve := &cobra.Command{
		Use:   "serve",
		Short: "Start the server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := config.Load(configPath)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return app.Run(ctx, c, version)
		},
	}
	serve.Flags().StringVar(&configPath, "config", "", "configuration file")

	var mcpConfig string
	mcpCommand := &cobra.Command{
		Use:   "mcp",
		Short: "Serve MCP on standard input and output",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := config.Load(mcpConfig)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return app.MCPStdio(ctx, c, version)
		},
	}
	mcpCommand.Flags().StringVar(&mcpConfig, "config", "", "configuration file")

	cmd.AddCommand(applyCommand(), secretsCommand(), recordsCommand(), serve, mcpCommand,
		databaseCommand("backup", "Back up the database", app.Backup),
		databaseCommand("restore", "Restore the database", app.Restore), &cobra.Command{
			Use:   "version",
			Short: "Print the version",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), version)
				return err
			},
		})
	cmd.SetContext(context.Background())
	return cmd
}

func databaseCommand(name, short string, run func(context.Context, config.Config, string) error) *cobra.Command {
	var configPath string
	cmd := &cobra.Command{
		Use:   name + " <file>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := config.Load(configPath)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return run(ctx, c, args[0])
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "configuration file")
	return cmd
}
