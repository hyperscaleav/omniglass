package storage_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A value set by hand is not gone when what reported the property is (#4549,
// #4547, #4548): an endpoint, a driver's emit or a table row takes only what it
// reported. Clearing the hand-set value afterwards leaves nothing.

// clearedWhy is why the alarms of goneRule closed.
func (r *endedRig) clearedWhy() (got string) {
	r.t.Helper()
	r.must(r.conn.QueryRow(r.ctx, `select coalesce(string_agg(distinct coalesce(cleared_reason, ''), ','), '') from alarm a
		where a.cleared_at is not null and (a.raised_by_rule_id in (select id from component_event_rule where name = 'in-trouble')
			or a.system_event_rule_id in (select id from system_event_rule where name = 'room-in-trouble'))`).Scan(&got))
	return got
}

func TestAValueSetByHandOutlivesWhatReportedIt(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"endpoint deleted", "driver stops reading it"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			for _, reader := range goneReaders {
				t.Run(reader, func(t *testing.T) {
					t.Parallel()
					r := newEndedRig(t)
					source, take := "snmp", func() { r.deleteSNMP("codec-2") }
					if how == "endpoint deleted" {
						r.snmp("codec-2")
					} else {
						drv := r.probed("codec-2")
						source, take = "http", func() { r.editDriver(drv.ID, goneDriverDropped) }
					}
					r.goneRule(reader, endedCases[0])
					r.reads("codec-2", source, 90, "off")
					r.set("codec-2", "off")
					r.settled()
					r.wantOpen("read, and set off by hand", 1)
					take()
					r.wantOpen("what reported it is gone", 1)
					if why := r.clearedWhy(); why != "" {
						t.Errorf("an alarm closed as %q while the value set by hand stood", why)
					}
					r.unset("codec-2")
					r.settled()
					r.wantOpen("the value set by hand is cleared too", 0)
					// As any clear by hand: an event alarm on the value lets go
					// with no reason named, one on a calculated value and a
					// system's as link_ended.
					want := storage.ClearReasonLinkEnded
					if reader == "event rule" {
						want = ""
					}
					if why := r.clearedWhy(); why != want {
						t.Errorf("cleared_reason %q, want %q", why, want)
					}
				})
			}
		})
	}
}

func TestAValueSetByHandOutlivesTheRowsThatEnd(t *testing.T) {
	t.Parallel()
	for _, reader := range []string{"event", "calc", "system", "syscalc"} {
		t.Run(reader, func(t *testing.T) {
			t.Parallel()
			r := newEndRowRig(t, rowLanes[1])
			if reader == "system" {
				r.systemRule(t, `any(members, #["power-state"] == "off")`)
			} else {
				r.reads(t, reader, "")
			}
			r.ports(t, map[string]bool{"f1": false, "f2": false})
			_, err := r.gw.SetProperty(r.ctx, "", "component", "rack-t", "power-state", "", []byte(`"off"`), all, all)
			r.must(t, err)
			r.settle(t)
			for _, row := range []string{"f1", "f2"} {
				_, err := r.gw.EndInstance(r.ctx, "", "rack-t", row, nil, all, all)
				r.must(t, err)
				r.settle(t)
			}
			r.alarms(t, "every row ended, set off by hand", 1)
			r.must(t, r.gw.ClearProperty(r.ctx, "", "component", "rack-t", "power-state", "", all, all))
			r.settle(t)
			r.alarms(t, "cleared, with no row left", 0)
			var why string
			r.must(t, r.conn.QueryRow(r.ctx, `select coalesce(string_agg(distinct coalesce(cleared_reason, ''), ','), '') from alarm where cleared_at is not null`).Scan(&why))
			want := storage.ClearReasonLinkEnded
			if reader == "event" {
				want = ""
			}
			if why != want {
				t.Errorf("cleared_reason %q, want %q", why, want)
			}
		})
	}
}
