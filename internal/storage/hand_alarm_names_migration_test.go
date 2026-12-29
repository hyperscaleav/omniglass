package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// An operator's own alarm-raised and alarm-cleared types, and a rule at each
// tier that writes them, come through the upgrade that reserves the names
// (#4196): the rules write the platform's own pair and go on raising alarms, and
// what they wrote before keeps its type. The server then boots over it.
func TestRulesOnTheHandAlarmNamesKeepFiringAfterTheUpgrade(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if err := migrate.RollbackBelow(dsn, "20261228210000"); err != nil {
		t.Fatal(err)
	}
	conn := connectDSN(t, dsn)
	// The older server's catalog: no such names of the platform's, the operator's own two.
	mustExec(t, conn, `delete from event_type where name in ('alarm-raised', 'alarm-cleared')`)
	mustExec(t, conn, `insert into event_type (name, namespace) values ('alarm-raised', 'local'), ('alarm-cleared', 'local')`)
	for _, table := range []string{"component_event_rule", "system_event_rule"} {
		mustExec(t, conn, `update `+table+` set fire_event_type_id = (select id from event_type where name = 'alarm-raised'),
			clear_event_type_id = (select id from event_type where name = 'alarm-cleared')`)
	}
	mustExec(t, conn, `insert into component (name, product_id) select 'c', id from product limit 1`)
	mustExec(t, conn, `insert into event (owner_kind, component_id, event_type_id, instance, origin, message, provenance, source)
		select 'component', c.id, t.id, '', 'derived', 'before', 'observed', 'rule' from component c, event_type t where t.name = 'alarm-raised'`)

	if err := migrate.Run(dsn); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"component_event_rule", "system_event_rule"} {
		if n := count(t, conn, `select count(*) from `+table+` r join event_type f on f.id = r.fire_event_type_id join event_type c on c.id = r.clear_event_type_id
			where (f.namespace, f.name, c.namespace, c.name) is distinct from ('builtin', 'rule-fired', 'builtin', 'rule-cleared')`); n != 0 {
			t.Errorf("%d rows of %s still write the reserved names", n, table)
		}
	}
	if got := scalar(t, conn, `select t.namespace || ':' || t.name from event e join event_type t on t.id = e.event_type_id where e.message = 'before'`); got != "local:alarm-raised" {
		t.Errorf("an event from before reads as %s, want its own type", got)
	}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("the server does not boot over an operator's type of a reserved name: %v", err)
	}
	if n := count(t, conn, `select count(*) from event_type where name = 'alarm-raised'`); n != 2 {
		t.Errorf("%d alarm-raised types, want the operator's and the platform's", n)
	}
}
