package storage_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What reads a value through a rule after its link ends (#4369). A calculated
// value and a system rule read the newest value of a record that is still
// linked, as the component or system itself does. When no record is left, what
// stood on the value alone ends.

// endedRig is a platform with a component and a system, room, that two of its
// records can each be about.
type endedRig struct {
	*startRig
	at time.Time
}

func newEndedRig(t *testing.T) *endedRig {
	r := &endedRig{startRig: newStartRig(t)}
	r.system("room", "", "codec-2")
	return r
}

// onRoom links a record to the system.
func (r *endedRig) onRoom(value string) {
	r.t.Helper()
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "system",
		Downstream: "room", Key: "ucc-device-id", Value: value}, allRelScopes())
	r.must(err)
}

// link links records to codec-1 or to the room, then has each say its state in
// turn, the last one newest.
func (r *endedRig) link(system bool, says ...sent) {
	r.t.Helper()
	for _, s := range says {
		r.sends("cloud", sent{s.record, "idle", 1, r.hour(0)})
		if system {
			r.onRoom(s.record)
		} else {
			r.hand(s.record, "codec-1")
		}
	}
	r.soon()
	for i, s := range says {
		s.at = r.at.Add(time.Duration(i-len(says)) * 100 * time.Millisecond)
		r.sends("cloud", s)
	}
	r.settled()
}

// soon moves the database clock just past the server's, as r.at. It stands still
// otherwise, and what is reported or lost must come in order.
func (r *endedRig) soon() {
	r.t.Helper()
	r.at = time.Now().UTC().Add(2 * time.Second)
	r.day0 = r.at
	r.day(0)
}

// unlink ends a record's link.
func (r *endedRig) unlink(value string) {
	r.t.Helper()
	var id string
	r.must(r.conn.QueryRow(r.ctx, `select id::text from manages_relationship where value = $1 and ended_at is null`, value).Scan(&id))
	r.must(r.gw.EndRelationship(r.ctx, "", id, allRelScopes()))
	r.settled()
}

// settled runs every evaluation until nothing is left to do.
func (r *endedRig) settled() {
	r.t.Helper()
	for range 3 {
		r.looks()
		r.ticks()
	}
}

// alarms is how many alarms are open, whatever they are on.
func (r *endedRig) alarms() int {
	return r.count(`select count(*) from alarm where cleared_at is null`)
}

func (r *endedRig) wantAlarm(when string, open bool) {
	r.t.Helper()
	want := 0
	if open {
		want = 1
	}
	if got := r.alarms(); got != want {
		r.t.Errorf("%s: %d open alarms, want %d", when, got, want)
	}
}

// wantEnded fails unless the last alarm cleared because its link ended and no
// rule holds anything.
func (r *endedRig) wantEnded(when string) {
	r.t.Helper()
	r.wantAlarm(when, false)
	if n := r.count(`select count(*) from alarm where cleared_reason = 'link_ended'`); n != 1 {
		r.t.Errorf("%s: %d alarms cleared with link_ended, want 1", when, n)
	}
	if n := r.count(`select (select count(*) from component_event_rule_firing) + (select count(*) from system_event_rule_firing)
		+ (select count(*) from component_event_rule_state) + (select count(*) from system_event_rule_state)`); n != 0 {
		r.t.Errorf("%s: %d firings and streaks are held, want none", when, n)
	}
}

// endedCase is one kind of value, and what a rule asks of it.
type endedCase struct {
	name, key, system string
	calc              string
}

var endedCases = []endedCase{
	{"property", "power-state", `system["power-state"] == "off"`, `any(n, # == "off") ? 1.0 : 0.0`},
	{"metric", "participant-count", `system["participant-count"] > 50`, `max(n) > 50 ? 1.0 : 0.0`},
}

// troubled and well are what a record says, on both kinds of value at once.
func troubled(record string) sent { return sent{record: record, state: "off", count: 90} }
func well(record string) sent     { return sent{record: record, state: "on", count: 2} }

// calcAlarm gives codec-1 a value worked out from the key, and an alarm on it.
func (r *endedRig) calcAlarm(c endedCase) {
	r.t.Helper()
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
	r.must(err)
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "n", Key: c.key}}, Reduce: rules.CalcReduce{Expr: c.calc}, OutputKey: "trouble"}, all)
	r.must(err)
	_, err = r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: "codec-1"}, storage.CalcRuleOverrides{})
	r.must(err)
	_, err = r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "in-trouble", SampleKey: "trouble", Fire: exprCriteria(`value > 0`),
		Severity: "high", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(r.t, r.gw, "in-trouble", "codec-1")
}

// systemAlarm gives a system a rule.
func (r *endedRig) systemAlarm(system, fire string) {
	r.t.Helper()
	_, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{Name: "room-in-trouble", FireCriteria: &fire,
		Severity: ptrStr("high"), FireEventType: ptrStr("rule-fired"), Message: ptrStr("Trouble"), BindSystem: system,
		ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}, all)
	r.must(err)
}

// eachEnded runs a test for a value of each kind, read by a calc rule on the
// component and by a system rule on the system.
func eachEnded(t *testing.T, run func(t *testing.T, r *endedRig, system bool)) {
	t.Helper()
	for _, c := range endedCases {
		for _, system := range []bool{false, true} {
			by := "calculated value"
			if system {
				by = "system rule"
			}
			t.Run(fmt.Sprintf("%s/%s", by, c.name), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				if system {
					r.systemAlarm("room", c.system)
				} else {
					r.calcAlarm(c)
				}
				run(t, r, system)
			})
		}
	}
}

func TestTheValueStillLinkedRaisesAnAlarmOnceTheNewerLinkEnds(t *testing.T) {
	t.Parallel()
	eachEnded(t, func(t *testing.T, r *endedRig, system bool) {
		r.link(system, troubled("b"), well("a"))
		r.wantAlarm("a's value is the newest", false)
		r.unlink("a")
		r.wantAlarm("b is the one still linked", true)
	})
}

func TestTheValueStillLinkedClearsAnAlarmOnceTheNewerLinkEnds(t *testing.T) {
	t.Parallel()
	eachEnded(t, func(t *testing.T, r *endedRig, system bool) {
		r.link(system, well("b"), troubled("a"))
		r.wantAlarm("a's value is the newest", true)
		r.unlink("a")
		r.wantAlarm("b is the one still linked", false)
	})
}

func TestAnAlarmEndsOnceTheOnlyLinkBehindItEnds(t *testing.T) {
	t.Parallel()
	eachEnded(t, func(t *testing.T, r *endedRig, system bool) {
		r.link(system, troubled("a"))
		r.wantAlarm("a is linked", true)
		r.unlink("a")
		r.wantEnded("nothing is linked")
		r.settled()
		r.wantAlarm("evaluated again", false)
	})
}

// A value worked out from a calculated value ends with it, and so does what a
// system rule holds on it through the component in its slot.
func TestWhatStandsOnACalculatedValueEndsWithIt(t *testing.T) {
	t.Parallel()
	for _, c := range endedCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			r.calcAlarm(c)
			_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble-again", DataType: "float"})
			r.must(err)
			_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble-again", OwnerKind: rules.OwnerComponent,
				Inputs: []rules.CalcInput{{Alias: "n", Key: "trouble"}}, Reduce: rules.CalcReduce{Expr: "max(n)"}, OutputKey: "trouble-again"}, all)
			r.must(err)
			r.must(r.gw.BindCalcRuleEverywhere(r.ctx, rules.OwnerComponent, "trouble-again"))
			r.system("lounge", "", "codec-1")
			r.systemAlarm("lounge", `any(members, #["trouble-again"] > 0)`)
			r.link(false, troubled("a"))
			if n := r.count(`select count(*) from alarm a join system_event_rule r on r.id = a.system_event_rule_id
				where a.cleared_at is null and r.name = 'room-in-trouble'`); n != 1 || r.alarms() < 2 {
				t.Fatalf("a is linked: %d open alarms, want codec-1's and the lounge's", r.alarms())
			}
			r.unlink("a")
			r.wantAlarm("nothing is linked", false)
		})
	}
}

// A link made again brings the value back, and its alarm, though the value
// worked out is the same as the last one.
func TestACalculatedValueComesBackWithItsLink(t *testing.T) {
	t.Parallel()
	for _, c := range endedCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			r.calcAlarm(c)
			r.link(false, troubled("a"))
			r.unlink("a")
			r.wantEnded("nothing is linked")
			r.hand("a", "codec-1")
			s := troubled("a")
			s.at = time.Now().UTC()
			r.sends("cloud", s)
			r.settled()
			r.wantAlarm("a is linked again", true)
		})
	}
}

// An alarm that another value holds up too did not stand on the record alone,
// so it stays open.
func TestAnAlarmAnotherValueHoldsUpStaysWhenALinkEnds(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	r.systemAlarm("room", `system["participant-count"] > 50 || system["power-state"] == "off"`)
	r.link(true, sent{record: "a", state: "off", count: 90})
	r.wantAlarm("a is linked", true)
	r.must(r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: "room",
		Key: "participant-count", Value: 90, Source: "test", TS: time.Now().UTC()}}))
	r.settled()
	r.unlink("a")
	r.wantAlarm("the room still says how many are in it", true)
}

// A record that goes quiet is still linked. A link that ended beside it took
// nothing the alarm stood on.
func TestAQuietRecordStillLinkedKeepsItsAlarm(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
	r.must(err)
	_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "n", Key: "participant-count", Window: 60}}, Reduce: rules.CalcReduce{Expr: "max(n) > 50 ? 1.0 : 0.0"}, OutputKey: "trouble"}, all)
	r.must(err)
	_, err = r.gw.BindCalcRuleUnfit(r.ctx, "component", "trouble", storage.CalcRulePoint{Component: "codec-1"}, storage.CalcRuleOverrides{})
	r.must(err)
	_, err = r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "in-trouble", SampleKey: "trouble", Fire: exprCriteria(`value > 0`), Severity: "high", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(t, r.gw, "in-trouble", "codec-1")
	r.link(false, well("b"), troubled("a"))
	r.wantAlarm("both linked, a troubled", true)
	r.unlink("b")
	r.wantAlarm("b ended, a stands", true)
	r.clock(r.at.Add(10 * time.Minute))
	r.settled()
	r.wantAlarm("a still linked, only quiet", true)
}

// Deleting the service takes what it reported with it, and ends its links.
func TestAnAlarmEndsWithTheServiceBehindItsValue(t *testing.T) {
	t.Parallel()
	for _, c := range endedCases {
		t.Run(c.name, func(t *testing.T) {
			r := newEndedRig(t)
			r.calcAlarm(c)
			r.link(false, troubled("a"))
			r.wantAlarm("linked", true)
			r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
			r.settled()
			r.wantEnded("service deleted")
		})
		t.Run("system/"+c.name, func(t *testing.T) {
			r := newEndedRig(t)
			r.systemAlarm("room", c.system)
			r.link(true, troubled("a"))
			r.wantAlarm("linked", true)
			r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
			r.settled()
			r.wantEnded("service deleted")
		})
	}
}

// The purge takes the values before any rule has looked.
func TestAnAlarmEndsWhenItsLinkIsEndedAndPurgedAtOnce(t *testing.T) {
	t.Parallel()
	for _, system := range []bool{false, true} {
		c := endedCases[0]
		t.Run(map[bool]string{false: "calc", true: "system"}[system], func(t *testing.T) {
			r := newEndedRig(t)
			if system {
				r.systemAlarm("room", c.system)
			} else {
				r.calcAlarm(c)
			}
			r.link(system, troubled("a"))
			r.wantAlarm("linked", true)
			var id string
			r.must(r.conn.QueryRow(r.ctx, `select id::text from manages_relationship where value = 'a' and ended_at is null`).Scan(&id))
			r.must(r.gw.EndRelationship(r.ctx, "", id, allRelScopes()))
			r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
			r.settled()
			r.wantAlarm("ended and purged", false)
		})
	}
}

// The key held a pushed value before a rule worked it out. That one does not come
// back, and nothing is worked out again with nothing new.
func TestAnEndedCalculatedValueIsWorkedOutOnce(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	_, err := r.gw.CreatePropertyType(r.ctx, "", storage.PropertyTypeSpec{Name: "mood", DataType: "string"})
	r.must(err)
	r.must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-1"], Key: "mood", Value: "fine", Source: "feed", TS: r.hour(0)}}))
	_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "mood", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "n", Key: "power-state"}}, Reduce: rules.CalcReduce{Expr: `any(n, # == "off") ? "bad" : "good"`}, OutputKey: "mood"}, all)
	r.must(err)
	_, err = r.gw.BindCalcRuleUnfit(r.ctx, "component", "mood", storage.CalcRulePoint{Component: "codec-1"}, storage.CalcRuleOverrides{})
	r.must(err)
	r.link(false, troubled("a"))
	r.unlink("a")
	r.settled()
	r.settled()
	storage.ExportWaitRecordValues(r.gw)
	if n := r.count(`select count(*) from component_calc_rule_pending`); n != 0 {
		t.Errorf("%d computations are still due with nothing new", n)
	}
	if n := r.count(`select count(*) from value_lost where ended_through is not null and lost_at < 'infinity'`); n != 1 {
		t.Errorf("%d calculated values are over, want 1", n)
	}
}

// A link that ended before a component's own endpoint reported is no reason to end
// what the endpoint raised.
func TestAnOldEndedLinkEndsNoLaterAlarm(t *testing.T) {
	t.Parallel()
	for _, old := range []bool{false, true} {
		t.Run(map[bool]string{false: "no old link", true: "old ended link"}[old], func(t *testing.T) {
			r := newEndedRig(t)
			_, e := r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
			r.must(e)
			r.must(r.gw.AssignSlot(r.ctx, "", "room", "seat", "codec-2", all, all, all, all))
			r.systemAlarm("room", `slot.seat["power-state"] == "off"`)
			_, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('snmp','snmp',$1::uuid,'{}'::jsonb)`, r.ids["codec-2"])
			r.must(err)
			if old {
				r.sends("cloud", sent{"b", "on", 1, r.hour(0)})
				r.hand("b", "codec-2")
				r.sends("cloud", sent{"b", "on", 1, r.hour(0).Add(time.Second)})
				r.settled()
				r.end("b", "codec-2")
				r.settled()
			}
			r.must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-2"], Key: "power-state", Value: "off", Source: "snmp", TS: time.Now().UTC().Add(3 * time.Second)}}))
			_, err = r.conn.Exec(r.ctx, `insert into system_event_rule_due (system_id) values ($1::uuid) on conflict do nothing`, r.ids["room"])
			r.must(err)
			r.settled()
			r.wantAlarm("its own endpoint says off", true)
			_, err = r.conn.Exec(r.ctx, `delete from endpoint where component = $1::uuid`, r.ids["codec-2"])
			r.must(err)
			_, err = r.conn.Exec(r.ctx, `insert into system_event_rule_due (system_id) values ($1::uuid) on conflict do nothing`, r.ids["room"])
			r.must(err)
			r.settled()
			r.wantAlarm("its endpoint is gone, which no link had to do with", true)
		})
	}
}

// An install that ended a link before this fix has the alarm still open, and the
// upgrade ends it.
func TestTheUpgradeEndsWhatAnOldEndedLinkHeldUp(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + endedLinksFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for _, c := range endedCases {
		for _, system := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/system=%v", c.name, system), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				if system {
					r.systemAlarm("room", c.system)
				} else {
					r.calcAlarm(c)
				}
				r.link(system, troubled("a"))
				r.wantAlarm("linked", true)
				// The old server ended a link and wrote down no loss.
				_, err := r.conn.Exec(r.ctx, `update manages_relationship set ended_at = now()`)
				r.must(err)
				_, err = r.conn.Exec(r.ctx, up)
				r.must(err)
				r.must(r.gw.SettleRecordValues(r.ctx))
				r.settled()
				r.wantEnded("upgraded")
			})
		}
	}
}

// The wrong record's link is ended and the right one linked before any rule has
// looked. The right one has said nothing of the value the alarm stood on, so the
// alarm ends all the same.
func TestAnAlarmEndsWhenAQuietRecordOfTheServiceIsLinkedAtOnce(t *testing.T) {
	t.Parallel()
	for _, c := range endedCases {
		for _, system := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/system=%v", c.name, system), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				if system {
					r.systemAlarm("room", c.system)
				} else {
					r.calcAlarm(c)
				}
				r.link(system, troubled("a"))
				r.wantAlarm("linked", true)
				release := storage.ExportHoldRecordValues(r.gw)
				var id string
				r.must(r.conn.QueryRow(r.ctx, `select id::text from manages_relationship where value = 'a' and ended_at is null`).Scan(&id))
				r.must(r.gw.EndRelationship(r.ctx, "", id, allRelScopes()))
				if system {
					r.onRoom("quiet")
				} else {
					r.hand("quiet", "codec-1")
				}
				release()
				r.must(r.gw.SettleRecordValues(r.ctx))
				r.settled()
				r.wantEnded("a quiet record is linked instead")
			})
		}
	}
}

// The value still linked last changed two hours ago and is seen as often as
// ever, so it is no more out of date behind an ended link than on its own (#4268).
func TestASteadyValueStillLinkedCountsOnceTheNewerLinkEnds(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	r.calcAlarm(endedCases[0])
	r.link(false, troubled("b"), well("a"))
	r.wantAlarm("a's value is the newest", false)
	tag, err := r.conn.Exec(r.ctx, `update property set ts = ts - interval '2 hours'
		where component_id is not null and record_id = (select id from service_record where value = 'b')`)
	r.must(err)
	if tag.RowsAffected() != 2 {
		t.Fatalf("%d rows were made old, want both that b sent", tag.RowsAffected())
	}
	r.unlink("a")
	r.wantAlarm("b still says what it said", true)
}

// down puts codec-2 in the room's one seat and has it say it is off, which opens
// an alarm on it that means an outage.
func (r *endedRig) down() {
	r.t.Helper()
	_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(1)})
	r.must(err)
	r.must(r.gw.AssignSlot(r.ctx, "", "room", "seat", "codec-2", all, all, all, all))
	_, err = r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "is-down", SampleKey: "power-state", Fire: exprCriteria(`value == "off"`),
		Severity: "disaster", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(r.t, r.gw, "is-down", "codec-2")
	r.must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-2"],
		Key: "power-state", Value: "off", Source: "feed", TS: time.Now().UTC()}}))
	r.settled()
	if n := r.count(`select count(*) from alarm a join severity_level l on l.name = a.severity
		where a.cleared_at is null and a.component_id = $1 and l.health_effect = 'outage'`, r.ids["codec-2"]); n != 1 {
		r.t.Fatalf("codec-2 has %d open alarms that mean an outage, want 1", n)
	}
}

// onSystem fails unless systemAlarm's rule has an alarm open, or none.
func (r *endedRig) onSystem(when string, open bool) {
	r.t.Helper()
	if n := r.count(`select count(*) from alarm a join system_event_rule e on e.id = a.system_event_rule_id
		where a.cleared_at is null and e.name = 'room-in-trouble'`); (n == 1) != open || n > 1 {
		r.t.Errorf("%s: %d open alarms on the system, want open %v", when, n, open)
	}
}

// besideAlarms are rules true of a member that is down, whatever the record says.
var besideAlarms = map[string]string{
	"a member's alarm":     `any(members, .alarm_effect == "outage") || system["power-state"] == "off"`,
	"any slot's count":     `any(slots, .satisfying < .quorum) || system["power-state"] == "off"`,
	"a named slot's count": `slot.seat.satisfying < slot.seat.quorum || system["power-state"] == "off"`,
}

// The room's alarm is about a member that is down. A record that says all is well
// leaves, and the member is still down.
func TestAnAlarmAboutAMemberStillDownStaysWhenALinkEnds(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + endedLinksFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for name, fire := range besideAlarms {
		for _, upgrade := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/upgrade=%v", name, upgrade), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.down()
				r.systemAlarm("room", fire)
				r.link(true, well("a"))
				r.onSystem("codec-2 is down", true)
				if upgrade {
					_, err := r.conn.Exec(r.ctx, `update manages_relationship set ended_at = now()`)
					r.must(err)
					_, err = r.conn.Exec(r.ctx, up)
					r.must(err)
					r.must(r.gw.SettleRecordValues(r.ctx))
					r.settled()
				} else {
					r.unlink("a")
				}
				if n := r.count(`select count(*) from value_lost where system_id = $1`, r.ids["room"]); n == 0 {
					t.Fatal("the room lost nothing, so this proves nothing")
				}
				r.onSystem("codec-2 is still down", true)
			})
		}
	}
}

// A calc rule that also counts the members, or those with no value, works out a
// value that did not stand on the record alone.
func TestACalculatedValueThatCountsMembersStaysWhenALinkEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		expr string
		open bool
	}{
		"its value":              {`count(members, .has.n && .value.n == "off") + 0.0`, false},
		"how many members":       {`any(n, # == "off") ? len(members) + 0.0 : 0.0`, true},
		"how many have no value": {`count(members, !.has.n) + 1.0`, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			r.system("lounge", "", "codec-1")
			_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "lounge", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
			r.must(err)
			r.must(r.gw.AssignSlot(r.ctx, "", "lounge", "seat", "codec-1", all, all, all, all))
			_, err = r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
			r.must(err)
			_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerSystem,
				Inputs: []rules.CalcInput{{Alias: "n", Key: "power-state"}}, Reduce: rules.CalcReduce{Expr: c.expr}, OutputKey: "trouble"}, all)
			r.must(err)
			r.must(r.gw.BindCalcRuleEverywhere(r.ctx, rules.OwnerSystem, "trouble"))
			r.systemAlarm("lounge", `system["trouble"] > 0`)
			r.link(false, troubled("a"))
			r.onSystem("a is linked", true)
			r.unlink("a")
			r.onSystem("nothing is linked", c.open)
		})
	}
}

// codec-2 once had an endpoint of its own that read the value, and it was
// deleted. No rule reads what it said, so it holds up nothing when the record
// that was linked since then leaves.
func TestADeletedEndpointsReadingHoldsUpNoAlarm(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + endedLinksFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for name, fire := range map[string]string{"property": `slot.seat["power-state"] == "off"`, "metric": `slot.seat["participant-count"] > 50`} {
		for _, how := range []string{"ended", "deleted", "upgrade"} {
			t.Run(name+"/"+how, func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
				r.must(err)
				r.must(r.gw.AssignSlot(r.ctx, "", "room", "seat", "codec-2", all, all, all, all))
				r.systemAlarm("room", fire)
				_, err = r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('snmp','snmp',$1::uuid,'{}'::jsonb)`, r.ids["codec-2"])
				r.must(err)
				r.must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-2"],
					Key: "power-state", Value: "on", Source: "snmp", TS: r.hour(0)}}))
				r.must(r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-2"],
					Key: "participant-count", Value: 2, Source: "snmp", TS: r.hour(0)}}))
				_, err = r.conn.Exec(r.ctx, `delete from endpoint where component = $1::uuid`, r.ids["codec-2"])
				r.must(err)
				r.sends("cloud", sent{"a", "idle", 1, r.hour(0)})
				r.hand("a", "codec-2")
				r.soon()
				r.sends("cloud", sent{"a", "off", 90, r.at.Add(-100 * time.Millisecond)})
				r.settled()
				r.wantAlarm("a is linked", true)
				switch how {
				case "ended":
					r.unlink("a")
				case "deleted":
					r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
				case "upgrade":
					_, err = r.conn.Exec(r.ctx, `update manages_relationship set ended_at = now()`)
					r.must(err)
					_, err = r.conn.Exec(r.ctx, up)
					r.must(err)
					r.must(r.gw.SettleRecordValues(r.ctx))
				}
				r.settled()
				r.wantEnded("nothing is linked")
			})
		}
	}
}

// Before the upgrade, a deleted endpoint had the last word, and the alarm may stand
// on it. An older link that ended is no reason to end that alarm.
func TestTheUpgradeKeepsAnAlarmADeletedEndpointRaised(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + endedLinksFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for name, fire := range map[string]string{"property": `slot.seat["power-state"] == "off"`, "metric": `slot.seat["participant-count"] > 50`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
			r.must(err)
			r.must(r.gw.AssignSlot(r.ctx, "", "room", "seat", "codec-2", all, all, all, all))
			r.systemAlarm("room", fire)
			_, err = r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('snmp','snmp',$1::uuid,'{}'::jsonb)`, r.ids["codec-2"])
			r.must(err)
			r.sends("cloud", sent{"a", "on", 2, r.hour(0)})
			r.hand("a", "codec-2")
			r.sends("cloud", sent{"a", "on", 2, r.hour(0).Add(time.Second)})
			r.settled()
			r.soon()
			_, err = r.conn.Exec(r.ctx, `update manages_relationship set ended_at = now()`)
			r.must(err)
			r.must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-2"],
				Key: "power-state", Value: "off", Source: "snmp", TS: r.at.Add(-100 * time.Millisecond)}}))
			r.must(r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-2"],
				Key: "participant-count", Value: 90, Source: "snmp", TS: r.at.Add(-100 * time.Millisecond)}}))
			_, err = r.conn.Exec(r.ctx, `insert into system_event_rule_due (system_id) values ($1::uuid) on conflict do nothing`, r.ids["room"])
			r.must(err)
			r.settled()
			r.wantAlarm("its own endpoint says it is in trouble", true)
			r.soon()
			_, err = r.conn.Exec(r.ctx, `delete from endpoint where component = $1::uuid`, r.ids["codec-2"])
			r.must(err)
			_, err = r.conn.Exec(r.ctx, up)
			r.must(err)
			r.must(r.gw.SettleRecordValues(r.ctx))
			r.settled()
			r.wantAlarm("upgraded", true)
		})
	}
}
