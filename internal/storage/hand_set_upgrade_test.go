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

// upgraded runs the migration, then what a server does about it: the look it
// asked for and the ticks. Not a reconcile pass with no stored marks, which
// would read old readings again, as a server that upgrades does not.
func (r *endedRig) upgraded() {
	r.t.Helper()
	r.upgrade()
	storage.ExportWaitRecordValues(r.gw)
	r.must(r.gw.SettleRecordValues(r.ctx))
	r.looks()
}

// ingested has a component report its power state and stamps the series seen,
// as every landing of a server does (stampObserved): a look finds what is
// reported by that stamp.
func (r *endedRig) ingested(component, value string) {
	r.t.Helper()
	r.reportsPower(component, value)
	_, err := r.conn.Exec(r.ctx, `insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
		select $1::uuid, id, '', 'observed', 'feed', clock_timestamp() from property_type_in_effect() where name = 'power-state'
		on conflict (owner_id, property_type_id, instance, provenance, observer) do update set observed_at = excluded.observed_at`, r.ids[component])
	r.must(err)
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
				r.ingested("codec-2", c.reported)
			}
			r.set("codec-2", "off")
			r.handAlarm("set off by hand", true)
			_, err := r.conn.Exec(r.ctx, c.left, r.ids["codec-2"])
			r.must(err)
			r.upgraded()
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

// A value set by hand, or an intended value a command wrote, may have closed an
// alarm over a reading that should hold one, and the server before ran no rule
// when the value was cleared: the upgrade has the component's rules look, and
// the alarm opens (#4549).
func TestTheUpgradeReopensAnAlarmAValueNoRuleReadsLeftClosed(t *testing.T) {
	t.Parallel()
	for name, left := range map[string]string{
		"cleared by hand": `insert into property (owner_kind, component_id, property_type_id, instance, provenance, value, source)
			values ('component', $1::uuid, (select id from property_type_in_effect() where name = 'power-state'), '', 'declared', 'null', '')`,
		"intended": `with gone as (delete from property where component_id = $1::uuid and provenance = 'declared' returning *)
			insert into property (owner_kind, component_id, property_type_id, instance, provenance, value, source)
			select owner_kind, component_id, property_type_id, instance, 'intended', value, 'command' from gone`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			handReaders[0].arrange(r)
			r.ingested("codec-2", "off")
			r.handAlarm("reported off", true)
			r.set("codec-2", "on")
			r.handAlarm("on over a reported off", false)
			// As the server before left it: the row, and nothing else.
			_, err := r.conn.Exec(r.ctx, left, r.ids["codec-2"])
			r.must(err)
			r.upgraded()
			r.handAlarm("upgraded", true)
		})
	}
}

// Only an owner with a value of a whole property set by hand, or an intended
// one, is written down, and a look with nothing to change changes no alarm.
func TestTheUpgradeAsksOnlyOwnersWithAValueSetByHand(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	handReaders[0].arrange(r)
	r.upgrade()
	if got := r.count(`select count(*) from record_value_move`); got != 0 {
		t.Errorf("%d owners written down with no value set by hand, want none", got)
	}
	r.ingested("codec-1", "off")
	r.ingested("codec-2", "on")
	for _, owner := range []string{"codec-2", "room"} {
		r.set(owner, "on")
		r.unset(owner)
	}
	const all = `select coalesce(string_agg(id::text || ' ' || coalesce(cleared_at::text, 'open'), ', ' order by id), '') from alarm`
	var before, after string
	r.must(r.conn.QueryRow(r.ctx, all).Scan(&before))
	r.upgrade()
	var written string
	r.must(r.conn.QueryRow(r.ctx, `select coalesce(string_agg(coalesce(c.name, s.name), ', ' order by coalesce(c.name, s.name)), '')
		from record_value_move m left join component c on c.id = m.component_id left join system s on s.id = m.system_id`).Scan(&written))
	if written != "codec-2, room" {
		t.Errorf("written down %q, want codec-2, room", written)
	}
	r.upgraded()
	r.must(r.conn.QueryRow(r.ctx, all).Scan(&after))
	if after != before {
		t.Errorf("alarms after the look %q, before it %q", after, before)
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
