package cli

import (
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/spf13/cobra"
)

func newMigrateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "migrate",
		Short: "Apply embedded database migrations (dbmate)",
		Long: "Applies every embedded migration the database has not run. It is the only command that changes " +
			"the schema: `server`, `bootstrap`, `token`, `set-password` and `seed-dev` refuse a database that " +
			"is behind. Run it on a new database, and on every upgrade with the server stopped. Migrations only " +
			"move forward, so a database a newer release migrated is refused, naming its newest migration and the newest " +
			"this binary knows: run that release or a later one. With no database configured it works on the one " +
			"omniglass keeps itself, and refuses while the server is running.",
		RunE: func(cmd *cobra.Command, _ []string) (err error) {
			c := cfg()
			db, err := openDatabase(cmd.Context(), &c, "migrate", commandLogger())
			if err != nil {
				return err
			}
			defer closeDatabase(db, &err)
			if err := migrate.Run(c.DSN); err != nil {
				return err
			}
			cmd.Println("migrations applied")
			return nil
		},
	}
}
