package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A stored value counts only while something still gives it (#4583, #4598),
// whether or not something else gives the same value. What is left is what a
// rule is evaluated on: one that still trips keeps its alarm, and one that does
// not lets it go.

// bothWays runs a case with calculated values computed in a batch and one
// owner at a time.
func bothWays(t *testing.T, run func(t *testing.T, single bool)) {
	t.Helper()
	for _, single := range []bool{false, true} {
		name := "batched"
		if single {
			name = "single"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, single)
		})
	}
}

// sameAlarm fails unless one alarm was ever raised and it is still open.
func (r *endedRig) sameAlarm(when string) {
	r.t.Helper()
	r.wantOpen(when, 1)
	if n := r.count(`select count(*) from alarm a where a.raised_by_rule_id in (select id from component_event_rule where name = 'in-trouble')
		or a.system_event_rule_id in (select id from system_event_rule where name = 'room-in-trouble')`); n != 1 {
		r.t.Errorf("%s: %d alarms raised, want the one to stay open", when, n)
	}
}

// history counts the stored readings of both lanes.
func (r *endedRig) history() int {
	return r.count(`select (select count(*) from metric) + (select count(*) from property)`)
}

// A component's calculated value passes over a newer reading from a deleted
// endpoint, for the older one another source still gives.
func TestACalculatedValueDropsADeletedEndpointsNewerReading(t *testing.T) {
	t.Parallel()
	for _, reader := range []string{"component calculated value", "system calculated value"} {
		for _, c := range endedCases {
			for _, left := range []string{"well", "troubled"} {
				t.Run(reader+"/"+c.name+"/left "+left, func(t *testing.T) {
					t.Parallel()
					bothWays(t, func(t *testing.T, single bool) {
						r := newEndedRig(t)
						r.single = single
						r.snmp("codec-2")
						r.goneRule(reader, c)
						if left == "well" {
							r.reads("codec-2", "feed", 2, "on")
						} else {
							r.reads("codec-2", "feed", 91, "off")
						}
						r.reads("codec-2", "snmp", 90, "off")
						r.wantOpen("read", 1)
						stored := r.history()
						r.deleteSNMP("codec-2")
						if left == "well" {
							r.wantOpen("the endpoint is deleted", 0)
						} else {
							r.sameAlarm("the other source still says so")
						}
						if got := r.history(); got < stored {
							t.Errorf("%d readings stored, want at least the %d there were", got, stored)
						}
					})
				})
			}
		}
	}
}

// A system's own value that a service's deleted endpoint reported is not
// counted, with or without another source for it.
func TestASystemsOwnValueFromADeletedEndpointIsNotCounted(t *testing.T) {
	t.Parallel()
	for _, c := range endedCases {
		for _, left := range []string{"nothing", "well", "troubled"} {
			t.Run(c.name+"/left "+left, func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.snmp("cloud")
				r.systemAlarm("room", c.system)
				r.sends("cloud", sent{record: "a", state: "idle", count: 1, at: r.hour(0)})
				r.onRoom("a")
				r.soon()
				switch left {
				case "well":
					r.sends("cloud", sent{record: "a", state: "on", count: 2, at: r.at})
				case "troubled":
					r.sends("cloud", sent{record: "a", state: "off", count: 91, at: r.at})
				case "nothing":
					// The link's own report was idle and 1: it does not trip.
				}
				r.settled()
				r.polled("a", "off", 90)
				r.wantOpen("read", 1)
				stored := r.history()
				r.deleteSNMP("cloud")
				if left == "troubled" {
					r.sameAlarm("the push still says so")
				} else {
					r.wantOpen("the endpoint is deleted", 0)
				}
				if got := r.history(); got < stored {
					t.Errorf("%d readings stored, want at least the %d there were", got, stored)
				}
			})
		}
	}
}

// With no other source at all, the system's rule lets go too.
func TestASystemsOnlyValueFromADeletedEndpointClosesItsAlarm(t *testing.T) {
	t.Parallel()
	for _, c := range endedCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			r.snmp("cloud")
			r.systemAlarm("room", c.system)
			r.sends("cloud", sent{record: "a", state: "idle", count: 1, at: r.hour(0)})
			r.onRoom("a")
			// Only the polled readings are about the room: what the link's
			// report left is taken away.
			_, err := r.conn.Exec(r.ctx, `delete from property where system_id = $1::uuid`, r.ids["room"])
			r.must(err)
			_, err = r.conn.Exec(r.ctx, `delete from metric_series where owner_id = $1::uuid`, r.ids["room"])
			r.must(err)
			r.polled("a", "off", 90)
			r.wantOpen("read", 1)
			r.deleteSNMP("cloud")
			r.wantOpen("the endpoint is deleted", 0)
		})
	}
}

// An endpoint made again under the same name gives its values again.
func TestAnEndpointMadeAgainCountsOnceItReports(t *testing.T) {
	t.Parallel()
	for _, reader := range []string{"component calculated value", "system calculated value"} {
		for _, c := range endedCases {
			t.Run(reader+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.snmp("codec-2")
				r.goneRule(reader, c)
				r.reads("codec-2", "feed", 2, "on")
				r.reads("codec-2", "snmp", 90, "off")
				r.deleteSNMP("codec-2")
				r.wantOpen("the endpoint is deleted", 0)
				r.snmp("codec-2")
				r.reads("codec-2", "snmp", 92, "off")
				r.wantOpen("it reports again", 1)
			})
		}
	}
}

// A value set by hand still wins over what is left.
func TestAValueSetByHandOutlivesADeletedEndpointBesideAnotherSource(t *testing.T) {
	t.Parallel()
	c := endedCases[0]
	for _, reader := range []string{"component calculated value", "system calculated value"} {
		t.Run(reader, func(t *testing.T) {
			t.Parallel()
			bothWays(t, func(t *testing.T, single bool) {
				r := newEndedRig(t)
				r.single = single
				r.snmp("codec-2")
				r.goneRule(reader, c)
				r.reads("codec-2", "feed", 2, "on")
				r.reads("codec-2", "snmp", 90, "on")
				r.set("codec-2", "off")
				r.wantOpen("set by hand", 1)
				r.deleteSNMP("codec-2")
				r.sameAlarm("the value set by hand stands")
			})
		})
	}
}

// An endpoint that only stops answering takes nothing away, though the rules
// look again.
func TestAQuietEndpointsReadingStillCounts(t *testing.T) {
	t.Parallel()
	for _, reader := range []string{"component calculated value", "system calculated value"} {
		for _, c := range endedCases {
			t.Run(reader+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				bothWays(t, func(t *testing.T, single bool) {
					r := newEndedRig(t)
					r.single = single
					r.snmp("codec-2")
					_, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('ssh', 'ssh', $1::uuid, '{}')`, r.ids["codec-2"])
					r.must(err)
					r.goneRule(reader, c)
					r.reads("codec-2", "feed", 2, "on")
					r.reads("codec-2", "snmp", 90, "off")
					r.must(r.gw.DeleteEndpoint(r.ctx, "", "codec-2/ssh", all, all))
					r.settled()
					r.sameAlarm("snmp said nothing since")
				})
			})
		}
	}
}

// A window reads history, so a deleted endpoint's earlier readings stay in it
// until they age out (ADR-3820, and #4583's ruling).
func TestAWindowStillCountsADeletedEndpointsEarlierReadings(t *testing.T) {
	t.Parallel()
	for _, c := range []endedCase{
		{name: "property", key: "power-state", calc: `any(n, .value == "off") ? 1.0 : 0.0`},
		{name: "metric", key: "participant-count", calc: `any(n, .value > 50) ? 1.0 : 0.0`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			bothWays(t, func(t *testing.T, single bool) {
				r := newEndedRig(t)
				r.single = single
				r.snmp("codec-1")
				r.calcAlarmOn(c.calc, rules.CalcInput{Alias: "n", Key: c.key, Window: 60})
				r.reads("codec-1", "snmp", 90, "off")
				r.wantAlarm("read", true)
				r.deleteSNMP("codec-1")
				r.wantAlarm("the window still holds the reading", true)
				r.clock(r.at.Add(10 * time.Minute))
				r.settled()
				r.wantEnded("the window ran out")
			})
		})
	}
}
