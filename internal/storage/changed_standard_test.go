package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A standard cables its slots (#4555), so a system built from it makes, fills in
// and takes away cables, and each runs a port's rules as one made by hand does
// (#4411). The port says the same thing throughout: a count of 90.
func TestAStandardsCableRunsAPortsRules(t *testing.T) {
	t.Parallel()
	type rig struct {
		*corrFixture
		opts storage.AssignOptions
		line string
		fill func(slot, component string)
		open func(when string, want int)
	}
	build := func(t *testing.T) rig {
		t.Helper()
		r := rig{corrFixture: newCorrFixture(t)}
		clear := exprCriteria(`value < 10`)
		if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "busy-port", SampleKey: "participant-count",
			Fire: exprCriteria(busyConnected), Clear: &clear, Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
			t.Fatal(err)
		}
		bindComponents(t, r.gw, "busy-port", "switch-1")
		std, err := r.gw.CreateStandard(r.ctx, "", storage.Standard{Name: "cabled"})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"switch", "speaker"} {
			if _, err := r.gw.SetSystemSlot(r.ctx, "", "standard", "cabled", storage.SystemSlotSpec{Name: s}); err != nil {
				t.Fatal(err)
			}
		}
		line, err := r.gw.CreateStandardConnection(r.ctx, "", "cabled", storage.StandardConnectionSpec{
			Kind: connection.KindNetworkLink, FromSlot: "switch", FromPort: "ge2", ToSlot: "speaker"})
		if err != nil {
			t.Fatal(err)
		}
		r.line = line.ID
		if _, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "cabled-1", StandardID: &std.ID}, r.all, r.all, r.all); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component",
			OwnerID: "switch-1", Key: "participant-count", Instance: "ge2", Value: 90, Source: "feed", TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
		r.opts = storage.AssignOptions{Connections: storage.ConnectionScopes{ComponentUpdate: r.all, ComponentCommand: r.all}}
		r.fill = func(slot, component string) {
			t.Helper()
			if err := r.gw.AssignSlotWith(r.ctx, "", "cabled-1", slot, component, r.opts, r.all, r.all, r.all, r.all); err != nil {
				t.Fatal(err)
			}
			if err := r.gw.EventTick(r.ctx); err != nil {
				t.Fatal(err)
			}
		}
		r.open = func(when string, want int) {
			t.Helper()
			if err := r.gw.EventTick(r.ctx); err != nil {
				t.Fatal(err)
			}
			as, err := r.gw.ListAlarms(r.ctx, "switch-1", storage.AlarmFilter{})
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, a := range as {
				if a.RaisedByRule != nil && *a.RaisedByRule == "busy-port" && a.ClearedAt == nil {
					n++
				}
			}
			if n != want {
				t.Errorf("%s: %d open, want %d", when, n, want)
			}
		}
		return r
	}

	t.Run("made, then taken away when the line goes", func(t *testing.T) {
		t.Parallel()
		r := build(t)
		r.fill("switch", "switch-1")
		r.open("nothing cabled", 0)
		r.fill("speaker", "speaker-1")
		r.open("cabled by the standard", 1)
		if err := r.gw.DeleteStandardConnection(r.ctx, "", "cabled", r.line); err != nil {
			t.Fatal(err)
		}
		if _, err := r.gw.ApplySystemConnections(r.ctx, "", "cabled-1", r.all, r.all, r.all, r.opts.Connections); err != nil {
			t.Fatal(err)
		}
		r.open("the line withdrawn and applied", 0)
	})

	// A system says for itself which port a line uses, or that it is not wired
	// (#3809): the port it leaves loses the cable, the one it takes gains it.
	t.Run("the system chooses another port, then none", func(t *testing.T) {
		t.Parallel()
		r := build(t)
		r.fill("switch", "switch-1")
		r.fill("speaker", "speaker-1")
		r.open("cabled by the standard", 1)
		choose := func(change *storage.ConnectionChoice) {
			t.Helper()
			if _, err := r.gw.SetSystemConnectionChoice(r.ctx, "", "cabled-1", r.line, change, r.all, r.all, r.all, r.opts.Connections); err != nil {
				t.Fatal(err)
			}
		}
		other, unwired := "ge3", true
		choose(&storage.ConnectionChoice{FromPort: &other})
		r.open("moved to a quiet port", 0)
		choose(nil)
		r.open("back to the standard's port", 1)
		choose(&storage.ConnectionChoice{NotWired: &unwired})
		r.open("not wired here", 0)
	})

	t.Run("a cable already there gains its port", func(t *testing.T) {
		t.Parallel()
		r := build(t)
		if _, err := storagetest.Connect(r.ctx, r.gw, "", "speaker-1", storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink}, r.all); err != nil {
			t.Fatal(err)
		}
		r.open("cabled with no port named", 0)
		r.fill("switch", "switch-1")
		r.fill("speaker", "speaker-1")
		r.open("the standard names the port", 1)
	})
}
