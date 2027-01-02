package seed_test

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The rules that ship, each with a limit of ten minutes. The chooser's own
// tests run on the same ones
// (internal/correlate, shipped), so one that changes here changes there.
func TestTheShippedCorrelationRules(t *testing.T) {
	t.Parallel()
	got, err := seed.CorrelationRules()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]correlate.Rule{
		"upstream-power-lost":   {Event: correlate.ReachableKey, Related: correlate.ReachableKey, Effect: correlate.EffectOutage, Protocols: []string{"ac_power", "poe"}},
		"upstream-down":         {Event: correlate.ReachableKey, Related: correlate.ReachableKey, Effect: correlate.EffectOutage, Protocols: []string{"ac_power"}},
		"upstream-network-lost": {Event: correlate.ReachableKey, Related: correlate.ReachableKey, Effect: correlate.EffectOutage, Protocols: []string{"network"}},
		"host-down":             {Event: correlate.ReachableKey, Related: correlate.ReachableKey, Effect: correlate.EffectOutage, Protocols: []string{"host"}},
		"switch-port-down":      {Event: correlate.ReachableKey, Related: correlate.LinkKey, Protocols: []string{"network"}, SamePort: true},
		"source-down":           {Event: correlate.SignalKey, Related: correlate.ReachableKey, Effect: correlate.EffectOutage, Protocols: []string{"video", "audio"}},
		"connected-component-down": {Event: correlate.LinkKey, Related: correlate.ReachableKey, Effect: correlate.EffectOutage, Protocols: []string{"network"},
			Downstream: true, Caused: true, SamePort: true},
	}
	// What the rules read of other components (ADR-4578). Only these two do.
	when := map[string]string{
		"upstream-power-lost": `let fed = filter(related_event.component.downstream.power, len(.upstream.power) == 1 && !.has["battery-charge"]); any(fed, .down) && all(fed, .down) && any(related_event.component.upstream.network, any(.downstream.network, .answers))`,
		"upstream-down":       `let fed = filter(related_event.component.downstream.power, len(.upstream.power) == 1 && !.has["battery-charge"]); none(fed, .answers)`,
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
		if r.When != when[r.Name] {
			t.Errorf("%s has the when %q, want %q", r.Name, r.When, when[r.Name])
		}
		side := "upstream"
		var caused *bool
		if w.Downstream {
			side = "downstream"
		}
		if w.Caused {
			caused = r.Related[0].Caused
			if caused == nil || !*caused {
				t.Errorf("%s does not say caused", r.Name)
			}
		}
		event := storage.CorrelationEvent{SampleKey: w.Event, SamePort: w.SamePort && w.Downstream}
		related := storage.CorrelationRelated{CorrelationEvent: storage.CorrelationEvent{SampleKey: w.Related, SamePort: w.SamePort && !w.Downstream},
			AlarmEffect: w.Effect, Caused: caused}
		if !slices.Equal(r.Event, []storage.CorrelationEvent{event}) || !slices.Equal(r.Related, []storage.CorrelationRelated{related}) ||
			r.Relationship.Side != side || !slices.Equal(r.Relationship.Protocols, w.Protocols) ||
			r.TimeLimit != 10*time.Minute || r.Type != "caused_by" || !r.Enabled || r.Label == "" || r.Description == "" {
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

// The pages that say these times in words say the ones the code holds.
func TestThePagesSayTheCorrelationTimesThatShip(t *testing.T) {
	t.Parallel()
	words := map[time.Duration]string{5 * time.Minute: "five minutes", 10 * time.Minute: "ten minutes", time.Minute: "one minute", 7 * 24 * time.Hour: "seven days"}
	notice := words[correlate.NoticeGap]
	if notice == "" {
		t.Fatalf("no words for a notice gap of %s: change the pages, then this test", correlate.NoticeGap)
	}
	rules, err := seed.CorrelationRules()
	if err != nil {
		t.Fatal(err)
	}
	limit := words[rules[0].TimeLimit]
	for _, r := range rules {
		if limit == "" || words[r.TimeLimit] != limit {
			t.Fatalf("%s ships with %s and the pages give every shipped rule %q: change the pages, then this test", r.Name, r.TimeLimit, limit)
		}
	}
	for page, says := range map[string][]string{
		"user-guide/daily-work/alarms.md":               {"opened more than " + notice + " before the outage", "opened more than " + limit + " after it"},
		"admin-guide/automation/rules.mdx":              {"The time limit is from " + words[storage.MinCorrelationTimeLimit] + " to " + words[storage.MaxCorrelationTimeLimit]},
		"concepts/health-and-alarms/alarms-actions.mdx": {"may open up to " + notice + " before its root"},
	} {
		b, err := os.ReadFile("../../docs/src/content/docs/" + page)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(b)), " ")
		for _, want := range says {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q", page, want)
			}
		}
	}
}
