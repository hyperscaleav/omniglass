package storage_test

import (
	"errors"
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
	// one has the room's rules evaluated on their own, not in a batch.
	one bool
	// single has calc rules computed one owner at a time, not in a batch.
	single bool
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
// otherwise, and what is reported or lost must come in order. So it moves on by half a
// second at least, however fast the machine is: what is said just before the new time
// is then still newer than what was said at the last one.
func (r *endedRig) soon() {
	r.t.Helper()
	last := r.at.Add(500 * time.Millisecond)
	if r.at = time.Now().UTC().Add(2 * time.Second); r.at.Before(last) {
		r.at = last
	}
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

// settled does what a server does over and over, until no work is written down. A look
// at the rules that was put off is done by the next pass (SettleRecordValues). And the
// database clock, which stands still, is moved on once the real one has passed it: a
// column default still reads the real one, so a mark made then would never be due.
func (r *endedRig) settled() {
	r.t.Helper()
	var left string
	var err error
	for round := 1; round <= 50; round++ {
		if time.Now().After(r.stopped) {
			r.soon()
		}
		storage.ExportWaitRecordValues(r.gw)
		err = r.gw.SettleRecordValues(r.ctx) // one put off stays written down
		if r.single {
			_, drain := r.gw.DrainCalcPending(r.ctx, 1000)
			r.must(drain)
		}
		r.looks()
		if r.one {
			r.must(r.gw.ExportEvaluateSystemRules(r.ctx, r.ids["room"], time.Now()))
		} else {
			r.ticks()
		}
		if left = r.left(); left == "" && err == nil && round >= 3 {
			return
		}
	}
	r.t.Fatalf("work is still left after 50 rounds: %s (%v)", left, err)
}

// left is the work written down that is due by now, on either clock, "" for none.
func (r *endedRig) left() string {
	r.t.Helper()
	storage.ExportWaitRecordValues(r.gw)
	now := r.stopped
	if real := time.Now(); real.After(now) {
		now = real
	}
	var left string
	r.must(r.conn.QueryRow(r.ctx, `select coalesce(string_agg(n || ' ' || of, ', '), '') from (
			select 'looks' as of, count(*) as n from record_value_move
			union all select 'component calc rules', count(*) from component_calc_rule_pending where marked_at <= $1
			union all select 'system calc rules', count(*) from system_calc_rule_pending where marked_at <= $1
			union all select 'component event rules', count(*) from component_event_due where marked_at <= $1
			union all select 'system event rules', count(*) from system_event_rule_due where marked_at <= $1 and not $2) x where n > 0`, now, r.one).Scan(&left))
	return left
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
	r.calcAlarmAt(c, "")
}

// calcAlarmAt is calcAlarm on one instance of the key.
func (r *endedRig) calcAlarmAt(c endedCase, instance string) {
	r.t.Helper()
	r.calcAlarmOn(c.calc, rules.CalcInput{Alias: "n", Key: c.key, Instance: instance})
}

// calcAlarmOn is an alarm on a number worked out on codec-1 from some inputs.
func (r *endedRig) calcAlarmOn(calc string, inputs ...rules.CalcInput) {
	r.t.Helper()
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
	r.must(err)
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerComponent,
		Inputs: inputs, Reduce: rules.CalcReduce{Expr: calc}, OutputKey: "trouble"}, all)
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
	r.calcAlarmOn(`max(n) > 50 ? 1.0 : 0.0`, rules.CalcInput{Alias: "n", Key: "participant-count", Window: 60})
	r.link(false, well("b"), troubled("a"))
	r.wantAlarm("both linked, a troubled", true)
	r.unlink("b")
	r.wantAlarm("b ended, a stands", true)
	r.clock(r.at.Add(10 * time.Minute))
	r.settled()
	r.wantAlarm("a still linked, only quiet", true)
	r.unlink("a")
	r.wantEnded("a ended, and was quiet before")
}

// A window still holds what an ended link gave until it runs out, which is not a
// value come back. One that did come back, and then went quiet, no link took.
func TestAWindowTellsAValueThatCameBackFromAnOldOne(t *testing.T) {
	t.Parallel()
	for _, back := range []bool{false, true} {
		for _, c := range []endedCase{
			{name: "property", key: "power-state", calc: `any(n, .value == "off") ? 1.0 : 0.0`},
			{name: "metric", key: "participant-count", calc: `any(n, .value > 50) ? 1.0 : 0.0`},
		} {
			t.Run(fmt.Sprintf("%s/back=%v", c.name, back), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.calcAlarmOn(c.calc, rules.CalcInput{Alias: "n", Key: c.key, Window: 60})
				r.link(false, troubled("a"))
				r.unlink("a")
				r.wantAlarm("the window still holds what a said", true)
				if back {
					r.soon()
					r.own("codec-1", "", "off", 90)
					r.settled()
				}
				r.clock(r.at.Add(10 * time.Minute))
				r.settled()
				if back {
					r.wantAlarm("its own value came back, and is only quiet", true)
				} else {
					r.wantEnded("the window ran out")
				}
			})
		}
	}
}

// Two inputs of one rule may read two instances of a key. Each is taken back.
func TestEachInstanceARuleReadsIsTakenBack(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	r.calcAlarmOn(`any(n, # > 50) || any(m, # > 50) ? 1.0 : 0.0`, rules.CalcInput{Alias: "n", Key: "participant-count", Instance: "1"},
		rules.CalcInput{Alias: "m", Key: "participant-count", Instance: "3"})
	for _, i := range []string{"1", "3"} {
		r.must(landRecordsAt(r.ctx, r.gw, r.ids["cloud"], "cloud", r.next(), i, []sent{{"a", "off", 90, r.hour(0)}}))
	}
	r.hand("a", "codec-1")
	r.settled()
	r.unlink("a")
	r.soon()
	for _, i := range []string{"1", "3"} {
		r.own("codec-1", i, "off", 90)
	}
	r.settled()
	if n := r.count(`select count(*) from value_lost v join metric_type m on m.id = v.metric_type_id where m.name = 'participant-count'`); n != 0 {
		t.Errorf("%d values are taken for removed, want none", n)
	}
}

// own lands a component's own reading of both kinds, as the ingest does.
func (r *endedRig) own(component, instance, state string, count float64) {
	r.t.Helper()
	_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids[component], Key: "power-state", Value: state, Source: "feed", Instance: instance, TS: r.at}},
		Metrics:    []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids[component], Key: "participant-count", Value: count, Source: "feed", Instance: instance, TS: r.at}}})
	r.must(err)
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

// The database clock stands still while a test runs. On a slow host the real one
// passes it, and work marked by the real one is then not due yet.
func TestSettledKeepsUpWithTheRealClock(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	r.calcAlarm(endedCases[0])
	r.link(false, troubled("a"))
	r.wantAlarm("linked", true)
	time.Sleep(time.Until(r.at) + 10*time.Millisecond)
	r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
	r.settled()
	r.wantEnded("service deleted, the real clock ahead")
}

// Rules look again only once the evaluations in flight are done. When one takes too
// long the look is put off, and the next pass does it: as the service goes, and
// as the calculated value that stood on it ends.
func TestALookPutOffByASlowEvaluationIsDoneByTheNextPass(t *testing.T) {
	t.Parallel()
	for _, late := range []string{"the service's own", "the calculated value's"} {
		t.Run(late, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			r.calcAlarm(endedCases[0])
			r.link(false, troubled("a"))
			r.wantAlarm("linked", true)
			deleted := func() {
				r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
				storage.ExportWaitRecordValues(r.gw)
			}
			if late == "the calculated value's" {
				deleted()
				deleted = func() {
					_, err := r.gw.CalcTick(r.ctx)
					r.must(err)
					storage.ExportWaitRecordValues(r.gw)
				}
			}
			tx, err := r.conn.Begin(r.ctx)
			r.must(err)
			// What an evaluation holds from its first statement on.
			_, err = tx.Exec(r.ctx, `select 1 from component_event_rule for share`)
			r.must(err)
			storage.ExportEvaluationWait(r.gw, 50*time.Millisecond)
			deleted()
			r.must(tx.Commit(r.ctx))
			storage.ExportEvaluationWait(r.gw, 0)
			if n := r.count(`select count(*) from record_value_move where lane = 'rules'`); n != 1 || r.alarms() != 1 {
				t.Fatalf("%d looks are put off and %d alarms open, want one of each: the test proves nothing", n, r.alarms())
			}
			r.settled()
			r.wantEnded("the evaluation is over")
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
// upgrade ends it. So it does while another record of the service is still linked
// that never said anything of the value.
func TestTheUpgradeEndsWhatAnOldEndedLinkHeldUp(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + endedLinksFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for _, c := range endedCases {
		for _, system := range []bool{false, true} {
			for _, quiet := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/system=%v/quiet record still linked=%v", c.name, system, quiet), func(t *testing.T) {
					t.Parallel()
					r := newEndedRig(t)
					if system {
						r.systemAlarm("room", c.system)
					} else {
						r.calcAlarm(c)
					}
					r.link(system, troubled("a"))
					switch {
					case quiet && system:
						r.onRoom("quiet")
					case quiet:
						r.hand("quiet", "codec-1")
					}
					r.settled()
					r.wantAlarm("linked", true)
					// The old server ended a link and wrote down no loss.
					_, err := r.conn.Exec(r.ctx, `update manages_relationship set ended_at = now() where value = 'a'`)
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
}

// Another record of the service that is still linked says the same, so the upgrade
// leaves the alarm open.
func TestTheUpgradeKeepsAnAlarmAnotherRecordHoldsUp(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + endedLinksFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	eachEnded(t, func(t *testing.T, r *endedRig, system bool) {
		r.link(system, troubled("b"), troubled("a"))
		r.wantAlarm("linked", true)
		_, err := r.conn.Exec(r.ctx, `update manages_relationship set ended_at = now() where value = 'a'`)
		r.must(err)
		_, err = r.conn.Exec(r.ctx, up)
		r.must(err)
		r.must(r.gw.SettleRecordValues(r.ctx))
		r.settled()
		r.wantAlarm("b still says so", true)
		if n := r.count(`select count(*) from value_lost`); n != 0 {
			t.Errorf("%d values are taken for lost, want none", n)
		}
	})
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

// up has codec-2 say it is on, which closes its alarm.
func (r *endedRig) up() {
	r.t.Helper()
	r.soon()
	r.must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-2"],
		Key: "power-state", Value: "on", Source: "feed", TS: r.at}}))
	r.settled()
}

// closedAs fails unless the last alarm systemAlarm's rule had closed for a reason.
func (r *endedRig) closedAs(want string) {
	r.t.Helper()
	var got string
	r.must(r.conn.QueryRow(r.ctx, `select coalesce(a.cleared_reason, 'open') from alarm a join system_event_rule e on e.id = a.system_event_rule_id
		where e.name = 'room-in-trouble' order by a.raised_at desc limit 1`).Scan(&got))
	if got != want {
		r.t.Errorf("the system's alarm closed as %s, want %s", got, want)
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
				r.up()
				r.onSystem("codec-2 is up again, and the record's value is still gone", false)
				r.closedAs("resolved")
				if n := r.count(`select count(*) from value_lost where system_id = $1`, r.ids["room"]); n == 0 {
					t.Error("the value is taken for being back")
				}
			})
		}
	}
}

// A calc rule that reads who is there, or how many have no value, is worked out
// again without the record's value. One that needs the value is over.
func TestACalculatedValueThatCountsMembersStaysWhenALinkEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		expr string
		open bool
	}{
		"its value":              {`count(members, .has.n && .value.n == "off") + 0.0`, false},
		"how many when bad":      {`any(n, # == "off") ? len(members) + 0.0 : 0.0`, false},
		"how many members":       {`len(members) + 0.0`, true},
		"how many have no value": {`count(members, !.has.n) + 1.0`, true},
		"it is left out":         {`count(members, .value.n != "on") + 0.0`, false},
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

// The endpoint said the same all along, so its value was written before the service's
// and seen after it. It has the last word, and the alarm stands on it.
func TestTheUpgradeGoesByWhenAValueWasLastSeen(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + endedLinksFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for _, last := range []string{"endpoint", "service"} {
		t.Run("last seen from the "+last, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			r.seat()
			own := func(at time.Time) {
				_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(), Properties: []storage.PropertySampleWrite{{
					OwnerKind: "component", OwnerID: r.ids["codec-2"], Key: "power-state", Value: "off", Source: "snmp", TS: at}}})
				r.must(err)
			}
			own(r.hour(0).Add(-time.Hour))
			r.sends("cloud", sent{"a", "on", 2, r.hour(0)})
			r.hand("a", "codec-2")
			r.sends("cloud", sent{"a", "on", 2, r.hour(0).Add(time.Second)})
			r.settled()
			r.soon()
			_, err := r.conn.Exec(r.ctx, `update manages_relationship set ended_at = now()`)
			r.must(err)
			own(r.at.Add(-100 * time.Millisecond))
			r.systemAlarm("room", `slot.seat["power-state"] == "off"`)
			r.settled()
			r.wantAlarm("its own endpoint says it is off", true)
			if n := r.count(`select count(*) from property where component_id = $1 and source = 'snmp'`, r.ids["codec-2"]); n != 1 {
				t.Fatalf("%d rows of the endpoint's, want the one of when it first said so", n)
			}
			if last == "service" {
				_, err = r.conn.Exec(r.ctx, `update property_observed set observed_at = now() + interval '1 second' where observer like '%/push'`)
				r.must(err)
			}
			r.soon()
			_, err = r.conn.Exec(r.ctx, `delete from endpoint where component = $1::uuid`, r.ids["codec-2"])
			r.must(err)
			_, err = r.conn.Exec(r.ctx, up)
			r.must(err)
			r.must(r.gw.SettleRecordValues(r.ctx))
			r.settled()
			if last == "service" {
				r.wantEnded("upgraded")
				return
			}
			r.wantAlarm("upgraded", true)
		})
	}
}

// seat puts codec-2 in the room's one seat, with an endpoint of its own.
func (r *endedRig) seat() {
	r.t.Helper()
	_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
	r.must(err)
	r.must(r.gw.AssignSlot(r.ctx, "", "room", "seat", "codec-2", all, all, all, all))
	_, err = r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('snmp','snmp',$1::uuid,'{}'::jsonb)`, r.ids["codec-2"])
	r.must(err)
}

// look has the room's rules and its calculated values looked at again.
func (r *endedRig) look() {
	r.t.Helper()
	r.settled()
	_, err := r.conn.Exec(r.ctx, `insert into system_event_rule_due (system_id) values ($1::uuid) on conflict do nothing`, r.ids["room"])
	r.must(err)
	r.settled()
}

// offCalc is a number worked out on the room from what its members say of p, their
// power state.
func (r *endedRig) offCalc(expr string) {
	r.t.Helper()
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
	r.must(err)
	_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "p", Key: "power-state"}}, Reduce: rules.CalcReduce{Expr: expr}, OutputKey: "trouble"}, all)
	r.must(err)
	r.must(r.gw.BindCalcRuleEverywhere(r.ctx, rules.OwnerSystem, "trouble"))
}

// An alarm stands on a component whose own endpoint is deleted. No link had to do
// with that, so the rule waits, whatever link of another component ended long ago or
// ends just now. A component that never said anything of the value is not missing it.
func TestAnEndedLinkSettlesNoOtherMissingValue(t *testing.T) {
	t.Parallel()
	for name, fire := range map[string]string{
		"index":  `members[1]["power-state"] == "off"`,
		"let":    `let v = members[1]["power-state"]; v == "off"`,
		"filter": `filter(members, #["power-state"] == "off")[0].name startsWith "codec"`,
		"calc":   "",
	} {
		for _, c := range []struct {
			name           string
			link, own, old bool // the link is ended; the endpoint is deleted; the link long before
			open           bool
		}{
			{"no link", false, true, false, true},
			{"an old ended link", true, true, true, true},
			{"both at once", true, true, false, true},
			{"the link alone", true, false, false, false},
		} {
			t.Run(name+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				_, err := r.conn.Exec(r.ctx, `insert into component (name, product_id) select n, product_id from component, unnest(array['codec-9', 'screen']) n where name = 'codec-2'`)
				r.must(err)
				for _, n := range []string{"codec-9", "screen"} {
					var id string
					r.must(r.conn.QueryRow(r.ctx, `select id::text from component where name = $1`, n).Scan(&id))
					r.ids[n] = id
				}
				_, err = r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seats", Label: "Seats", Quorum: new(0)})
				r.must(err)
				for _, n := range []string{"codec-1", "codec-2", "codec-9", "screen"} {
					if n != "codec-2" {
						r.must(r.gw.AddMember(r.ctx, "", "room", n, all, all, all, all))
					}
					r.must(r.gw.AssignSlot(r.ctx, "", "room", "seats", n, all, all, all, all))
				}
				for _, n := range []string{"codec-1", "codec-2"} {
					_, err = r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('snmp','snmp',$1::uuid,'{}'::jsonb)`, r.ids[n])
					r.must(err)
				}
				own := func(n, v string) {
					r.soon()
					r.must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids[n],
						Key: "power-state", Value: v, Source: "snmp", TS: r.at.Add(-100 * time.Millisecond)}}))
				}
				if fire == "" {
					r.offCalc(`filter(members, .value.p == "off")[0].name startsWith "codec" ? 1.0 : 0.0`)
				}
				if c.link {
					r.sends("cloud", sent{"b", "on", 1, r.hour(0)})
					r.hand("b", "codec-9")
					r.sends("cloud", sent{"b", "on", 1, r.hour(0).Add(time.Second)})
				}
				if c.old {
					r.end("b", "codec-9")
				}
				own("codec-1", "on")
				if c.own {
					own("codec-2", "off")
				} else { // the one that is off is the one linked, second of the two that say
					r.soon()
					r.sends("cloud", sent{"b", "off", 1, r.at.Add(-100 * time.Millisecond)})
				}
				if fire != "" {
					r.systemAlarm("room", fire)
				} else {
					r.systemAlarm("room", `system["trouble"] > 0`)
				}
				r.look()
				r.wantAlarm("one is off", true)
				if c.own {
					_, err = r.conn.Exec(r.ctx, `delete from endpoint where component = $1::uuid`, r.ids["codec-2"])
					r.must(err)
				}
				if c.link && !c.old {
					r.end("b", "codec-9")
				}
				own("codec-1", "on")
				r.look()
				r.wantAlarm("it says nothing now", c.open)
			})
		}
	}
}

// A calculated value that reads its input by place, over an outlet of its own and one a
// link gave it. The list is shorter when that link ends, so the value is over. It is
// kept while another outlet is gone for a reason of its own.
func TestACalculatedValueOverInstancesEndsWithTheLinkedOne(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		key, calc string
	}{{"power-state", `n[1] == "off" ? 1.0 : 0.0`}, {"participant-count", `n[1] > 50 ? 1.0 : 0.0`}} {
		for _, other := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/another is gone=%v", c.key, other), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.calcAlarmAt(endedCase{key: c.key, calc: c.calc}, "")
				if other { // outlet 9, read by an endpoint that is deleted
					_, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('snmp','snmp',$1::uuid,'{}'::jsonb)`, r.ids["codec-1"])
					r.must(err)
					r.soon()
					_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(),
						Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-1"], Key: "power-state", Value: "on", Source: "snmp", Instance: "9", TS: r.at.Add(-100 * time.Millisecond)}},
						Metrics:    []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-1"], Key: "participant-count", Value: 2, Source: "snmp", Instance: "9", TS: r.at.Add(-100 * time.Millisecond)}}})
					r.must(err)
				}
				r.soon()
				r.own("codec-1", "1", "on", 2)
				report := func(at time.Time) {
					r.must(landRecordsAt(r.ctx, r.gw, r.ids["cloud"], "cloud", r.next(), "3", []sent{{"a", "off", 90, at}}))
				}
				report(r.hour(0))
				r.hand("a", "codec-1")
				r.soon()
				report(r.at.Add(-100 * time.Millisecond))
				r.settled()
				r.wantAlarm("a is linked", true)
				if other {
					_, err := r.conn.Exec(r.ctx, `delete from endpoint where component = $1::uuid`, r.ids["codec-1"])
					r.must(err)
				}
				r.unlink("a")
				if other {
					r.wantAlarm("outlet 9 is gone too", true)
					return
				}
				r.wantEnded("1 is left")
			})
		}
	}
}

// says gives the room a value of its own.
func (r *endedRig) says(count float64) {
	r.t.Helper()
	r.soon()
	r.must(r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: "room",
		Key: "participant-count", Value: count, Source: "test", TS: r.at}}))
	r.settled()
}

// A rule is evaluated again on what is left when a link ends: it closes, stays
// open, or goes on as it would have, and never opens for want of the value.
func TestASystemRuleIsEvaluatedOnWhatIsLeft(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		fire, clear string
		count       float64
		before      bool
		after       bool
		reason      string
	}{
		"both needed":                 {`system["participant-count"] > 50 && system["power-state"] == "off"`, "", 90, true, false, "link_ended"},
		"the other one holds it":      {`system["participant-count"] > 50 || system["power-state"] == "off"`, "", 90, true, true, "open"},
		"the other one does not":      {`system["participant-count"] > 50 || system["power-state"] == "off"`, "", 2, true, false, "link_ended"},
		"a clear that needs it":       {`system["participant-count"] > 50 && system["power-state"] == "off"`, `system["power-state"] == "on"`, 90, true, false, "link_ended"},
		"not good is not bad":         {`system["participant-count"] > 50 && system["power-state"] != "off"`, "", 90, false, false, ""},
		"nothing is not not good":     {`system["participant-count"] > 50 && not (system["power-state"] == "off")`, "", 90, false, false, ""},
		"nothing is not an empty one": {`system["participant-count"] > 50 && system["power-state"] == ""`, "", 90, false, false, ""},
	} {
		for _, one := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/one=%v", name, one), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.one = one
				fire := c.fire
				spec := storage.SystemEventRuleSpec{Name: "room-in-trouble", FireCriteria: &fire, Severity: ptrStr("high"), FireEventType: ptrStr("rule-fired"),
					Message: ptrStr("Trouble"), BindSystem: "room", ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}
				if c.clear != "" {
					spec.ClearCriteria = &c.clear
				}
				_, err := r.gw.CreateSystemEventRule(r.ctx, "", spec, all)
				r.must(err)
				r.link(true, sent{record: "a", state: "off"})
				r.says(c.count)
				r.onSystem("a is linked", c.before)
				r.unlink("a")
				r.onSystem("nothing is linked", c.after)
				if c.reason != "" {
					r.closedAs(c.reason)
				}
				if c.after {
					r.says(2)
					r.onSystem("the other one is well", false)
					r.closedAs("resolved")
					r.says(90)
					r.onSystem("the other one is bad again", true)
				}
			})
		}
	}
}

// A value that no link took away holds a rule, as it always has, though another one
// the rule reads was removed.
func TestAValueMissingForAnotherReasonStillHoldsARule(t *testing.T) {
	t.Parallel()
	for name, removed := range map[string]bool{"nothing removed": false, "another one removed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "headroom", DataType: "float"})
			r.must(err)
			headroom := func() {
				r.soon()
				r.must(r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: "room",
					Key: "headroom", Value: 2, Source: "test", TS: r.at}}))
				r.settled()
			}
			r.down()
			r.systemAlarm("room", `any(members, .alarm_effect == "outage") || system["power-state"] == "off" || system["headroom"] < 1`)
			r.link(true, sent{record: "a", state: "off"})
			headroom()
			r.onSystem("codec-2 is down", true)
			// Its own value goes, and no link had to do with it.
			_, err = r.conn.Exec(r.ctx, `delete from metric_series where owner_id = $1::uuid and upstream_component_id is null`, r.ids["room"])
			r.must(err)
			if removed {
				r.unlink("a")
			}
			r.up()
			r.onSystem("its own value is missing", true)
			headroom()
			r.onSystem("its own value is back", !removed)
		})
	}
}

// A removed value that something else gave again is not removed any more. When that
// goes missing in turn, no link took it.
func TestAValueThatCameBackIsNotRemoved(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	r.systemAlarm("room", `system["participant-count"] > 50`)
	r.link(true, troubled("a"))
	r.unlink("a")
	r.closedAs("link_ended")
	r.says(90)
	r.onSystem("the room says so itself", true)
	if n := r.count(`select count(*) from value_lost v join metric_type m on m.id = v.metric_type_id where m.name = 'participant-count'`); n != 0 {
		t.Errorf("%d values are taken for removed, want none", n)
	}
	_, err := r.conn.Exec(r.ctx, `delete from metric_series where owner_id = $1::uuid and upstream_component_id is null`, r.ids["room"])
	r.must(err)
	_, err = r.conn.Exec(r.ctx, `insert into system_event_rule_due (system_id) values ($1::uuid) on conflict do nothing`, r.ids["room"])
	r.must(err)
	r.settled()
	r.onSystem("it is missing, and no link took it", true)
}

// A calculated value goes on without an input that was removed when it can, and is
// over when it can't.
func TestACalculatedValueGoesOnWithoutARemovedInput(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		expr string
		open bool
	}{
		"what is left decides":   {`any(n, # > 50) || any(s, # == "off") ? 1.0 : 0.0`, true},
		"it needs the removed":   {`any(n, # > 50) && any(s, # == "off") ? 1.0 : 0.0`, false},
		"left alone, it is well": {`any(n, # > 500) || any(s, # == "off") ? 1.0 : 0.0`, false},
	} {
		for _, text := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/text=%v", name, text), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				// A number is worked out in a batch, and text one component at a time.
				expr, fire := c.expr, `value > 0`
				var err error
				if text {
					expr, fire = strings.Replace(expr, "1.0 : 0.0", `"bad" : "good"`, 1), `value == "bad"`
					_, err = r.gw.CreatePropertyType(r.ctx, "", storage.PropertyTypeSpec{Name: "trouble", DataType: "string"})
				} else {
					_, err = r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
				}
				r.must(err)
				_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerComponent,
					Inputs: []rules.CalcInput{{Alias: "n", Key: "participant-count"}, {Alias: "s", Key: "power-state"}}, Reduce: rules.CalcReduce{Expr: expr}, OutputKey: "trouble"}, all)
				r.must(err)
				_, err = r.gw.BindCalcRuleUnfit(r.ctx, "component", "trouble", storage.CalcRulePoint{Component: "codec-1"}, storage.CalcRuleOverrides{})
				r.must(err)
				_, err = r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "in-trouble", SampleKey: "trouble", Fire: exprCriteria(fire), Severity: "high", FireEventType: "rule-fired"}, all)
				r.must(err)
				bindComponents(t, r.gw, "in-trouble", "codec-1")
				own := func(v float64) {
					r.soon()
					r.must(r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-1"],
						Key: "participant-count", Value: v, Source: "test", TS: r.at}}))
					r.settled()
				}
				r.link(false, sent{record: "a", state: "off"})
				own(90)
				r.wantAlarm("a is linked", true)
				r.unlink("a")
				r.wantAlarm("a's state is gone", c.open)
				if c.open {
					own(2)
					r.wantAlarm("what is left is well", false)
				}
			})
		}
	}
}

// An input that still had a value after a link took one of its values did not go with
// that link. When the rest goes later, it is a removal only if a link took that too.
func TestAnOldLossIsNotBlamedForALaterGap(t *testing.T) {
	t.Parallel()
	const component, system = "another instance", "another member"
	for _, c := range []struct{ name, key, expr string }{
		{"property", "power-state", `any(n, # == "off") ? 1.0 : 0.0`},
		{"metric", "participant-count", `any(n, # > 50) ? 1.0 : 0.0`},
	} {
		for _, left := range []string{component, system} {
			for _, linked := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/linked=%v", c.name, left, linked), func(t *testing.T) {
					t.Parallel()
					r := newEndedRig(t)
					in := rules.CalcInput{Alias: "n", Key: c.key}
					report := func(record, instance string) {
						r.soon()
						r.must(landRecordsAt(r.ctx, r.gw, r.ids["cloud"], "cloud", r.next(), instance, []sent{{record, "off", 90, r.at.Add(-100 * time.Millisecond)}}))
					}
					on, at, second := "codec-1", "1", "codec-1"
					if left == system {
						on, at, second = "codec-2", "", "codec-2"
						_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
						r.must(err)
						for _, m := range []string{"codec-1", "codec-2"} {
							r.must(r.gw.AssignSlot(r.ctx, "", "room", "seat", m, all, all, all, all))
						}
						_, err = r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
						r.must(err)
						_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerSystem,
							Inputs: []rules.CalcInput{in}, Reduce: rules.CalcReduce{Expr: c.expr}, OutputKey: "trouble"}, all)
						r.must(err)
						r.must(r.gw.BindCalcRuleEverywhere(r.ctx, rules.OwnerSystem, "trouble"))
						r.systemAlarm("room", `system["trouble"] > 0`)
					} else {
						r.calcAlarmOn(c.expr, in)
					}
					for record, x := range map[string]struct{ component, instance string }{"a": {"codec-1", "3"}, "b": {second, at}} {
						if left == system && record == "a" {
							x.instance = ""
						}
						if record == "b" && !linked {
							r.soon()
							r.own(on, at, "off", 90)
							continue
						}
						r.must(landRecordsAt(r.ctx, r.gw, r.ids["cloud"], "cloud", r.next(), x.instance, []sent{{record, "off", 90, r.hour(0)}}))
						r.hand(record, x.component)
						report(record, x.instance)
					}
					r.settled()
					open := func(when string, want int) {
						t.Helper()
						if n := r.alarms(); n != want {
							t.Errorf("%s: %d open alarms, want %d", when, n, want)
						}
					}
					open("both have it", 1)
					r.unlink("a")
					open("one is left", 1)
					// The clock stands still here, so the loss is moved to before what looked at it.
					_, err := r.conn.Exec(r.ctx, `update value_lost set lost_at = lost_at - interval '1 second'`)
					r.must(err)
					if linked {
						r.unlink("b")
						r.wantEnded("both were removed")
						return
					}
					// It goes, and no link had to do with it.
					for _, sql := range []string{`delete from property where component_id = $1::uuid`, `delete from metric_series where owner_id = $1::uuid and provenance = 'observed'`} {
						_, err := r.conn.Exec(r.ctx, sql, r.ids[on])
						r.must(err)
					}
					_, err = r.conn.Exec(r.ctx, `with c as (insert into component_calc_rule_pending (rule_id, component_id, eval_key) select rule_id, component_id, '' from component_calc_rule_state on conflict do nothing)
						insert into system_calc_rule_pending (rule_id, system_id) select rule_id, system_id from system_calc_rule_state on conflict do nothing`)
					r.must(err)
					r.settled()
					open("the rest went for another reason", 1)
				})
			}
		}
	}
}

// What a window or a sum over days reads counts as what is left too, beside an input
// that was removed.
func TestACalculatedValueGoesOnWithItsWindow(t *testing.T) {
	t.Parallel()
	for name, left := range map[string]struct {
		in    rules.CalcInput
		reads string
	}{
		"window": {rules.CalcInput{Alias: "n", Key: "participant-count", Window: 3600}, `any(n, .value > 50)`},
		"fold":   {rules.CalcInput{Alias: "n", Key: "participant-count", WindowExpr: "last_30d", Fold: "max"}, `n > 50`},
	} {
		for op, open := range map[string]bool{"||": true, "&&": false} {
			t.Run(name+"/"+op, func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.calcAlarmOn(left.reads+" "+op+` any(s, # == "off") ? 1.0 : 0.0`, left.in, rules.CalcInput{Alias: "s", Key: "power-state"})
				r.link(false, sent{record: "a", state: "off"})
				r.soon()
				r.must(r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-1"],
					Key: "participant-count", Value: 90, Source: "test", TS: r.at}}))
				r.settled()
				r.wantAlarm("a is linked", true)
				r.unlink("a")
				if open {
					r.wantAlarm("what is left still trips", true)
				} else {
					r.wantEnded("it needs what is gone")
				}
				if n := r.count(`select count(*) from component_calc_rule_state where value is null`); open && n != 0 {
					t.Errorf("%d values were not worked out on what is left, want 0", n)
				}
			})
		}
	}
}

// A rule over a list of components leaves out one whose link ended, and works from
// the rest. It may close an alarm, keep it, or open one.
func TestARuleOverAListLeavesOutAnUnlinkedComponent(t *testing.T) {
	t.Parallel()
	type counts [3]float64 // what codec-1, codec-2 and codec-3 say; codec-3 is unlinked
	const off = `#["power-state"] == "off"`
	for name, c := range map[string]struct {
		fire, clear   string
		says          counts
		before, after bool
		reason        string
	}{
		"average goes down": {`sum(LIST, #["participant-count"]) / len(LIST) > 50`, "", counts{2, 2, 200}, true, false, "link_ended"},
		"average goes up":   {`sum(LIST, #["participant-count"]) / len(LIST) > 50`, "", counts{90, 90, -90}, false, true, "open"},
		"count opens":       {`count(LIST, #["power-state"] == "on") < 3`, "", counts{2, 2, 2}, false, true, "open"},
		"count closes":      {`count(LIST, ` + off + `) > 0`, "", counts{2, 2, 90}, true, false, "link_ended"},
		"any closes":        {`any(LIST, ` + off + `)`, "", counts{2, 2, 90}, true, false, "link_ended"},
		"any stays":         {`any(LIST, ` + off + `)`, "", counts{90, 2, 90}, true, true, "open"},
		"all stays":         {`all(LIST, ` + off + `)`, "", counts{90, 90, 90}, true, true, "open"},
		"all opens":         {`all(LIST, ` + off + `)`, "", counts{90, 90, 2}, false, true, "open"},
		"a clear over it":   {`any(LIST, ` + off + `)`, `all(LIST, #["power-state"] == "on")`, counts{2, 2, 90}, true, false, "link_ended"},
	} {
		for list, one := range map[string]bool{"slot.seat.members": false, "members": true} {
			t.Run(name+"/"+list, func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.one = one
				r.seats(c.says[:]...)
				fire, clear := strings.ReplaceAll(c.fire, "LIST", list), strings.ReplaceAll(c.clear, "LIST", list)
				spec := storage.SystemEventRuleSpec{Name: "room-in-trouble", FireCriteria: &fire, Severity: ptrStr("high"), FireEventType: ptrStr("rule-fired"),
					Message: ptrStr("Trouble"), BindSystem: "room", ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}
				if clear != "" {
					spec.ClearCriteria = &clear
				}
				_, err := r.gw.CreateSystemEventRule(r.ctx, "", spec, all)
				r.must(err)
				r.settled()
				r.onSystem("all are linked", c.before)
				r.unlink("codec-3")
				r.onSystem("codec-3 is unlinked", c.after)
				r.closedAs(c.reason)
				if name == "any stays" {
					r.soon()
					r.sends("cloud", sent{"codec-1", "on", 2, r.at})
					r.settled()
					r.onSystem("codec-1 is well again", false)
					r.closedAs("resolved")
				}
			})
		}
	}
}

// One component's link ends while another is down. The alarm is about the one that
// is down, so it stays, and closes when that one recovers.
func TestAListsAlarmStaysWhileAnotherMemberIsDown(t *testing.T) {
	t.Parallel()
	for _, list := range []string{"slot.seat.members", "members"} {
		t.Run(list, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			r.seats(2, 2, 90)
			// codec-2 is down by its own word, on a key the rule does not read.
			_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "is-down", SampleKey: "participant-count", Fire: exprCriteria(`value > 500`),
				Severity: "disaster", FireEventType: "rule-fired"}, all)
			r.must(err)
			bindComponents(t, r.gw, "is-down", "codec-2")
			count := func(v float64) {
				r.soon()
				r.sends("cloud", sent{"codec-2", "on", v, r.at})
				r.settled()
			}
			count(900)
			r.systemAlarm("room", strings.ReplaceAll(`any(LIST, .alarm_effect == "outage") || any(LIST, #["power-state"] == "off")`, "LIST", list))
			r.settled()
			r.onSystem("codec-2 is down and codec-3 is off", true)
			r.unlink("codec-3")
			r.onSystem("codec-2 is still down", true)
			count(2)
			r.onSystem("codec-2 is up again", false)
			r.closedAs("resolved")
		})
	}
}

// A rule can read one place in a list, and nobody is in it once a component is left
// out. Its alarm ends, and comes back with the link.
func TestAnAlarmEndsWhenNobodyIsLeftInItsPlace(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		fire, calc string
		says       []float64
	}{
		"the only one":                {`members[0]["power-state"] == "off"`, "", []float64{90}},
		"the second":                  {`members[1]["power-state"] == "off"`, "", []float64{2, 90}},
		"the second, or an outage":    {`members[1]["power-state"] == "off" || any(members, .alarm_effect == "outage")`, "", []float64{2, 90}},
		"the only one, worked out":    {`system["trouble"] > 50`, `members[0].value.n`, []float64{90}},
		"the second, worked out":      {`system["trouble"] > 50`, `members[1].value.n`, []float64{2, 90}},
		"the last, worked out":        {`system["trouble"] > 50`, `members[-1].value.n`, []float64{2, 90}},
		"the last by let, worked out": {`system["trouble"] > 50`, `let m = members[len(members) - 1]; m.value.n`, []float64{2, 90}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			r.seats(c.says...)
			if c.calc != "" {
				_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
				r.must(err)
				_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerSystem,
					Inputs: []rules.CalcInput{{Alias: "n", Key: "participant-count"}}, Reduce: rules.CalcReduce{Expr: c.calc}, OutputKey: "trouble"}, all)
				r.must(err)
				r.must(r.gw.BindCalcRuleEverywhere(r.ctx, rules.OwnerSystem, "trouble"))
			}
			r.systemAlarm("room", c.fire)
			r.settled()
			r.onSystem("all are linked", true)
			last := fmt.Sprintf("codec-%d", len(c.says))
			r.unlink(last)
			r.onSystem(last+" is unlinked", false)
			r.soon()
			r.hand(last, last)
			r.sends("cloud", sent{last, "off", 90, r.at})
			r.settled()
			r.onSystem(last+" is linked again", true)
		})
	}
}

// A list whose every component was unlinked is empty. Nothing in it is off, and no
// two of it are on.
func TestAListWithEveryComponentUnlinkedIsEmpty(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + endedLinksFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for fire, before := range map[string]bool{`any(LIST, #["power-state"] == "off")`: true, `count(LIST, #["power-state"] == "off") < 2`: false} {
		for list, upgrade := range map[string]bool{"slot.seat.members": true, "members": false} {
			t.Run(strings.ReplaceAll(fire, "LIST", list), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.seats(90, 90)
				r.systemAlarm("room", strings.ReplaceAll(fire, "LIST", list))
				r.settled()
				r.onSystem("both are off", before)
				if upgrade { // the old server ended both and wrote down no loss
					_, err := r.conn.Exec(r.ctx, `update manages_relationship set ended_at = now()`)
					r.must(err)
					_, err = r.conn.Exec(r.ctx, up)
					r.must(err)
					r.must(r.gw.SettleRecordValues(r.ctx))
					r.settled()
				} else {
					r.unlink("codec-1")
					r.unlink("codec-2")
				}
				r.onSystem("none is linked", !before)
			})
		}
	}
}

// seats fills the room's seat with codec-1 and so on, each linked to a record of its
// own name that reports a count, and that it is off when the count is over 50.
func (r *endedRig) seats(counts ...float64) {
	r.t.Helper()
	_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
	r.must(err)
	for i, n := range counts {
		name, state := fmt.Sprintf("codec-%d", i+1), "on"
		if n > 50 {
			state = "off"
		}
		r.must(r.gw.AssignSlot(r.ctx, "", "room", "seat", name, all, all, all, all))
		r.sends("cloud", sent{name, state, n, r.hour(0)})
		r.hand(name, name)
		r.soon()
		r.sends("cloud", sent{name, state, n, r.at.Add(-100 * time.Millisecond)})
	}
	r.settled()
}

// A rule reads one instance of a key, such as one outlet, and a record gives that one.
// Another instance still has a value when the link ends, which says nothing of this
// one: it was removed all the same.
func TestAnInstanceIsRemovedThoughAnotherOneIsLeft(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + endedLinksFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for _, c := range []struct{ name, key, slot, calc string }{
		{"property", "power-state", `slot.seat["power-state"]["3"] == "off"`, `any(n, # == "off") ? 1.0 : 0.0`},
		{"metric", "participant-count", `slot.seat["participant-count"]["3"] > 50`, `max(n) > 50 ? 1.0 : 0.0`},
	} {
		for _, how := range []string{"system rule", "system rule, one", "system rule, upgrade", "calculated value"} {
			t.Run(c.name+"/"+how, func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.one = how == "system rule, one"
				on := "codec-2"
				if how == "calculated value" {
					on = "codec-1"
					r.calcAlarmAt(endedCase{key: c.key, calc: c.calc}, "3")
				} else {
					_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
					r.must(err)
					r.must(r.gw.AssignSlot(r.ctx, "", "room", "seat", on, all, all, all, all))
					r.systemAlarm("room", c.slot)
				}
				own := func() {
					r.soon()
					r.own(on, "1", "on", 2)
				}
				own()
				report := func(at time.Time) {
					r.must(landRecordsAt(r.ctx, r.gw, r.ids["cloud"], "cloud", r.next(), "3", []sent{{"a", "off", 90, at}}))
				}
				report(r.hour(0))
				r.hand("a", on)
				r.soon()
				report(r.at.Add(-100 * time.Millisecond))
				r.settled()
				r.wantAlarm("a is linked", true)
				if how == "system rule, upgrade" {
					_, err := r.conn.Exec(r.ctx, `update manages_relationship set ended_at = now()`)
					r.must(err)
					_, err = r.conn.Exec(r.ctx, up)
					r.must(err)
					r.must(r.gw.SettleRecordValues(r.ctx))
					r.settled()
				} else {
					r.unlink("a")
				}
				r.wantEnded("3 is gone and 1 is left")
				own()
				r.settled()
				if n := r.count(`select count(*) from value_lost where instance = '3' and ended_through is null`); n != 2 {
					t.Errorf("%d values of 3 are taken for removed once 1 is read again, want 2", n)
				}
			})
		}
	}
}

// A calc rule passes over what a deleted endpoint once read too, new or old, when the
// record that was linked since then leaves. That reading is no value come back.
func TestADeletedEndpointsReadingHoldsUpNoCalculatedValue(t *testing.T) {
	t.Parallel()
	for _, c := range endedCases {
		for name, age := range map[string]time.Duration{"new": 0, "old": 3 * time.Hour} {
			for _, how := range []string{"ended", "deleted"} {
				t.Run(c.name+"/"+name+"/"+how, func(t *testing.T) {
					t.Parallel()
					r := newEndedRig(t)
					r.calcAlarm(c)
					_, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('snmp','snmp',$1::uuid,'{}'::jsonb)`, r.ids["codec-1"])
					r.must(err)
					_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(),
						Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-1"], Key: "power-state", Value: "on", Source: "snmp", TS: r.hour(0).Add(-age)}},
						Metrics:    []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-1"], Key: "participant-count", Value: 2, Source: "snmp", TS: r.hour(0).Add(-age)}}})
					r.must(err)
					_, err = r.conn.Exec(r.ctx, `delete from endpoint where component = $1::uuid`, r.ids["codec-1"])
					r.must(err)
					r.link(false, troubled("a"))
					r.wantAlarm("a is linked", true)
					if how == "ended" {
						r.unlink("a")
					} else {
						r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
						r.settled()
					}
					r.wantEnded("nothing is linked")
					if n := r.count(`select count(*) from value_lost where property_type_id = (select id from property_type where name = 'power-state')`); n != 1 {
						t.Errorf("%d power states are taken for removed, want 1", n)
					}
				})
			}
		}
	}
}

// Two services give one owner the same value, and both links go at the same moment:
// each is ended, or goes with its service. Neither write sees the other's, so each
// could take the value for one the other link still gives. One of them must see that
// nothing is left.
func TestTwoLinksGoneAtOnceLeaveNoAlarm(t *testing.T) {
	t.Parallel()
	for i, deletes := range []int{0, 0, 1, 2} {
		system := i%2 == 1
		for _, c := range endedCases {
			t.Run(fmt.Sprintf("%s/system=%v/deletes=%d", c.name, system, deletes), func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.startRig.at("ucc", "platform", "")
				kind, owner := "component", "codec-1"
				if system {
					kind, owner = "system", "room"
					r.systemAlarm("room", c.system)
				} else {
					r.calcAlarm(c)
				}
				var acts []func() error
				for i, service := range []string{"cloud", "ucc"} {
					record := fmt.Sprintf("d%d", i)
					r.sends(service, sent{record, "idle", 1, r.hour(0)})
					rel, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: service, DownstreamKind: kind,
						Downstream: owner, Key: "ucc-device-id", Value: record}, allRelScopes())
					r.must(err)
					acts = append(acts, func() error {
						if i < deletes {
							return r.gw.DeleteComponent(r.ctx, "", service, all, all, storage.Edits{Components: all, Systems: all})
						}
						return r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes())
					})
					r.soon()
					r.sends(service, sent{record, "off", 90, r.at.Add(-100 * time.Millisecond)})
				}
				r.settled()
				r.wantAlarm("both are linked", true)
				// Each writes an audit row, so both are held at once.
				release := r.blockedBy(`lock table audit_log in exclusive mode`, func() error {
					errs := make(chan error, 2)
					for _, act := range acts {
						go func() { errs <- act() }()
					}
					return errors.Join(<-errs, <-errs)
				})
				r.inFlight(2)
				r.must(release())
				r.settled()
				r.wantEnded("both links are gone")
			})
		}
	}
}

// One link of an owner ends at the moment another that gives the same value is made.
// The value stands, so whichever goes first, nothing is written down as lost.
func TestALinkMadeAsAnotherEndsLosesNothing(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	r.startRig.at("ucc", "platform", "")
	r.sends("cloud", sent{"d0", "off", 90, r.hour(0)})
	r.sends("ucc", sent{"d1", "off", 90, r.hour(0)})
	rel := r.hand("d0", "codec-1")
	release := r.blockedBy(`lock table audit_log in exclusive mode`, func() error {
		errs := make(chan error, 2)
		go func() { errs <- r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes()) }()
		go func() {
			_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "ucc", DownstreamKind: "component",
				Downstream: "codec-1", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
			errs <- err
		}()
		return errors.Join(<-errs, <-errs)
	})
	r.inFlight(2)
	r.must(release())
	r.settled()
	if n := r.count(`select count(*) from value_lost`); n != 0 {
		t.Errorf("%d values are written down as lost, want none", n)
	}
}

// inFlight waits until n writes are held up at once.
func (r *endedRig) inFlight(n int) {
	r.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); r.count(`select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`) < n; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("%d writes were never in flight at once", n)
		}
	}
}
