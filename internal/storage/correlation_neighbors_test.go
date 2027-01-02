package storage_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// What other components show, read live (#4578, ADR-4578): the reason an alarm
// is grouped by gets sharper as they are read, nobody is told again, and one that
// is shown not to be caused comes apart and is told.

// rack is a switch with a PDU and another component on it, and a display and a
// camera the PDU powers. Every one of them was read as answering an hour ago.
func newRack(t *testing.T, opts ...storage.Option) *causeRig {
	t.Helper()
	r := newCauseRig(t, opts...)
	for _, name := range []string{"core-1", "pdu-1", "peer-1", "tv-1", "cam-1"} {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.comps[name] = c.ID
		// A probe's readings are live only while their endpoint is there.
		if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &name, Params: []byte(`{"target":"127.0.0.1:1"}`)}, r.all); err != nil {
			t.Fatal(err)
		}
	}
	bindOfficialRules(t, r.gw, "generic-device")
	for _, e := range []struct{ dep, up, kind, port string }{
		{"pdu-1", "core-1", connection.KindNetworkLink, "p1"},
		{"peer-1", "core-1", connection.KindNetworkLink, "p2"},
		{"tv-1", "pdu-1", connection.KindPowerCord, "1"},
		{"cam-1", "pdu-1", connection.KindPowerCord, "2"},
	} {
		if _, err := storagetest.Connect(r.ctx, r.gw, "", e.dep, storagetest.Link{Upstream: e.up, Kind: e.kind, Port: e.port}, r.all); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"core-1", "pdu-1", "peer-1", "tv-1", "cam-1"} {
		r.answered(t, name, "up", time.Now().Add(-time.Hour))
	}
	return r
}

// answered lands one reading of comp's probe taken at ts, as its poll does: a
// value that holds is kept as one change and stamped as checked again.
func (r *causeRig) answered(t *testing.T, comp, value string, ts time.Time) {
	t.Helper()
	w := storage.OutpostWriter(comp, "tcp")
	res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: comp + value + ts.String(), Writer: w, Groups: []storage.IngestGroup{{TaskID: "poll", Writer: w,
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp, Key: "endpoint-reachable", Instance: "tcp", Value: value, TS: ts.UTC()}}}}})
	if err != nil || !res.Landed || len(res.Refused) > 0 {
		t.Fatalf("land %s %s: %+v, %v", comp, value, res, err)
	}
}

// stops has comp stop answering, noticed ago, and returns its alarm.
func (r *causeRig) stops(t *testing.T, comp string, ago time.Duration) *storage.Alarm {
	t.Helper()
	err := storage.ExportBindRule(r.ctx, r.gw, "reachability-lost", storage.EventRuleBindingSpec{Component: comp,
		Overrides: storage.EventRuleOverrides{FireSustain: new(time.Duration(0))}})
	if err != nil && !errors.Is(err, storage.ErrEventRuleBindingExists) {
		t.Fatal(err)
	}
	r.answered(t, comp, "down", time.Now().Add(-ago))
	r.sweep(t)
	return r.raisedBy(t, comp, "reachability-lost")
}

// reason is the rule a is grouped by and the component of its root, "" for one
// that stands alone.
func (r *causeRig) reason(t *testing.T, a *storage.Alarm) string {
	t.Helper()
	got := r.alarm(t, a.ComponentName, a.ID)
	if !got.Caused() || got.Cause == nil {
		return ""
	}
	return got.RootComponentName + " " + got.Cause.RuleName
}

func TestAReasonSharpensAsOtherComponentsAreRead(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	tv := r.stops(t, "tv-1", 30*time.Second)
	r.stops(t, "pdu-1", 30*time.Second)
	// The camera and the peer have not been read since.
	if got := r.reason(t, tv); got != "pdu-1 upstream-down" {
		t.Fatalf("as it opened: %q, want pdu-1 upstream-down", got)
	}
	cam := r.stops(t, "cam-1", 20*time.Second)
	r.answered(t, "peer-1", "up", time.Now())
	// Each is read again by its next poll.
	r.answered(t, "tv-1", "down", time.Now())
	r.answered(t, "cam-1", "down", time.Now())
	r.sweep(t)
	for name, a := range map[string]*storage.Alarm{"tv-1": tv, "cam-1": cam} {
		if got := r.reason(t, a); got != "pdu-1 upstream-power-lost" {
			t.Errorf("%s: %q, want pdu-1 upstream-power-lost", name, got)
		}
	}
	told := r.sent(t)
	if told[tv.ID] != 0 || told[cam.ID] != 0 {
		t.Errorf("the display was told %d times and the camera %d, want nobody told of either", told[tv.ID], told[cam.ID])
	}
	// Power returns. The camera answers first, and the reason stays as it was.
	r.answered(t, "cam-1", "up", time.Now())
	r.sweep(t)
	if got := r.reason(t, tv); got != "pdu-1 upstream-power-lost" {
		t.Errorf("as power returns: %q, want the reason kept", got)
	}
}

func TestOneStillAnsweringShowsThePDUIsNotTheCause(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	pdu := r.stops(t, "pdu-1", 30*time.Second)
	tv := r.stops(t, "tv-1", 30*time.Second)
	if got := r.reason(t, tv); got != "pdu-1 upstream-down" {
		t.Fatalf("as it opened: %q, want pdu-1 upstream-down", got)
	}
	r.answered(t, "cam-1", "up", time.Now())
	r.sweep(t)
	r.sweep(t)
	if got := r.reason(t, tv); got != "" {
		t.Errorf("the display is under %q, want it to stand alone: the camera on the same PDU answers", got)
	}
	told := r.sent(t)
	if told[tv.ID] == 0 || told[tv.ID] != told[pdu.ID] {
		t.Errorf("the display was told %d times and the PDU %d, want each told alike", told[tv.ID], told[pdu.ID])
	}
}

// The PDU lost its network and its switch with it: no reason says power.
func TestNothingSaysPowerWhenTheSwitchDies(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	core := r.stops(t, "core-1", 40*time.Second)
	var all []*storage.Alarm
	for _, name := range []string{"pdu-1", "peer-1", "tv-1", "cam-1"} {
		all = append(all, r.stops(t, name, 30*time.Second))
	}
	r.sweep(t)
	for _, a := range all {
		want := "core-1 upstream-network-lost"
		if a.ComponentName == "tv-1" || a.ComponentName == "cam-1" {
			want = "core-1 upstream-down"
		}
		if got := r.reason(t, a); got != want {
			t.Errorf("%s: %q, want %q", a.ComponentName, got, want)
		}
	}
	if got := r.reason(t, core); got != "" {
		t.Errorf("the switch is under %q", got)
	}
}

// A person's rule reads the same lists the shipped ones do. The preview says
// what switching it on would do to the alarms open now, and switched on for the
// alarms that open after, it is the one named.
func TestAPersonsOwnRuleReadsWhatOtherComponentsShow(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	r.enable(t, "upstream-power-lost", false)
	own := storage.CorrelationRuleSpec{Name: "own-power-lost", Label: "Own power lost",
		Event:        []storage.CorrelationEvent{reachEvent()},
		Related:      []storage.CorrelationRelated{{CorrelationEvent: reachEvent(), AlarmEffect: "outage"}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"ac_power"}},
		TimeLimit:    10 * time.Minute, Type: "caused_by",
		When: `any(related_event.component.downstream.power, .down) && all(related_event.component.downstream.power, .down) && any(related_event.component.upstream.network, any(.downstream.network, .answers))`}
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", own, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.stops(t, "pdu-1", 30*time.Second)
	tv := r.stops(t, "tv-1", 30*time.Second)
	r.stops(t, "cam-1", 30*time.Second)
	r.answered(t, "tv-1", "down", time.Now())
	r.answered(t, "cam-1", "down", time.Now())
	r.answered(t, "peer-1", "up", time.Now())
	r.sweep(t)
	if got := r.reason(t, tv); got != "pdu-1 upstream-down" {
		t.Fatalf("with the person's rule off: %q, want pdu-1 upstream-down", got)
	}
	p := r.preview(t, turned("own-power-lost", true), r.all)
	var relinked []string
	for _, m := range p.Open.Moves {
		if m.Change == storage.CorrelationRelinked {
			relinked = append(relinked, m.ComponentName)
		}
	}
	slices.Sort(relinked)
	if !slices.Equal(relinked, []string{"cam-1", "tv-1"}) || p.Open.NotSaved != 0 || p.Failed != "" {
		t.Errorf("the preview relinks %v (not saved %d, failed %q), want cam-1 and tv-1", relinked, p.Open.NotSaved, p.Failed)
	}
	r.enable(t, "own-power-lost", true)
	r.sweep(t)
	if got := r.reason(t, tv); got != "pdu-1 upstream-down" {
		t.Errorf("an alarm open when the rule was switched on: %q, want it left as it was", got)
	}
}

// A person's rule that fits only once the lists are read groups its alarms on
// the sweep after they open.
func TestARuleThatNeedsTheListsReadGroupsOnTheSweep(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	r.enable(t, "upstream-power-lost", false)
	r.enable(t, "upstream-down", false)
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", storage.CorrelationRuleSpec{Name: "own-peer-answers", Label: "Own peer answers",
		Event:        []storage.CorrelationEvent{reachEvent()},
		Related:      []storage.CorrelationRelated{{CorrelationEvent: reachEvent(), AlarmEffect: "outage"}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"ac_power"}},
		TimeLimit:    10 * time.Minute, Type: "caused_by", When: `any(related_event.component.upstream.network, any(.downstream.network, .answers))`}, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.enable(t, "own-peer-answers", true)
	r.stops(t, "pdu-1", 30*time.Second)
	tv := r.stops(t, "tv-1", 30*time.Second)
	r.answered(t, "peer-1", "up", time.Now())
	r.sweep(t)
	if got := r.reason(t, tv); got != "pdu-1 own-peer-answers" {
		t.Errorf("after the sweep: %q, want pdu-1 own-peer-answers", got)
	}
}

// upsRack is a rack with a UPS on the switch that powers the PDU. The UPS, the PDU, the
// display and the camera stop in that order, the display and the camera are read
// again, the PDU with them, the peer answers, and the sweep groups the PDU and
// the display under the UPS, the PDU by "Upstream power lost".
func upsRack(t *testing.T, r *causeRig) (tv, cam *storage.Alarm) {
	t.Helper()
	ups, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "ups-1"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	r.comps["ups-1"] = ups.ID
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Transport: "tcp", Component: new("ups-1"), Params: []byte(`{"target":"127.0.0.1:1"}`)}, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "pdu-1", storagetest.Link{Upstream: "ups-1", Kind: connection.KindPowerCord, Port: "1"}, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "ups-1", storagetest.Link{Upstream: "core-1", Kind: connection.KindNetworkLink, Port: "p3"}, r.all); err != nil {
		t.Fatal(err)
	}
	r.answered(t, "ups-1", "up", time.Now().Add(-time.Hour))
	r.stops(t, "ups-1", 50*time.Second)
	r.stops(t, "pdu-1", 40*time.Second)
	tv = r.stops(t, "tv-1", 30*time.Second)
	cam = r.stops(t, "cam-1", 30*time.Second)
	for _, name := range []string{"pdu-1", "tv-1", "cam-1"} {
		r.answered(t, name, "down", time.Now())
	}
	r.answered(t, "peer-1", "up", time.Now())
	r.sweep(t)
	if got := r.reason(t, r.raisedBy(t, "pdu-1", "reachability-lost")); got != "ups-1 upstream-power-lost" {
		t.Fatalf("the PDU before the UPS clears: %q", got)
	}
	if got := r.reason(t, tv); !strings.HasPrefix(got, "ups-1 ") {
		t.Fatalf("before the UPS clears: %q, want it grouped under ups-1", got)
	}
	return tv, cam
}

// Alarms whose root clears read the lists around their next cause once between
// them, not once for each.
func TestAPromotionReadsTheListsOnceForItsBatch(t *testing.T) {
	t.Parallel()
	counter := &stmtCounter{}
	r := newRack(t, storage.WithQueryTracer(counter))
	tv, cam := upsRack(t, r)
	// The UPS answers again, and what it powers is still down.
	r.answered(t, "ups-1", "up", time.Now())
	counter.reset()
	r.sweepIn(t, 2*time.Minute)
	for name, a := range map[string]*storage.Alarm{"tv-1": tv, "cam-1": cam} {
		if got := r.reason(t, a); !strings.HasPrefix(got, "pdu-1 ") {
			t.Fatalf("%s after the UPS cleared: %q, want it grouped under pdu-1", name, got)
		}
	}
	if reads := counter.count("d.protocol = p.first and d.provider_component_id = any"); reads > 2 {
		t.Errorf("the sweep that promoted the alarms read the lists %d times, want twice at most: once to check reasons again, once for the promotions", reads)
	}
}

// Alarms that come apart from one cause are promoted each on its own, and read
// the lists around that cause once between them.
func TestAlarmsThatComeApartShareOneListRead(t *testing.T) {
	t.Parallel()
	counter := &stmtCounter{}
	r := newRack(t, storage.WithQueryTracer(counter))
	tv2, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "tv-2"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	r.comps["tv-2"] = tv2.ID
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Transport: "tcp", Component: new("tv-2"), Params: []byte(`{"target":"127.0.0.1:1"}`)}, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "tv-2", storagetest.Link{Upstream: "pdu-1", Kind: connection.KindPowerCord, Port: "3"}, r.all); err != nil {
		t.Fatal(err)
	}
	r.answered(t, "tv-2", "up", time.Now().Add(-time.Hour))
	r.stops(t, "pdu-1", 30*time.Second)
	tvs := []*storage.Alarm{r.stops(t, "tv-1", 30*time.Second), r.stops(t, "tv-2", 30*time.Second)}
	r.answered(t, "cam-1", "up", time.Now())
	counter.reset()
	r.sweep(t)
	r.sweep(t)
	for _, a := range tvs {
		if got := r.reason(t, a); got != "" {
			t.Fatalf("%s is under %q, want it to stand alone: the camera on the same PDU answers", a.ComponentName, got)
		}
	}
	if reads := counter.count("d.protocol = p.first and d.provider_component_id = any"); reads > 2 {
		t.Errorf("the sweeps read the lists %d times, want twice at most: once to take both apart, once to promote both", reads)
	}
}

// With "Upstream down" off, an alarm whose root clears is still grouped: "Upstream power lost" groups the display under the PDU.
func TestAPromotionReadsTheListsWhenNothingFitsWithout(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	r.enable(t, "upstream-down", false)
	tv, _ := upsRack(t, r)
	r.answered(t, "ups-1", "up", time.Now())
	r.sweepIn(t, 2*time.Minute)
	if got := r.reason(t, tv); got != "pdu-1 upstream-power-lost" {
		t.Errorf("after the UPS cleared: %q, want pdu-1 upstream-power-lost", got)
	}
	if told := r.sent(t); told[tv.ID] != 0 {
		t.Errorf("the display was told %d times, want nobody told", told[tv.ID])
	}
}

// A person's rule that reads a list is asked again of an alarm a shipped rule
// that reads none grouped as it opened, and named once it fits.
func TestAPersonsListRuleSharpensAnAlarmAShippedRuleGrouped(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", storage.CorrelationRuleSpec{Name: "own-switch-down", Label: "Own switch down",
		Event:        []storage.CorrelationEvent{reachEvent()},
		Related:      []storage.CorrelationRelated{{CorrelationEvent: reachEvent(), AlarmEffect: "outage"}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"network"}},
		TimeLimit:    10 * time.Minute, Type: "caused_by", When: `any(related_event.component.downstream.network, .down)`}, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.enable(t, "own-switch-down", true)
	r.stops(t, "core-1", 40*time.Second)
	pdu := r.stops(t, "pdu-1", 30*time.Second)
	if got := r.reason(t, pdu); got != "core-1 upstream-network-lost" {
		t.Fatalf("as it opened: %q, want core-1 upstream-network-lost", got)
	}
	// The PDU is read again by its next poll.
	r.answered(t, "pdu-1", "down", time.Now())
	r.sweep(t)
	if got := r.reason(t, pdu); got != "core-1 own-switch-down" {
		t.Errorf("after the sweep: %q, want core-1 own-switch-down", got)
	}
	if told := r.sent(t); told[pdu.ID] != 0 {
		t.Errorf("the PDU was told %d times, want nobody told: the reason only got sharper", told[pdu.ID])
	}
}

// A server that has just started has read no rules yet, and still checks the
// reasons of the alarms that are open.
func TestAServerJustStartedChecksReasonsAgain(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	r.stops(t, "pdu-1", 30*time.Second)
	tv := r.stops(t, "tv-1", 30*time.Second)
	r.stops(t, "cam-1", 30*time.Second)
	r.answered(t, "tv-1", "down", time.Now())
	r.answered(t, "cam-1", "down", time.Now())
	r.answered(t, "peer-1", "up", time.Now())
	fresh, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fresh.Close)
	if err := fresh.SweepEventRules(r.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := r.reason(t, tv); got != "pdu-1 upstream-power-lost" {
		t.Errorf("after the new server's sweep: %q, want pdu-1 upstream-power-lost", got)
	}
}

// Past the rule's time limit the reason stays as it is.
func TestAReasonStopsChangingAfterTheTimeLimit(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	r.stops(t, "pdu-1", 30*time.Second)
	tv := r.stops(t, "tv-1", 30*time.Second)
	r.stops(t, "cam-1", 30*time.Second)
	later := time.Now().Add(11 * time.Minute)
	r.answered(t, "peer-1", "up", later)
	r.answered(t, "tv-1", "down", later)
	r.answered(t, "cam-1", "down", later)
	if err := r.gw.SweepEventRules(r.ctx, later); err != nil {
		t.Fatal(err)
	}
	if got := r.reason(t, tv); got != "pdu-1 upstream-down" {
		t.Errorf("after the time limit: %q, want pdu-1 upstream-down kept", got)
	}
}

// A person's rule that claims on what is not there claims nothing while the
// lists are not read: as an alarm opens they stand empty, and say nothing.
func TestAnUnreadListProvesNothingForAPersonsRule(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", storage.CorrelationRuleSpec{Name: "own-net-lost", Label: "Own network lost",
		Event:        []storage.CorrelationEvent{reachEvent()},
		Related:      []storage.CorrelationRelated{{CorrelationEvent: reachEvent(), AlarmEffect: "outage"}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"ac_power"}},
		TimeLimit:    10 * time.Minute, Type: "caused_by", When: `none(related_event.component.upstream.network, any(.downstream.network, .answers))`}, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.enable(t, "own-net-lost", true)
	r.stops(t, "pdu-1", 30*time.Second)
	// The peer is read after the PDU stopped, and before the display does.
	r.answered(t, "peer-1", "up", time.Now())
	tv := r.stops(t, "tv-1", 30*time.Second)
	if got := r.reason(t, tv); got != "pdu-1 upstream-down" {
		t.Errorf("%q while the peer answers, want pdu-1 upstream-down", got)
	}
}

// An alarm the sweep takes off its root is looked at again by what hangs below
// it: one behind it does not stay under the component shown not to be the cause.
func TestWhatIsBehindAReleasedAlarmFollowsIt(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	for _, name := range []string{"sw-2", "box-1"} {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.comps[name] = c.ID
		if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &c.Name, Params: []byte(`{"target":"127.0.0.1:1"}`)}, r.all); err != nil {
			t.Fatal(err)
		}
	}
	bindOfficialRules(t, r.gw, "generic-device")
	for _, e := range []struct{ dep, up, kind, port string }{
		{"sw-2", "pdu-1", connection.KindPowerCord, "3"},
		{"sw-2", "core-1", connection.KindNetworkLink, "p3"},
		{"box-1", "sw-2", connection.KindNetworkLink, "p1"},
	} {
		if _, err := storagetest.Connect(r.ctx, r.gw, "", e.dep, storagetest.Link{Upstream: e.up, Kind: e.kind, Port: e.port}, r.all); err != nil {
			t.Fatal(err)
		}
	}
	r.stops(t, "pdu-1", 30*time.Second)
	sw := r.stops(t, "sw-2", 30*time.Second)
	box := r.stops(t, "box-1", 30*time.Second)
	r.answered(t, "cam-1", "up", time.Now())
	for range 4 {
		r.sweep(t)
	}
	if got := r.reason(t, sw); got != "" {
		t.Errorf("sw-2 = %q, want it to stand alone", got)
	}
	if got := r.reason(t, box); !strings.HasPrefix(got, "sw-2 ") {
		t.Errorf("box-1 = %q, want it under sw-2", got)
	}
}

// A related_to rule is not checked with the lists, so one that reads them is
// refused as it is saved: it would never fit.
func TestARelatedToRuleThatReadsAListIsRefused(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	_, err := r.gw.CreateCorrelationRule(r.ctx, "", storage.CorrelationRuleSpec{Name: "own-link",
		Event:        []storage.CorrelationEvent{reachEvent()},
		Related:      related(reachEvent()),
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"ac_power"}},
		TimeLimit:    10 * time.Minute, Type: storage.CorrelationRelatedTo, When: `any(related_event.component.downstream.power, .down)`}, r.all, r.all)
	if !errors.Is(err, storage.ErrCorrelationRuleInvalid) || !strings.Contains(err.Error(), "component.downstream") {
		t.Errorf("err = %v, want the rule refused, naming the lists", err)
	}
}

// With "Upstream down" off, no shipped rule fits an unread list, so an alarm
// under a dead PDU opens on its own. The sweep reads the lists and groups it.
func TestTheSweepGroupsByPowerLostWithUpstreamDownOff(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	r.enable(t, "upstream-down", false)
	r.stops(t, "pdu-1", 40*time.Second)
	tv := r.stops(t, "tv-1", 30*time.Second)
	cam := r.stops(t, "cam-1", 30*time.Second)
	if got := r.reason(t, tv); got != "" {
		t.Fatalf("as it opened: %q, want no reason before the others are read", got)
	}
	r.answered(t, "peer-1", "up", time.Now())
	r.answered(t, "tv-1", "down", time.Now())
	r.answered(t, "cam-1", "down", time.Now())
	r.sweep(t)
	for name, a := range map[string]*storage.Alarm{"tv-1": tv, "cam-1": cam} {
		if got := r.reason(t, a); got != "pdu-1 upstream-power-lost" {
			t.Errorf("%s: %q, want pdu-1 upstream-power-lost", name, got)
		}
	}
}

// A feed above a strip comes back while the strip is still down, so every alarm
// that was under the feed is released one at a time and lands under the strip.
// What is around the strip is read for the batch, not once for each, also with
// a rule that reads the released component's own side.
func TestReleasedAlarmsDoNotEachReadWhatIsAroundTheCause(t *testing.T) {
	t.Parallel()
	for name, when := range map[string]string{
		"the shipped rules":                  "",
		"a rule that reads the event's side": `any(event.component.upstream.power, .down)`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			releaseUnderAStrip(t, when, 1)
		})
	}
}

// A feed comes back while ten strips below it are still down, so each alarm
// released has one of ten causes. What is around them is read for the batch,
// not once for each cause.
func TestReleasedAlarmsUnderManyCausesReadWhatIsAroundThemOnce(t *testing.T) {
	t.Parallel()
	releaseUnderAStrip(t, "", 10)
}

// releaseUnderAStrip releases thirty alarms from a feed to the strip below it,
// with a person's rule with that when where it is not empty.
func releaseUnderAStrip(t *testing.T, when string, strips int) {
	const leaves = 30
	ctx := context.Background()
	counter := &stmtCounter{}
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if when != "" {
		all := scope.Set{All: true}
		if _, err := gw.CreateCorrelationRule(ctx, "", storage.CorrelationRuleSpec{Name: "own-strip-down", Label: "Own strip down",
			Event:        []storage.CorrelationEvent{reachEvent()},
			Related:      []storage.CorrelationRelated{{CorrelationEvent: reachEvent(), AlarmEffect: "outage"}},
			Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"ac_power"}},
			TimeLimit:    10 * time.Minute, Type: "caused_by", When: when}, all, all); err != nil {
			t.Fatal(err)
		}
		on := true
		if _, err := gw.UpdateCorrelationRule(ctx, "", "own-strip-down", storage.CorrelationRulePatch{Enabled: &on}, storage.CorrelationInclude{}, all); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	run(`insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['feed']) n`)
	run(`insert into component (name, product_id) select 'strip-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, strips)
	run(`insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, leaves)
	run(`with made as (
			insert into connection_relationship (from_component_id, to_component_id, kind, medium, reached_through, by)
			select s.id, c.id, 'power-cord', 'power-cord', false, 'hand' from component c
				join component s on s.name = case when c.name like 'strip-%' then 'feed'
					else 'strip-' || (substr(c.name, 6)::int % $1::int + 1) end where c.name <> 'feed'
			returning id, from_component_id, to_component_id
		), carried as (
			insert into connection_relationship_protocol (connection_id, protocol, direction, provider) select id, 'ac_power', 'forward', 'from' from made
		)
		insert into connection_edge (connection_id, protocol, provider_component_id, dependent_component_id, reached_through)
		select id, 'ac_power', from_component_id, to_component_id, false from made`, strips)
	for _, like := range []string{"feed", "strip-%", "leaf-%"} {
		run(unreachableSQL, like)
	}
	run(`update alarm set correlation_rule_id = r.id, cause_protocol = 'ac_power', root_alarm_id = s.id, cause_alarm_id = s.id
		from correlation_rule r, alarm s join component sc on sc.id = s.component_id and sc.name = 'feed', component c
		where r.name = 'upstream-down' and c.id = alarm.component_id and c.name like 'leaf-%'`)
	run(`update alarm set cleared_at = now() from component c where c.id = alarm.component_id and c.name = 'feed'`)
	counter.reset()
	if err := gw.SweepEventRules(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var under int
	if err := conn.QueryRow(ctx, `select count(*) from alarm a join alarm s on s.id = a.root_alarm_id
		join component sc on sc.id = s.component_id and sc.name like 'strip-%'
		join component c on c.id = a.component_id and c.name like 'leaf-%'`).Scan(&under); err != nil {
		t.Fatal(err)
	}
	if under != leaves {
		t.Fatalf("%d alarms are under the strip, want all %d", under, leaves)
	}
	if n := counter.count("path as materialized ("); n > 2 {
		t.Errorf("what is around the strip was read %d times for %d released alarms: once for each", n, leaves)
	}
}

// An alarm raised now for an event older than the rule's time limit still has
// its reason checked again: the camera on the same PDU answers, so the two TVs
// come apart from it.
func TestAnAlarmRaisedForAnOldEventIsStillCheckedAgain(t *testing.T) {
	t.Parallel()
	r := newRack(t)
	r.stops(t, "pdu-1", 30*time.Second)
	tv := r.stops(t, "tv-1", 30*time.Second)
	if _, err := r.conn.Exec(r.ctx, `update alarm set event_at = now() - interval '20 minutes' where cleared_at is null`); err != nil {
		t.Fatal(err)
	}
	r.answered(t, "cam-1", "up", time.Now())
	r.sweep(t)
	if got := r.reason(t, tv); got != "" {
		t.Errorf("the TV is under %q, want it to stand alone", got)
	}
}

// upstream-down takes over part of what upstream-power-lost said, so where that
// one was switched off the new one arrives switched off.
func TestUpstreamDownArrivesSwitchedOffWherePowerLostWas(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.enable(t, "upstream-power-lost", false)
	if _, err := r.conn.Exec(r.ctx, `delete from correlation_rule where name = 'upstream-down'`); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(r.ctx, r.gw); err != nil {
		t.Fatal(err)
	}
	var on bool
	if err := r.conn.QueryRow(r.ctx, `select enabled from correlation_rule where name = 'upstream-down'`).Scan(&on); err != nil {
		t.Fatal(err)
	}
	if on {
		t.Error("upstream-down arrived switched on")
	}
}
