package storage_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

const handSetLookAgain = "20270102033337" // rules_look_again_at_hand_set_values

// upgrade runs the look-again migration over what the test wrote. The
// migrations' table is in public, and the rig's stopped clock is ahead of it in
// the search path.
func (r *endedRig) upgrade() {
	r.t.Helper()
	sep := "?"
	if strings.Contains(r.dsn, "?") {
		sep = "&"
	}
	dsn := r.dsn + sep + "search_path=public"
	r.must(migrate.RollbackBelow(dsn, handSetLookAgain))
	r.must(migrate.Run(dsn))
}

// The server before ran no rule on a clear, and its event rules read a
// command's intended value, so an alarm may be open on a value no rule reads
// now. The upgrade has the component's rules look again (#4549).
func TestTheUpgradeClosesAnAlarmLeftOpenOnAValueNoRuleReads(t *testing.T) {
	t.Parallel()
	// As the server before left them: the row, and nothing else.
	const cleared = `insert into property (owner_kind, component_id, property_type_id, instance, provenance, value, source)
		values ('component', $1::uuid, (select id from property_type_in_effect() where name = 'power-state'), '', 'declared', 'null', '')`
	const intended = `with gone as (delete from property where component_id = $1::uuid and provenance = 'declared' returning *)
		insert into property (owner_kind, component_id, property_type_id, instance, provenance, value, source)
		select owner_kind, component_id, property_type_id, instance, 'intended', value, 'command' from gone`
	for _, c := range []struct {
		name, reported, left string
		open                 bool
	}{
		{name: "cleared, nothing reported", left: cleared},
		{name: "cleared, an unchanged reading of on", reported: "on", left: cleared},
		{name: "cleared, an unchanged reading of off", reported: "off", left: cleared, open: true},
		{name: "an intended value, nothing reported", left: intended},
		{name: "an intended value, an unchanged reading of on", reported: "on", left: intended},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			handReaders[0].arrange(r) // the event rule: no other kind read either
			if c.reported != "" {
				r.reportsPower("codec-2", c.reported)
			}
			r.set("codec-2", "off")
			r.handAlarm("set off by hand", true)
			_, err := r.conn.Exec(r.ctx, c.left, r.ids["codec-2"])
			r.must(err)
			r.upgrade()
			r.settled()
			r.handAlarm("upgraded", c.open)
			if !c.open && c.reported == "" {
				var why string
				r.must(r.conn.QueryRow(r.ctx, `select coalesce(string_agg(distinct coalesce(cleared_reason, ''), ','), '') from alarm where cleared_at is not null and raised_by_rule_id is not null`).Scan(&why))
				if why != storage.ClearReasonLinkEnded {
					t.Errorf("cleared_reason %q, want %q", why, storage.ClearReasonLinkEnded)
				}
			}
			if !c.open {
				// The rule let go of its firing too, so it opens again.
				r.set("codec-2", "off")
				r.handAlarm("set off by hand after the upgrade", true)
			}
		})
	}
}

// A cleared value that no event rule holds anything on asks for no look.
func TestTheUpgradeAsksNothingForAClearedValueNothingHolds(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	handReaders[0].arrange(r)
	r.set("codec-2", "on")
	r.unset("codec-2")
	r.upgrade()
	if got := r.count(`select count(*) from record_value_move`); got != 0 {
		t.Errorf("%d owners written down, want none", got)
	}
}

// A value set by hand before the upgrade ran no rule, and setting the same
// again writes nothing, so the upgrade has every kind of rule look (#4549).
func TestAValueSetByHandBeforeTheUpgradeRunsTheRules(t *testing.T) {
	t.Parallel()
	for _, c := range handReaders {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			c.arrange(r)
			r.settled()
			// As the server before did: the row, and nothing else.
			kind, col, id := "component", "component_id", r.ids[c.owner]
			if c.owner == "room" {
				kind, col = "system", "system_id"
				r.must(r.conn.QueryRow(r.ctx, `select id::text from system where name = 'room'`).Scan(&id))
			}
			_, err := r.conn.Exec(r.ctx, `insert into property (owner_kind, `+col+`, property_type_id, instance, provenance, value, source)
				values ($1, $2::uuid, (select id from property_type_in_effect() where name = 'power-state'), '', 'declared', '"off"', '')`, kind, id)
			r.must(err)
			r.upgrade()
			if got := r.count(`select count(*) from record_value_move`); got != 1 {
				t.Errorf("%d owners written down, want only the one whose value stands", got)
			}
			r.settled()
			r.handAlarm("upgraded", true)
		})
	}
}

// The look the upgrade asks for leaves an alarm a value set by hand holds as it
// is: it neither closes it nor opens another.
func TestTheUpgradeLookKeepsAnAlarmAValueSetByHandHolds(t *testing.T) {
	t.Parallel()
	for _, c := range handReaders {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			c.arrange(r)
			r.set(c.owner, "off")
			r.handAlarm("set", true)
			const all = `select coalesce(string_agg(id::text || ' ' || coalesce(cleared_at::text, 'open'), ', ' order by id), '') from alarm`
			var before, after string
			r.must(r.conn.QueryRow(r.ctx, all).Scan(&before))
			r.upgrade()
			r.settled()
			r.must(r.conn.QueryRow(r.ctx, all).Scan(&after))
			if after != before {
				t.Errorf("alarms after the upgrade %q, before it %q", after, before)
			}
		})
	}
}
