package storage

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// The eval-key-map claim keeps the first n claims the filter keeps, in queue
// order.
func TestPickOwnedKeepsOrderAndStopsAtN(t *testing.T) {
	t.Parallel()
	claims := []calcClaim{{"r", "a"}, {"r", "b"}, {"r", "c"}, {"r", "d"}, {"r", "e"}}
	mine := func(c calcClaim) bool { return c.owner != "b" && c.owner != "d" }
	got := pickHeld(claims, mine, 2)
	if len(got) != 2 || got[0].owner != "a" || got[1].owner != "c" {
		t.Fatalf("picked %v, want a then c", got)
	}
	if got := pickHeld(claims, func(calcClaim) bool { return false }, 3); len(got) != 0 {
		t.Fatalf("picked %v from a window holding none of ours", got)
	}
}

// A Go filter on the held keys empties the SQL one, and a claim that must
// lock what it reads gets the SQL one back.
func TestHeldKeysFilterInGoOrInSQL(t *testing.T) {
	t.Parallel()
	h := heldKeys{keys: []string{"system:a"}}
	if w, _ := h.where("k", 1); w == "" {
		t.Fatal("a replica holding some keys filtered nothing in SQL")
	}
	h.keep = func(kind, id string) bool { return id == "a" }
	if w, _ := h.where("k", 1); w != "" {
		t.Fatalf("a Go filter left the SQL filter %q", w)
	}
	if !h.kept("component", "a") || h.kept("component", "b") {
		t.Fatal("the Go filter kept the wrong owner")
	}
	if w, _ := h.inSQL().where("k", 1); w == "" || !h.inSQL().kept("component", "b") {
		t.Fatal("inSQL did not move the filter back to SQL")
	}
}

// An evaluation key read from a row keeps the package's kinds and none of the
// row's text.
func TestInternKeyReadsEveryKind(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]EvalKey{"system:s1": SystemKey("s1"), "location:l1": LocationKey("l1"), "fleet": FleetKey()} {
		got, err := internKey(in)
		if err != nil || got != want {
			t.Fatalf("internKey(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := internKey("component:x"); err == nil {
		t.Fatal("a component read as an evaluation key")
	}
}

// A move drops the eval-key map's entries for the components it reached, and
// only those.
func TestEvalKeyMapForgetsWhatAMoveReached(t *testing.T) {
	t.Parallel()
	m := newEvalKeyMap()
	m.keys["c1"], m.keys["c2"] = SystemKey("s1"), LocationKey("l1")
	m.moved(evalMove{comps: []string{"c1", "c9"}})
	if _, ok := m.cached("c1"); ok {
		t.Fatal("a moved component's key stayed")
	}
	if k, ok := m.cached("c2"); !ok || k != LocationKey("l1") {
		t.Fatal("an unmoved component's key went")
	}
	m.moved(evalMove{variables: true})
	if _, ok := m.cached("c2"); !ok {
		t.Fatal("a variable write moved an evaluation key")
	}
	if r := m.report(); r.Invalidations != 1 {
		t.Fatalf("%d invalidations, want 1", r.Invalidations)
	}
}

// A move tells each listener at once (and again on commit, which a write
// with no transaction has none of).
func TestEvalMovesReachTheirListeners(t *testing.T) {
	t.Parallel()
	p := &PG{}
	var got []evalMove
	p.watchEvalMoves(func(m evalMove) { got = append(got, m) })
	p.evalMoved(nil, evalMove{comps: []string{"c"}})
	if len(got) != 1 || got[0].comps[0] != "c" {
		t.Fatalf("heard %v, want the one move", got)
	}
}

// A landing's series are those of a key an event rule reads, on a
// component, unqualified or bare in effect, each at its newest sample.
func TestLandedSeriesAreTheRuleKeysNewest(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(100, 0)
	b := IngestBatch{
		Metrics: []MetricSampleWrite{
			{OwnerKind: "component", OwnerID: "c", Key: "rtt", Value: 1, TS: t0},
			{OwnerKind: "component", OwnerID: "c", Key: "rtt", Value: 2, TS: t0.Add(time.Second)},
			{OwnerKind: "component", OwnerID: "c", Key: "other", Value: 3, TS: t0},
			{OwnerKind: "system", OwnerID: "s", Key: "rtt", Value: 4, TS: t0},
			{OwnerKind: "component", OwnerID: "c", Key: "rtt", Namespace: "ns", Instance: "q", Value: 5, TS: t0},
		},
		Properties: []PropertySampleWrite{{OwnerKind: "component", OwnerID: "c", Key: "up", Value: "down", TS: t0}},
	}
	got := landedSeries(b, map[string]bool{"rtt": true, "up": true})
	if len(got) != 2 {
		t.Fatalf("series %v, want rtt and up on c", got)
	}
	for _, w := range got {
		switch w.mark.key {
		case "rtt":
			if w.s.value != 2.0 || !w.s.ts.Equal(t0.Add(time.Second)) || w.mark.lane != rules.LaneMetric {
				t.Fatalf("rtt carried %+v, want its newest, 2", w)
			}
		case "up":
			if w.s.value != "down" || w.mark.lane != rules.LaneProperty {
				t.Fatalf("up carried %+v", w)
			}
		}
	}
}

// The bus loses about its share of wakes, the same ones for one seed, and
// hands every other to the replica holding the component's key.
func TestWakeBusDropsItsShareAndFindsTheHolder(t *testing.T) {
	t.Parallel()
	run := func() (dropped int64, wrong int, got [2]int64) {
		var comps []string
		var keys []EvalKey
		for i := range 200 {
			c := string(rune('a'+i%26)) + string(rune('a'+i/26))
			comps, keys = append(comps, c), append(keys, SystemKey("s"+c))
		}
		bus := NewWakeBus(30, 7)
		var reps [2]*batchEvaluator
		for i := range reps {
			p := &PG{holder: HashEvalKey(i, 2, keys)}
			reps[i] = newBatchEvaluator(p, "wake-carried", EvaluatorOptions{Wakes: bus}.withDefaults(),
				batchMode{skip: true, evalKeyMap: true, durable: true, carry: true})
		}
		for i, c := range comps {
			reps[0].keyMap.keys[c] = keys[i]
		}
		var wakes []wake
		for _, c := range comps {
			for n := range 5 {
				wakes = append(wakes, wake{seriesMark{rules.LaneMetric, c, "rtt", string(rune('0' + n)), "s"}, newestSample{ts: time.Unix(1, 0), value: 1.0}})
			}
		}
		bus.send(context.Background(), reps[0], wakes)
		for i, r := range reps {
			got[i] = r.carried.Load()
			for m := range r.inbox {
				if _, ok := r.p.evaluationHolder().Holds(reps[0].keyMap.keys[m.component]); !ok {
					wrong++
				}
			}
		}
		return reps[0].dropped.Load(), wrong, got
	}
	d1, wrong, got := run()
	if d1 < 200 || d1 > 400 {
		t.Fatalf("dropped %d of 1000 at 30%%", d1)
	}
	if wrong != 0 || got[0] == 0 || got[1] == 0 || got[0]+got[1]+d1 != 1000 {
		t.Fatalf("carried %v, dropped %d, %d at a replica not holding the key; want every wake carried to its holder or dropped", got, d1, wrong)
	}
	if d2, _, _ := run(); d2 != d1 {
		t.Fatalf("one seed dropped %d then %d", d1, d2)
	}
}

// The owner skip passes over a series only at the value it was last judged
// at, and only when that judgment settled it; a new epoch or a move forgets.
func TestOwnerPrintsSkipOnlySettledUnchangedSeries(t *testing.T) {
	t.Parallel()
	o := newOwnerPrints()
	m := seriesMark{rules.LaneMetric, "c", "rtt", "", "s"}
	o.at("e1")
	if o.unchanged(m, "1") {
		t.Fatal("a series never judged read as unchanged")
	}
	o.remember(m, "1", false)
	if o.unchanged(m, "1") {
		t.Fatal("a series whose judgment left a streak pending was skipped")
	}
	o.remember(m, "1", true)
	if !o.unchanged(m, "1") || o.unchanged(m, "2") {
		t.Fatal("a settled series skipped the wrong value")
	}
	o.at("e1")
	if !o.unchanged(m, "1") {
		t.Fatal("the same epoch forgot")
	}
	o.at("e2")
	if o.unchanged(m, "1") {
		t.Fatal("a rule write's epoch left the print standing")
	}
	o.remember(m, "1", true)
	o.moved(evalMove{comps: []string{"c"}})
	if o.unchanged(m, "1") {
		t.Fatal("a move of the component left its print")
	}
	o.remember(m, "1", true)
	o.moved(evalMove{variables: true})
	if o.unchanged(m, "1") {
		t.Fatal("a variable write left a print")
	}
}

func TestSampleTextIsTheReadsText(t *testing.T) {
	t.Parallel()
	for v, want := range map[any]string{2.5: "2.5", 3.0: "3", "down": "down", true: "true"} {
		if got := sampleText(v); got != want {
			t.Fatalf("sampleText(%v) = %q, want %q", v, got, want)
		}
	}
}
