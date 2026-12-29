package seed_test

import (
	"bytes"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The shipped rules are the three causes the platform always knew, each with a
// limit of ten minutes. The chooser's own tests run on the same three
// (internal/correlate, shipped), so one that changes here changes there.
func TestTheShippedCorrelationRules(t *testing.T) {
	t.Parallel()
	got, err := seed.CorrelationRules()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]correlate.Rule{
		"upstream-down":    {Event: correlate.ReachableKey, Related: correlate.ReachableKey, Effect: correlate.EffectOutage, Protocols: []string{"network", "ac_power", "host"}},
		"switch-port-down": {Event: correlate.ReachableKey, Related: correlate.LinkKey, Protocols: []string{"network"}, SamePort: true},
		"source-down":      {Event: correlate.SignalKey, Related: correlate.ReachableKey, Effect: correlate.EffectOutage, Protocols: []string{"video", "audio"}},
	}
	if len(got) != len(want) {
		t.Errorf("%d rules ship, want %d", len(got), len(want))
	}
	for _, r := range got {
		w, ok := want[r.Name]
		if !ok {
			t.Errorf("%s ships, want it not to", r.Name)
			continue
		}
		if r.Event != (storage.CorrelationEvent{SampleKey: w.Event}) || r.Related != (storage.CorrelationRelated{CorrelationEvent: storage.CorrelationEvent{SampleKey: w.Related}, AlarmEffect: w.Effect}) ||
			r.Relationship.Side != "upstream" || !slices.Equal(r.Relationship.Protocols, w.Protocols) || r.Relationship.SamePort != w.SamePort ||
			r.TimeLimit != 10*time.Minute || !r.Cause || !r.Enabled || r.Label == "" || r.Description == "" {
			t.Errorf("%s = %+v, want %+v, on, within ten minutes", r.Name, r, w)
		}
	}
}

// The docs table is the seed's own list: make gen writes it.
func TestDocsCorrelationRulesAreCurrent(t *testing.T) {
	t.Parallel()
	want, err := seed.CorrelationFactsJSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../docs/src/generated/correlation-rules.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("docs/src/generated/correlation-rules.json is stale; run make gen")
	}
}
