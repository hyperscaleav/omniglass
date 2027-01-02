package storage_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
)

const handSetLookAgain = "20270102033337" // rules_look_again_at_hand_set_values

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
			// The migrations' table is in public, and the rig's stopped clock is
			// ahead of it in the search path.
			sep := "?"
			if strings.Contains(r.dsn, "?") {
				sep = "&"
			}
			dsn := r.dsn + sep + "search_path=public"
			r.must(migrate.RollbackBelow(dsn, handSetLookAgain))
			r.must(migrate.Run(dsn))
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
			sep := "?"
			if strings.Contains(r.dsn, "?") {
				sep = "&"
			}
			dsn := r.dsn + sep + "search_path=public"
			r.must(migrate.RollbackBelow(dsn, handSetLookAgain))
			r.must(migrate.Run(dsn))
			r.settled()
			r.must(r.conn.QueryRow(r.ctx, all).Scan(&after))
			if after != before {
				t.Errorf("alarms after the upgrade %q, before it %q", after, before)
			}
		})
	}
}
