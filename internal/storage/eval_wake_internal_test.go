package storage

import (
	"testing"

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

// The owner skip passes over a series only at the value it was last evaluated
// at, and only when that evaluation settled it; a new epoch or a move forgets.
func TestOwnerPrintsSkipOnlySettledUnchangedSeries(t *testing.T) {
	t.Parallel()
	o := newOwnerPrints()
	m := seriesMark{rules.LaneMetric, "c", "rtt", "", "s"}
	o.at("e1")
	if o.unchanged(m, "1") {
		t.Fatal("a series never evaluated read as unchanged")
	}
	o.remember(m, "1", false)
	if o.unchanged(m, "1") {
		t.Fatal("a series whose evaluation left a streak pending was skipped")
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
