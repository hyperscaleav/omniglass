package storage_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Rows that ended before the upgrade wrote nothing down as lost. The one-time
// backfill (#4548) writes it, and the next sweep runs the rules.

const endedRowsBackfill = "20261231231000" // endedRowsFile

// upgrade runs the backfill over the database as it stands.
func (r *endRowRig) upgrade(t *testing.T) {
	t.Helper()
	r.must(t, migrate.RollbackBelow(r.dsn, endedRowsBackfill))
	r.must(t, migrate.Run(r.dsn))
}

// endedBefore ends a row of one endpoint as the server before the upgrade did:
// the row, and nothing else.
func (r *endRowRig) endedBefore(t *testing.T, endpoint, row string) {
	t.Helper()
	_, err := r.conn.Exec(r.ctx, `update table_instance ti set ended_at = now(), end_reason = 'operator' from endpoint e
		where e.id = ti.endpoint_id and e.component = $1::uuid and e.name = $2 and ti.instance = $3`, r.comp, endpoint, row)
	r.must(t, err)
}

// written is what is written down as lost, each with the transaction that did.
func (r *endRowRig) written(t *testing.T) (out string) {
	t.Helper()
	r.must(t, r.conn.QueryRow(r.ctx, `select coalesce(string_agg(instance || ' ' || xmin::text, ', ' order by type_id, instance), '') from value_lost`).Scan(&out))
	return out
}

func (r *endRowRig) sweep(t *testing.T) {
	t.Helper()
	_, err := r.gw.EndTableInstances(r.ctx, time.Now())
	r.must(t, err)
	r.settle(t)
}

func TestARowThatEndedBeforeTheUpgradeClosesItsAlarm(t *testing.T) {
	t.Parallel()
	eachReader(t, rowReaders[1:], func(t *testing.T, r *endRowRig, reader string) {
		r.reads(t, reader, "f2")
		r.ports(t, map[string]bool{"f1": false, "f2": true})
		r.endedBefore(t, "http", "f2")
		r.sweep(t)
		r.alarms(t, "before the upgrade", 1)
		r.upgrade(t)
		first := r.written(t)
		// Two types of one row: the metric and the property.
		var rows int
		r.must(t, r.conn.QueryRow(r.ctx, `select count(*) from value_lost where instance = 'f2' and lost_at = 'infinity'`).Scan(&rows))
		if rows != 2 {
			t.Errorf("%d losses written, want 2: %s", rows, first)
		}
		r.upgrade(t)
		if again := r.written(t); again != first {
			t.Errorf("a second run changed what is written down: %q then %q", first, again)
		}
		r.sweep(t)
		r.alarms(t, "upgraded and swept", 0)
	})
}

// A row that ended on one endpoint is not lost while a row of another table
// still lists it.
func TestTheUpgradeLeavesARowAnotherEndpointLists(t *testing.T) {
	t.Parallel()
	o := newOutletRig(t, "fan-speed")
	o.calcRule(t, rules.OwnerComponent, "fan-speed", "1", `max(n) > 1000 ? 1.0 : 0.0`)
	o.eventRule(t, "trouble", `value > 0`)
	o.ports(t, map[string]bool{"1": false})
	o.outlet(t, "fan-speed")
	o.endedBefore(t, "http", "1")
	o.upgrade(t)
	var speed int
	o.must(t, o.conn.QueryRow(o.ctx, `select count(*) from value_lost v join metric_type k on k.id = v.metric_type_id where k.name = 'fan-speed'`).Scan(&speed))
	if speed != 0 {
		t.Errorf("fan-speed written down as lost %d times while the outlet lists it", speed)
	}
	o.sweep(t)
	o.alarms(t, "upgraded", 1)
}

// A big install has many components waiting at once: the sweep takes them a
// batch at a time, each in its own transaction.
func TestTheSweepTakesWaitingComponentsInBatches(t *testing.T) {
	t.Parallel()
	r := newEndRowRig(t, rowLanes[0])
	components := 2*storage.ExportEndedRerunBatch + 1
	_, err := r.conn.Exec(r.ctx, fmt.Sprintf(`with c as (insert into component (name, product_id)
			select 'waiting-' || n, c.product_id from component c, generate_series(1, %d) n where c.id = '%s' returning id)
		insert into value_lost (component_id, metric_type_id, instance, said_at)
		select c.id, k.id, 'x', now() from c, metric_type k where k.name = 'fan-speed'`, components, r.comp))
	r.must(t, err)
	_, err = r.gw.EndTableInstances(r.ctx, time.Now())
	r.must(t, err)
	var waiting, transactions int
	r.must(t, r.conn.QueryRow(r.ctx, `select count(*) filter (where lost_at = 'infinity'), count(distinct xmin::text) from value_lost`).Scan(&waiting, &transactions))
	if waiting != 0 || transactions != 3 {
		t.Errorf("%d still waiting after %d transactions, want 0 after 3", waiting, transactions)
	}
}
