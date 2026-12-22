package storage_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// componentAddingDropVersion is the migration that drops component.adding_since
// (#3881). Saving a component makes it real: there is no hidden "being added"
// state any more.
const componentAddingDropVersion = "20261222131513"

// TestComponentAddingMarkDrops is the round trip for #3881. Below the drop, a
// component can still carry the old "being added" mark (#3546). Migrating
// forward drops the column, and the marked row stays as a normal component the
// list shows. Running the drop a second time changes nothing.
func TestComponentAddingMarkDrops(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "half-made"}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	conn := connectDSN(t, dsn)

	for run := 1; run <= 2; run++ {
		if err := migrate.RollbackBelow(dsn, componentAddingDropVersion); err != nil {
			t.Fatalf("run %d: roll back below the drop: %v", run, err)
		}
		if !addingColumn(t, conn) {
			t.Fatalf("run %d: below the drop, component has no adding_since column", run)
		}
		mustExec(t, conn, `update component set adding_since = now() - interval '1 hour' where name = 'half-made'`)
		if err := migrate.Run(dsn); err != nil {
			t.Fatalf("run %d: migrate forward over a marked row: %v", run, err)
		}
		if addingColumn(t, conn) {
			t.Errorf("run %d: component.adding_since is still there after the drop", run)
		}
		cs, err := gw.ListComponents(ctx, all)
		if err != nil {
			t.Fatalf("run %d: list: %v", run, err)
		}
		found := false
		for _, c := range cs {
			found = found || c.Name == "half-made"
		}
		if !found {
			t.Errorf("run %d: the once-marked component is not listed after the drop, want a normal component", run)
		}
	}
}

// addingColumn reads whether component.adding_since exists.
func addingColumn(t *testing.T, conn *pgx.Conn) bool {
	t.Helper()
	return count(t, conn, `select count(*) from information_schema.columns where table_name = 'component' and column_name = 'adding_since'`) == 1
}
