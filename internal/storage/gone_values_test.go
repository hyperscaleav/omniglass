package storage_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A value is gone when the endpoint that read it is deleted, or its driver no
// longer reads it (#4547). An alarm that stood only on it closes; one that
// still trips on what is left stays open.

const goneDriverSpec = `{"version":1,"transport":"http","inputs":[{"name":"host","kind":"string","required":true}],
	"polls":[{"name":"status","schedule":{"every":"30s"},"request":{"path":"/s"},"emits":[{"name":"participant-count","extract":{"jsonpath":"n"}},{"name":"power-state","extract":{"jsonpath":"p"}}]}]}`

// goneDriverDropped is goneDriverSpec reading neither value.
const goneDriverDropped = `{"version":1,"transport":"http","inputs":[{"name":"host","kind":"string","required":true}],
	"polls":[{"name":"status","schedule":{"every":"30s"},"request":{"path":"/s"},"emits":[{"name":"fan-speed","extract":{"jsonpath":"n"}}]}]}`

var goneReaders = []string{"event rule", "component calculated value", "system rule", "system calculated value"}

// goneRule gives codec-2 an alarm that reads a value of the case's kind.
func (r *endedRig) goneRule(reader string, c endedCase) {
	r.t.Helper()
	trips := map[string]string{"property": `value == "off"`, "metric": `value > 50`}[c.name]
	member := map[string]string{"property": `any(members, #["power-state"] == "off")`, "metric": `any(members, #["participant-count"] > 50)`}[c.name]
	calc := func(kind string) {
		_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
		r.must(err)
		_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: kind,
			Inputs: []rules.CalcInput{{Alias: "n", Key: c.key}}, Reduce: rules.CalcReduce{Expr: c.calc}, OutputKey: "trouble"}, all)
		r.must(err)
	}
	onComponent := func(key, fire string) {
		_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "in-trouble", SampleKey: key, Fire: exprCriteria(fire), Severity: "high", FireEventType: "rule-fired"}, all)
		r.must(err)
		bindComponents(r.t, r.gw, "in-trouble", "codec-2")
	}
	switch reader {
	case "event rule":
		onComponent(c.key, trips)
	case "component calculated value":
		calc(rules.OwnerComponent)
		_, err := r.gw.BindCalcRuleUnfit(r.ctx, "component", "trouble", storage.CalcRulePoint{Component: "codec-2"}, storage.CalcRuleOverrides{})
		r.must(err)
		onComponent("trouble", `value > 0`)
	case "system rule":
		r.systemAlarm("room", member)
	case "system calculated value":
		_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
		r.must(err)
		r.must(r.gw.AssignSlot(r.ctx, "", "room", "seat", "codec-2", all, all, all, all))
		calc(rules.OwnerSystem)
		_, err = r.gw.BindCalcRuleUnfit(r.ctx, "system", "trouble", storage.CalcRulePoint{System: "room"}, storage.CalcRuleOverrides{})
		r.must(err)
		r.systemAlarm("room", `system["trouble"] > 0`)
	}
	r.settled()
}

// reads has a component report troubled values of both kinds from a source.
func (r *endedRig) reads(component, source string, count float64, state string) {
	r.t.Helper()
	r.soon()
	_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids[component], Key: "power-state", Value: state, Source: source, TS: r.at}},
		Metrics:    []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids[component], Key: "participant-count", Value: count, Source: source, TS: r.at}}})
	r.must(err)
	r.settled()
}

// wantOpen counts the open alarms of the rules of goneRule.
func (r *endedRig) wantOpen(when string, want int) {
	r.t.Helper()
	if got := r.count(`select count(*) from alarm a where a.cleared_at is null and (a.raised_by_rule_id in (select id from component_event_rule where name = 'in-trouble')
		or a.system_event_rule_id in (select id from system_event_rule where name = 'room-in-trouble'))`); got != want {
		r.t.Errorf("%s: %d open alarms, want %d", when, got, want)
	}
}

// wantCleared says why the alarms of goneRule closed. Only an event alarm on the
// value itself names why the value went (onValue). One on a calculated value, and
// a system's, close by their own path, as link_ended.
func (r *endedRig) wantCleared(reader, onValue string) {
	r.t.Helper()
	want := storage.ClearReasonLinkEnded
	if reader == "event rule" {
		want = onValue
	}
	var got string
	r.must(r.conn.QueryRow(r.ctx, `select coalesce(string_agg(distinct coalesce(cleared_reason, ''), ','), '') from alarm a
		where a.cleared_at is not null and (a.raised_by_rule_id in (select id from component_event_rule where name = 'in-trouble')
			or a.system_event_rule_id in (select id from system_event_rule where name = 'room-in-trouble'))`).Scan(&got))
	if got != want {
		r.t.Errorf("cleared_reason %q, want %q", got, want)
	}
}

func eachGone(t *testing.T, run func(t *testing.T, r *endedRig, reader string, c endedCase)) {
	t.Helper()
	for _, c := range endedCases {
		for _, reader := range goneReaders {
			t.Run(reader+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				run(t, newEndedRig(t), reader, c)
			})
		}
	}
}

// snmp gives a component an endpoint with no driver.
func (r *endedRig) snmp(component string) {
	r.t.Helper()
	_, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('snmp', 'snmp', $1::uuid, '{}')`, r.ids[component])
	r.must(err)
}

func (r *endedRig) deleteSNMP(component string) {
	r.t.Helper()
	r.must(r.gw.DeleteEndpoint(r.ctx, "", component+"/snmp", all, all))
	r.settled()
}

// probed creates the driver and an endpoint of it on each component.
func (r *endedRig) probed(components ...string) *storage.Driver {
	r.t.Helper()
	drv, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "probe", Label: "Probe", Version: "1.0.0", Spec: []byte(goneDriverSpec)})
	r.must(err)
	_, err = r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-t"}, all, all)
	r.must(err)
	for _, c := range components {
		name, node := "probe", "edge-t"
		_, err = r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &c, Outpost: &node, Choice: storage.AnyOutpost,
			Inputs: map[string]string{"host": "10.0.0.1"}}, all)
		r.must(err)
	}
	return drv
}

func (r *endedRig) editDriver(id, spec string) {
	r.t.Helper()
	_, err := r.gw.UpdateDriver(r.ctx, "", id, storage.DriverPatch{Spec: []byte(spec)})
	r.must(err)
	r.settled()
}

func TestDeletingAnEndpointClosesWhatStoodOnItsValues(t *testing.T) {
	t.Parallel()
	eachGone(t, func(t *testing.T, r *endedRig, reader string, c endedCase) {
		r.snmp("codec-2")
		r.goneRule(reader, c)
		r.reads("codec-2", "snmp", 90, "off")
		r.wantOpen("read", 1)
		r.deleteSNMP("codec-2")
		r.wantOpen("endpoint deleted", 0)
		r.wantCleared(reader, storage.ClearReasonEndpointGone)
	})
}

func TestADriverThatStopsReadingAValueClosesWhatStoodOnIt(t *testing.T) {
	t.Parallel()
	eachGone(t, func(t *testing.T, r *endedRig, reader string, c endedCase) {
		drv := r.probed("codec-2")
		r.goneRule(reader, c)
		r.reads("codec-2", "http", 90, "off")
		r.wantOpen("read", 1)
		r.editDriver(drv.ID, goneDriverDropped)
		r.wantOpen("the driver dropped the values", 0)
		r.wantCleared(reader, storage.ClearReasonDriverChanged)
		r.editDriver(drv.ID, goneDriverSpec)
		r.wantOpen("the driver reads them again", 1)
	})
}

// An edit that keeps every value read, as an endpoint that only stopped
// answering, takes nothing away.
func TestADriverEditThatKeepsItsValuesClosesNothing(t *testing.T) {
	t.Parallel()
	eachGone(t, func(t *testing.T, r *endedRig, reader string, c endedCase) {
		drv := r.probed("codec-2")
		r.goneRule(reader, c)
		r.reads("codec-2", "http", 90, "off")
		r.editDriver(drv.ID, strings.Replace(goneDriverSpec, `"30s"`, `"60s"`, 1))
		r.wantOpen("polled less often", 1)
	})
}

// Every component of the driver, more than one pass takes at a time, and a
// server that stops right after the save: the work is written down, and the
// next pass does it.
func TestADriverEditReachesEveryComponentAfterAStop(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	var components []string
	for i := range 45 {
		name := fmt.Sprintf("panel-%02d", i)
		r.matchRig.at(name, "", "")
		components = append(components, name)
	}
	drv := r.probed(components...)
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "in-trouble", SampleKey: "participant-count",
		Fire: exprCriteria(`value > 50`), Severity: "high", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(t, r.gw, "in-trouble", components...)
	for _, c := range components {
		r.reads(c, "http", 90, "off")
	}
	r.wantOpen("read", len(components))
	storage.ExportStopRecordValues(r.gw)
	_, err = r.gw.UpdateDriver(r.ctx, "", drv.ID, storage.DriverPatch{Spec: []byte(goneDriverDropped)})
	r.must(err)
	r.wantOpen("saved, nothing evaluated yet", len(components))
	r.settled()
	r.wantOpen("the next pass", 0)
}

func TestWritesThatTakeNoValueAway(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	drv := r.probed("codec-2")
	r.goneRule("event rule", endedCases[1])
	r.reads("codec-2", "http", 90, "off")

	// A driver with an endpoint attached is not deleted.
	if err := r.gw.DeleteDriver(r.ctx, "", drv.ID); err == nil {
		t.Error("deleted a driver that an endpoint is attached through")
	}
	// Nor is a product that a component is made of. Moving the product to
	// another driver leaves the endpoints on the driver they have.
	made, err := r.gw.CreateProduct(r.ctx, "", storage.Product{Name: "own-panel", Label: "Own panel", DriverID: &drv.ID})
	r.must(err)
	_, err = r.conn.Exec(r.ctx, `update component set product_id = $1::uuid where id = $2::uuid`, made.ID, r.ids["codec-2"])
	r.must(err)
	if err := r.gw.DeleteProduct(r.ctx, "", made.ID); err == nil {
		t.Error("deleted a product that a component is made of")
	}
	other, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "other", Label: "Other", Version: "1.0.0", Spec: []byte(goneDriverDropped)})
	r.must(err)
	_, err = r.gw.UpdateProduct(r.ctx, "", made.ID, storage.ProductPatch{DriverID: &other.ID})
	r.must(err)
	r.settled()
	r.wantOpen("after the refused deletes and the product edit", 1)
}

// A value a service polls about another component is gone with the service's
// endpoint too.
func TestDeletingAServicesEndpointClosesWhatItSaidOfOthers(t *testing.T) {
	t.Parallel()
	for _, c := range endedCases {
		for _, reader := range []string{"event rule", "component calculated value", "system rule"} {
			t.Run(reader+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				r := newEndedRig(t)
				r.snmp("cloud")
				r.goneRule(reader, c)
				r.sends("cloud", sent{record: "r2", at: r.hour(0)})
				r.hand("r2", "codec-2")
				r.polled("r2", "off", 90)
				r.wantOpen("read", 1)
				r.deleteSNMP("cloud")
				r.wantOpen("endpoint deleted", 0)
			})
		}
	}
}

// polled lands what the service cloud read of a record over its snmp endpoint.
func (r *endedRig) polled(record, state string, count float64) {
	r.t.Helper()
	r.soon()
	k := storage.IdentityKey{Key: "ucc-device-id", Value: record}
	res, err := r.gw.ResolveRecordOwners(r.ctx, map[string][]storage.IdentityKey{r.ids["cloud"]: {k}})
	r.must(err)
	o, ref := res[r.ids["cloud"]].Owners[k], recordOf(res[r.ids["cloud"]], k)
	_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
		Writer: storage.FanoutWriter(r.ids["cloud"]), Relationships: []string{o.RelationshipID},
		Metrics:    []storage.MetricSampleWrite{{OwnerKind: o.Kind, OwnerID: o.ID, Key: "participant-count", Value: count, Source: "cloud/snmp", TS: r.at, Record: ref}},
		Properties: []storage.PropertySampleWrite{{OwnerKind: o.Kind, OwnerID: o.ID, Key: "power-state", Value: state, Source: "cloud/snmp", TS: r.at, Record: ref}},
	}})
	r.must(err)
	r.settled()
}

// An alarm that still trips on what is left stays open.
func TestAnAlarmWithAnotherSourceStaysOpen(t *testing.T) {
	t.Parallel()
	eachGone(t, func(t *testing.T, r *endedRig, reader string, c endedCase) {
		r.snmp("codec-2")
		r.goneRule(reader, c)
		r.reads("codec-2", "snmp", 90, "off")
		r.reads("codec-2", "feed", 91, "off")
		r.wantOpen("read", 1)
		r.deleteSNMP("codec-2")
		r.wantOpen("the other source still says so", 1)
	})
}

// A boot that upgrades a shipped driver is a driver edit too.
func TestAShippedDriverUpgradeThatDropsAValueClosesWhatStoodOnIt(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	shipped := storage.Driver{Name: "probe", Official: true, Label: "Probe", Version: "1.0.0", Spec: []byte(goneDriverSpec)}
	r.must(r.gw.UpsertDriver(r.ctx, shipped))
	_, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-t"}, all, all)
	r.must(err)
	name, node, comp := "probe", "edge-t", "codec-2"
	_, err = r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &comp, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.1"}}, all)
	r.must(err)
	r.goneRule("component calculated value", endedCases[1])
	r.reads("codec-2", "http", 90, "off")
	r.wantOpen("read", 1)
	shipped.Version, shipped.Spec = "2.0.0", []byte(goneDriverDropped)
	r.must(r.gw.UpsertDriver(r.ctx, shipped))
	r.settled()
	r.wantOpen("upgraded", 0)
}

// One component whose series another write holds does not keep the rest of a
// driver edit waiting, and is done once it is free.
func TestOneHeldComponentDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	components := []string{"codec-1", "codec-2", "codec-3"}
	drv := r.probed(components...)
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "in-trouble", SampleKey: "participant-count",
		Fire: exprCriteria(`value > 50`), Severity: "high", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(t, r.gw, "in-trouble", components...)
	for _, c := range components {
		r.reads(c, "http", 90, "off")
	}
	r.wantOpen("read", 3)
	var rule string
	r.must(r.conn.QueryRow(r.ctx, `select id::text from component_event_rule where name = 'in-trouble'`).Scan(&rule))
	held := connectDSN(t, r.dsn)
	lock := storage.ExportRuleSeriesLockKey(rule, r.ids["codec-2"], "")
	_, err = held.Exec(r.ctx, `select pg_advisory_lock(hashtextextended($1, 0))`, lock)
	r.must(err)
	storage.ExportStopRecordValues(r.gw)
	_, err = r.gw.UpdateDriver(r.ctx, "", drv.ID, storage.DriverPatch{Spec: []byte(goneDriverDropped)})
	r.must(err)
	r.must(r.gw.SettleRecordValues(r.ctx))
	r.wantOpen("one is held", 1)
	_, err = held.Exec(r.ctx, `select pg_advisory_unlock(hashtextextended($1, 0))`, lock)
	r.must(err)
	r.settled()
	r.wantOpen("free again", 0)
}

// An event rule on a missing row keeps its alarm too, though the rules look
// again at the component: after a driver edit that adds a value, and after
// another endpoint of the component is deleted.
func TestAnAlarmOnAMissingRowOutlivesOtherChanges(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 100, "f2": 1500}, "f1", "f2")
	wantOpen := func(when string) {
		t.Helper()
		for range 3 {
			if err := r.gw.SettleRecordValues(r.ctx); err != nil {
				t.Fatal(err)
			}
		}
		if a := r.alarm(t, "f2"); a.ClearedAt != nil {
			t.Errorf("%s: the alarm on f2 cleared, want it open", when)
		}
	}
	wantOpen("read")
	r.read(t, map[string]float64{"f1": 100}, "f1")
	wantOpen("the row is missing")
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: []byte(`{"version":1,"transport":"http","inputs":[{"name":"host","kind":"string","required":true}],
		"polls":[{"name":"fans","schedule":{"every":"30s"},"request":{"path":"/fans"},"records":"fans","row":"fan","instance":{"jsonpath":"id"},"emits":[{"name":"fan-speed","extract":{"jsonpath":"rpm"}}]},
		{"name":"other","schedule":{"every":"30s"},"request":{"path":"/o"},"emits":[{"name":"participant-count","extract":{"jsonpath":"n"}}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	wantOpen("the driver reads one more value")
	if _, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, params) values ('snmp', 'snmp', $1::uuid, '{}')`, r.comp); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.DeleteEndpoint(r.ctx, "", "rack-t/snmp", all, all); err != nil {
		t.Fatal(err)
	}
	wantOpen("another endpoint deleted")
}

// A table row the latest read did not list is missing, not gone: a driver edit
// that takes something else away leaves its alarm as it is.
func TestAMissingTableRowIsNotGone(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 100, "f2": 1500}, "f1", "f2")
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "n", Key: "fan-speed", Instance: "f2"}}, Reduce: rules.CalcReduce{Expr: "max(n) > 50 ? 1.0 : 0.0"}, OutputKey: "trouble"}, all)
	must(err)
	_, err = r.gw.BindCalcRuleUnfit(r.ctx, "component", "trouble", storage.CalcRulePoint{Component: "rack-t"}, storage.CalcRuleOverrides{})
	must(err)
	_, err = r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "in-trouble", SampleKey: "trouble", Fire: exprCriteria("value > 0"), Severity: "high", FireEventType: "rule-fired"}, all)
	must(err)
	bindComponents(t, r.gw, "in-trouble", "rack-t")
	wantOpen := func(when string) {
		t.Helper()
		for range 3 {
			must(r.gw.SettleRecordValues(r.ctx))
			_, err := r.gw.CalcTick(r.ctx)
			must(err)
		}
		if got := r.count(t, `select count(*) from alarm where cleared_at is null and component_id = $1::uuid`); got != 1 {
			t.Errorf("%s: %d open alarms, want 1", when, got)
		}
	}
	wantOpen("read")
	r.read(t, map[string]float64{"f1": 100}, "f1")
	wantOpen("the row is missing")
	_, err = r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: []byte(`{"version":1,"transport":"http","inputs":[{"name":"host","kind":"string","required":true}],
		"polls":[{"name":"fans","schedule":{"every":"30s"},"request":{"path":"/fans"},"records":"fans","row":"fan","instance":{"jsonpath":"id"},"emits":[{"name":"fan-speed","extract":{"jsonpath":"rpm"}}]},
		{"name":"other","schedule":{"every":"30s"},"request":{"path":"/o"},"emits":[{"name":"participant-count","extract":{"jsonpath":"n"}}]}]}`)})
	must(err)
	wantOpen("the driver reads one more value")
}
