package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/spf13/cobra"
)

func newResetBusCACmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "reset-bus-ca",
		Short: "Replace the certificate authority outposts trust, so every outpost must be enrolled again (direct DB)",
		Long: "Makes a new certificate authority (CA) for the connection between the server and its outposts. " +
			"Use it when the encryption key is lost, or when someone may have the old CA's private key. " +
			"Run it with the encryption key the servers will start with. It ends every outpost's token: " +
			"restart every server afterwards, then enroll every outpost again.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !yes {
				return fmt.Errorf("every outpost stops connecting until it is enrolled again; run it with --yes to go ahead")
			}
			if err := runResetBusCA(cmd.Context()); err != nil {
				return err
			}
			cmd.Println("The bus has a new CA. Restart every server, then enroll every outpost again.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "go ahead: every outpost must be enrolled again")
	return cmd
}

func runResetBusCA(ctx context.Context) error {
	c := cfg()
	if err := migrate.Check(c.DSN); err != nil {
		return err
	}
	kek, _, err := secret.LoadExistingKEK(config.Get, c.DataDir, func(msg string) { fmt.Fprintln(os.Stderr, "warning: "+msg) })
	if err != nil {
		return err
	}
	gw, err := storage.NewPG(ctx, c.DSN, storage.WithSecretProvider(secret.NewStaticProvider(kek)))
	if err != nil {
		return err
	}
	defer gw.Close()
	_, err = gw.ResetBusCA(ctx)
	return err
}
