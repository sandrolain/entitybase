package main

import (
	"fmt"

	"github.com/sandrolain/entitybase/internal/app"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/spf13/cobra"
)

func secretsRewrapCommand() *cobra.Command {
	var configPath string
	cmd := &cobra.Command{
		Use:   "rewrap",
		Short: "Re-encrypt secret keys with the primary server key",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := config.Load(configPath)
			if err != nil {
				return err
			}
			changed, skipped, err := app.RewrapSecrets(cmd.Context(), c)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Changed %d secret keys; skipped %d client values. Keys may be removed from the key file only when no backup needs them.\n", changed, skipped)
			return err
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "configuration file")
	return cmd
}
