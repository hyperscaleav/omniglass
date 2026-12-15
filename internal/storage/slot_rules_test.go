package storage_test

import (
	"strings"
	"testing"
)

// Two shipped rules check every slot, and a system's health comes from its
// alarms (#3656).

// The boot seed writes builtin/slot-outage and builtin/slot-degraded: official,
// per slot, at high and warning, with zero sustains, each bound at the
// platform. A fresh install starts switched: it keeps no switch row.
func TestTheBootSeedShipsTheTwoSlotRulesBoundAtThePlatform(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	got := f.rows(t, `select r.namespace || '/' || r.name || ' ' || r.official || ' ' || r.per_slot || ' ' || coalesce(r.severity, '') || ' '
			|| extract(epoch from r.fire_sustain)::int || ' ' || extract(epoch from r.clear_sustain)::int || ' '
			|| exists (select 1 from system_event_rule_binding b where b.rule_id = r.id and b.platform and b.official)
		from system_event_rule r where r.namespace = 'builtin' and r.name like 'slot-%' order by r.name`)
	want := []string{"builtin/slot-degraded true true warning 0 0 true", "builtin/slot-outage true true high 0 0 true"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("shipped slot rules = %q, want %q", got, want)
	}
	if rows := f.rows(t, `select mode from system_health_switch`); len(rows) != 0 {
		t.Fatalf("a fresh install's switch rows = %v, want none (it starts switched)", rows)
	}
}
