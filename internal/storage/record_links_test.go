package storage

import (
	"maps"
	"slices"
	"testing"
	"time"
)

// A row a service keeps under a record is evaluated as the component the
// record leads to: its own value (no instance), its observer the service's
// endpoint, the service the component it came through (#3820).
func TestAKeptRowIsEvaluatedAsTheComponentsOwnValue(t *testing.T) {
	t.Parallel()
	routes := map[string]recordRoute{"rel-1": {component: "codec", serviceName: "meetings-cloud"}}
	row := evalSeries{kind: "component", owner: "svc", instance: "zr-1", source: "webhook"}
	got, ok := keptAs(&KeptRecord{Relationship: "rel-1"}, routes, row)
	want := evalSeries{kind: "component", owner: "codec", instance: "", source: "meetings-cloud/webhook", by: "svc"}
	if !ok || got != want {
		t.Errorf("keptAs = %+v, %v, want %+v", got, ok, want)
	}
}

// A kept row whose record leads nowhere now (no relationship when the batch
// was resolved, or one ended since) is evaluated by no rule; any other row is
// evaluated as itself.
func TestKeptAsEvaluatesAnUnlinkedRecordNowhere(t *testing.T) {
	t.Parallel()
	routes := map[string]recordRoute{"rel-1": {component: "codec", serviceName: "meetings-cloud"}}
	row := evalSeries{kind: "component", owner: "svc", instance: "zr-1", source: "push", by: "other"}
	for name, rec := range map[string]*KeptRecord{"unmatched": {}, "ended": {Relationship: "rel-gone"}} {
		if got, ok := keptAs(rec, routes, row); ok {
			t.Errorf("%s: keptAs = %+v, want no evaluation", name, got)
		}
	}
	if got, ok := keptAs(nil, routes, row); !ok || got != row {
		t.Errorf("a row of the service's own = %+v, %v, want itself", got, ok)
	}
}

// A series read through a relationship is due from the later of its newest
// sample and the relationship's start, so a record that comes back is
// evaluated again though its value is no newer.
func TestALinkedSeriesIsDueFromItsLinkToo(t *testing.T) {
	t.Parallel()
	sample := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		linked time.Time
		want   time.Time
	}{
		"no link":           {time.Time{}, sample},
		"a link before":     {sample.Add(-time.Hour), sample},
		"a link made later": {sample.Add(time.Hour), sample.Add(time.Hour)},
	} {
		if got := (newestSample{ts: sample, linkedAt: c.linked}).dueAt(); !got.Equal(c.want) {
			t.Errorf("%s: due at %v, want %v", name, got, c.want)
		}
	}
}

// A batch asks the database only about the components it has not asked about
// yet, and a component it knows is linked answers at once.
func TestALinkMemoAsksOnlyWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	known := map[linkAsk]bool{{"a", false}: false, {"b", false}: true, {"c", true}: true}
	unknown, linked := unknownLinks(known, []string{"a", "c", "d"}, false)
	if linked || !slices.Equal(unknown, []string{"c", "d"}) {
		t.Errorf("a, c, d now: unknown %v, linked %v; want c and d unknown (c is known only for history), none linked", unknown, linked)
	}
	if _, linked := unknownLinks(known, []string{"a", "b"}, false); !linked {
		t.Error("b is known to be linked, want linked")
	}
}

// One probe answers both questions for each id it asked: a live link is
// also a link ever made, an ended one is only that, and an id the probe
// did not find has neither.
func TestOneLinkProbeAnswersBothQuestions(t *testing.T) {
	t.Parallel()
	got := linkAnswers([]string{"live", "ended", "none"}, map[string]bool{"live": true, "ended": false})
	want := map[linkAsk]bool{
		{"live", false}: true, {"live", true}: true,
		{"ended", false}: false, {"ended", true}: true,
		{"none", false}: false, {"none", true}: false,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("answers %v, want %v", got, want)
	}
}
