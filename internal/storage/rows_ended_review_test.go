package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A row's end marks the systems whose own rules read what it lost, and no
// system because another one's rule does.
func TestAnEndedRowMarksNoSystemForAnotherSystemsRule(t *testing.T) {
	t.Parallel()
	r := newEndRowRig(t, rowLanes[0])
	// The component's system reads something the table does not give.
	r.systemRule(t, `slot.seat["participant-count"] > 10`)
	_, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "other"}, all, all, all)
	r.must(t, err)
	_, err = r.gw.SetSystemSlot(r.ctx, "", "system", "other", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
	r.must(t, err)
	fire := `slot.seat["fan-speed"] > 10`
	_, err = r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{Name: "other-fans", FireCriteria: &fire,
		Severity: ptrStr("high"), FireEventType: ptrStr("rule-fired"), Message: ptrStr("Fans"), BindSystem: "other",
		ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}, all)
	r.must(t, err)
	r.ports(t, map[string]bool{"f1": false, "f2": true})
	_, err = r.gw.EndInstance(r.ctx, "", "rack-t", "f2", nil, all, all)
	r.must(t, err)
	var n int
	r.must(t, r.conn.QueryRow(r.ctx, `select count(*) from system_event_rule_due`).Scan(&n))
	if n != 0 {
		t.Errorf("%d systems marked, want none", n)
	}
}

// A value a sender gave at the same name still stands when the row ends, behind
// a long history of the ended one: nothing is lost.
func TestARowASenderStillGivesLosesNothing(t *testing.T) {
	t.Parallel()
	r := newEndRowRig(t, rowLanes[1])
	r.ports(t, map[string]bool{"f1": false, "f2": true})
	_, err := r.conn.Exec(r.ctx, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		select p.ts + n * interval '1 millisecond', p.owner_kind, p.component_id, p.property_type_id, p.instance, p.value, p.provenance,
			case when n = 0 then 'sender' else p.source end
		from property p, generate_series(0, 50) n where p.instance = 'f2'`)
	r.must(t, err)
	// The sender spoke first: every row of the ended endpoint is newer.
	_, err = r.gw.EndInstance(r.ctx, "", "rack-t", "f2", nil, all, all)
	r.must(t, err)
	var lost int
	r.must(t, r.conn.QueryRow(r.ctx, `select count(*) from value_lost v join property_type k on k.id = v.property_type_id where k.name = 'power-state'`).Scan(&lost))
	if lost != 0 {
		t.Errorf("%d losses of power-state, want none", lost)
	}
}

// A second row of the component ends between the sweep's read of what was lost
// and its stamping of it: the rules of what that one lost run too.
func TestALossStampedAfterTheSweepReadIsRerun(t *testing.T) {
	t.Parallel()
	r := newEndRowRig(t, rowLanes[0])
	r.calcRule(t, rules.OwnerComponent, "fan-speed", "f2", `max(n) > 1000 ? 1.0 : 0.0`)
	r.eventRule(t, "trouble", `value > 0`)
	r.ports(t, map[string]bool{"f1": false, "f2": true})
	r.alarms(t, "reported", 1)
	// One loss, of another type, waits for the sweep.
	_, err := r.conn.Exec(r.ctx, `insert into value_lost (component_id, property_type_id, instance, said_at)
		select $1::uuid, id, 'x', now() from property_type where name = 'power-state'`, r.comp)
	r.must(t, err)
	// The component is held, so the sweep stops after its read.
	tx, err := r.conn.Begin(r.ctx)
	r.must(t, err)
	defer func() { _ = tx.Rollback(r.ctx) }()
	_, err = tx.Exec(r.ctx, `select 1 from component where id = $1::uuid for update`, r.comp)
	r.must(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := r.gw.EndTableInstances(r.ctx, time.Now())
		done <- err
	}()
	watch, err := storage.NewPG(r.ctx, r.dsn)
	r.must(t, err)
	defer watch.Close()
	for i := 0; ; i++ {
		waiting, err := storage.ExportLockWaiters(r.ctx, watch)
		r.must(t, err)
		if waiting > 0 {
			break
		}
		if i > 500 {
			t.Fatal("the sweep never waited")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The second row ends, as its own write does.
	for _, q := range []string{
		`update table_instance ti set ended_at = now(), end_reason = 'operator' from endpoint e
			where e.id = ti.endpoint_id and e.component = $1::uuid and ti.instance = 'f2'`,
		`insert into value_lost (component_id, metric_type_id, instance, said_at)
			select $1::uuid, id, 'f2', now() from metric_type where name = 'fan-speed'`,
	} {
		_, err = tx.Exec(r.ctx, q, r.comp)
		r.must(t, err)
	}
	r.must(t, tx.Commit(r.ctx))
	r.must(t, <-done)
	r.settle(t)
	r.alarms(t, "ended during the sweep", 0)
}

// A rule written after a row ended does not read the row's last value.
func TestARuleWrittenAfterARowEndedDoesNotReadIt(t *testing.T) {
	t.Parallel()
	eachReader(t, rowReaders[1:], func(t *testing.T, r *endRowRig, reader string) {
		r.ports(t, map[string]bool{"f1": false, "f2": true})
		_, err := r.gw.EndInstance(r.ctx, "", "rack-t", "f2", nil, all, all)
		r.must(t, err)
		r.settle(t)
		r.reads(t, reader, "f2")
		r.settle(t)
		r.alarms(t, "written after the end", 0)
	})
}
