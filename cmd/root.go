// Package cmd is the command line: serve and migrate.
package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/turfaa/apotek-mcp/internal/config"
	"github.com/turfaa/apotek-mcp/internal/roles"
	"github.com/turfaa/apotek-mcp/internal/server"
	"github.com/turfaa/apotek-mcp/internal/store"
	"github.com/turfaa/apotek-mcp/internal/telemetry"
)

func Execute() error {
	var configFiles []string

	root := &cobra.Command{
		Use:           "apotek-mcp",
		Short:         "MCP server of Apotek Aulia Farma, for admins' AI assistants",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringSliceVarP(&configFiles, "config", "c", nil, "config files, later ones override earlier ones")

	load := func() (config.Config, error) { return config.Load(configFiles) }

	root.AddCommand(&cobra.Command{
		Use:   "serve",
		Short: "Serve the public (MCP, OAuth) and internal (dashboard) listeners",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			shutdown, err := telemetry.Setup(ctx, "serve", true)
			if err != nil {
				return fmt.Errorf("set up telemetry: %w", err)
			}
			defer shutdown(context.WithoutCancel(ctx))

			cfg, err := load()
			if err != nil {
				return err
			}
			if err := cfg.ValidateServe(); err != nil {
				return fmt.Errorf("invalid config: %w", err)
			}

			st, err := store.Open(ctx, cfg.DatabaseURL)
			if err != nil {
				return err
			}
			defer st.Close()

			h, err := server.New(cfg, st, roles.NewClient(cfg.VmedisProxyURL), nil)
			if err != nil {
				return err
			}
			return server.Run(ctx, cfg, st, h)
		},
	})

	migrateCmd := &cobra.Command{Use: "migrate", Short: "Apply or roll back database migrations"}
	migrateCmd.AddCommand(
		&cobra.Command{
			Use:   "up",
			Short: "Apply all pending migrations",
			RunE: func(*cobra.Command, []string) error {
				cfg, err := load()
				if err != nil {
					return err
				}
				return store.Migrate(cfg.DatabaseURL, 0)
			},
		},
		&cobra.Command{
			Use:   "down",
			Short: "Roll back the last migration",
			RunE: func(*cobra.Command, []string) error {
				cfg, err := load()
				if err != nil {
					return err
				}
				return store.Migrate(cfg.DatabaseURL, -1)
			},
		},
	)
	root.AddCommand(migrateCmd)

	return root.Execute()
}
