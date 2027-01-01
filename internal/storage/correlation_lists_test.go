package storage_test

import (
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// What other components show, read live (#4578, ADR-4578): the reason an alarm
// is grouped by gets sharper as they are read, nobody is told again, and one that
// is shown not to be caused comes apart and is told.

// rack is a switch with a PDU and another component on it, and a display and a
// camera the PDU powers. Every one of them was read as answering an hour ago.
func newRack(t *testing.T) *causeRig {
	t.Helper()
	r := newCauseRig(t)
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
