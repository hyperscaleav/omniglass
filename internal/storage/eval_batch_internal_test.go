package storage

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

func TestChunksSplitInOrderAndKeepEveryItem(t *testing.T) {
	t.Parallel()
	got := chunks([]int{1, 2, 3, 4, 5, 6, 7}, 3)
	if len(got) != 3 || len(got[0]) != 3 || len(got[2]) != 1 || got[2][0] != 7 {
		t.Fatalf("chunks = %v, want [1 2 3] [4 5 6] [7]", got)
	}
	if chunks([]int(nil), 3) != nil {
		t.Fatal("no items should make no batch")
	}
}

func TestEachOnRunsEveryItemOnce(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	seen := map[int]int{}
	items := make([]int, 100)
	for i := range items {
		items[i] = i
	}
	eachOn(8, items, func(i int) {
		mu.Lock()
		defer mu.Unlock()
		seen[i]++
	})
	for _, i := range items {
		if seen[i] != 1 {
			t.Fatalf("item %d ran %d times, want once", i, seen[i])
		}
	}
	eachOn(8, []int(nil), func(int) { t.Fatal("ran on no items") })
}

// A fingerprint is remembered once its batch commits, matches only the same
// inputs, and is forgotten by an evaluation that took none.
func TestFingerprintsAreRememberedAndForgotten(t *testing.T) {
	t.Parallel()
	e := newBatchEvaluator(&PG{}, "set-batch-skip", EvaluatorOptions{}.withDefaults(), batchMode{skip: true})
	if e.unchanged("calc", "r", "o", "a") {
		t.Fatal("an owner never evaluated read as unchanged")
	}
	e.remember("calc", "r", map[string]string{"o": "a"})
	if !e.unchanged("calc", "r", "o", "a") || e.unchanged("calc", "r", "o", "b") || e.unchanged("calc", "q", "o", "a") {
		t.Fatal("a remembered fingerprint matched the wrong inputs, or missed its own")
	}
	e.remember("calc", "r", map[string]string{"o": ""})
	if e.unchanged("calc", "r", "o", "a") {
		t.Fatal("an evaluation with no fingerprint left the old one standing")
	}
}

// An owner's calc fingerprint moves with an input's value, its staleness and
// a system's members, and with the rule's version, and with nothing else.
func TestCalcPrintFollowsTheInputs(t *testing.T) {
	t.Parallel()
	r := CalcRule{ID: "r", Version: 1, Reduce: rules.CalcReduce{Expr: "max(c)"}, Inputs: []rules.CalcInput{{Alias: "c", Key: "k", KeyID: "kid"}}}
	now := time.Now()
	pf := func(raw string, ts time.Time, members ...string) *calcPrefetch {
		p := &calcPrefetch{members: map[string][]calcMember{}, inputs: map[calcInputKey][]calcInputRow{}}
		for _, m := range members {
			p.members["sys"] = append(p.members["sys"], calcMember{id: m})
			p.inputs[calcInputKey{owner: m, keyID: "kid"}] = []calcInputRow{{instance: "", raw: raw, ts: ts}}
		}
		return p
	}
	base := pf("1", now, "m1").print(systemCalc, "sys", r)
	if pf("1", now.Add(time.Second), "m1").print(systemCalc, "sys", r) != base {
		t.Fatal("a newer sample of the same value moved the fingerprint")
	}
	r2 := r
	r2.Version = 2
	for name, got := range map[string]string{
		"a new value":   pf("2", now, "m1").print(systemCalc, "sys", r),
		"a stale value": pf("1", now.Add(-2*CalcStaleAfter), "m1").print(systemCalc, "sys", r),
		"a new member":  pf("1", now, "m1", "m2").print(systemCalc, "sys", r),
		"a new version": pf("1", now, "m1").print(systemCalc, "sys", r2),
	} {
		if got == base {
			t.Errorf("%s left the fingerprint as it was", name)
		}
	}
}

// The prefetch answers a read it covers, an owner with no rows included, and
// leaves any other to the database.
func TestPrefetchAnswersOnlyWhatItRead(t *testing.T) {
	t.Parallel()
	pf := &calcPrefetch{members: map[string][]calcMember{"sys": nil}, inputs: map[calcInputKey][]calcInputRow{
		{owner: "c", keyID: "k"}: nil,
	}}
	if rows, ok := pf.input(calcInputKey{owner: "c", keyID: "k"}); !ok || rows != nil {
		t.Fatal("an owner read with no rows did not answer from the prefetch")
	}
	if _, ok := pf.input(calcInputKey{owner: "c", keyID: "k", instance: "i", one: true}); ok {
		t.Fatal("a read the prefetch did not make answered from it")
	}
	if _, ok := pf.systemMembers("sys"); !ok {
		t.Fatal("a system with no members did not answer from the prefetch")
	}
	var none *calcPrefetch
	if _, ok := none.input(calcInputKey{}); ok {
		t.Fatal("no prefetch answered a read")
	}
	if calcPrefetchFrom(context.Background()) != nil {
		t.Fatal("a context with no prefetch carried one")
	}
}

func TestSetReduceCoversOnlyPlainMetricRules(t *testing.T) {
	t.Parallel()
	plain := []rules.TypedInput{{Alias: "c"}}
	if !setReduce(CalcRule{OutputLane: rules.LaneMetric}, plain) {
		t.Fatal("a plain metric rule is not the set path's")
	}
	if setReduce(CalcRule{OutputLane: rules.LaneProperty}, plain) {
		t.Fatal("a property output took the set path")
	}
	windowed := []rules.TypedInput{{Alias: "c", Window: 60}}
	if setReduce(CalcRule{OutputLane: rules.LaneMetric}, windowed) {
		t.Fatal("a windowed input took the set path")
	}
}

func TestALandingOffIngestSaysSo(t *testing.T) {
	t.Parallel()
	if judgedOffIngest(context.Background()) {
		t.Fatal("a plain landing read as judged off ingest")
	}
	if !judgedOffIngest(context.WithValue(context.Background(), judgedOffIngestKey{}, true)) {
		t.Fatal("a landing off ingest did not say so")
	}
}

// A held streak write reads back as written, a held delete as no streak, and
// the last write of a streak is the one held.
func TestHeldStreakWritesReadAsWritten(t *testing.T) {
	t.Parallel()
	var none *streakWrites
	if _, ok := none.read(streakComponent, "r", "c", ""); ok {
		t.Fatal("no buffer read a streak")
	}
	w := &streakWrites{}
	at := time.Unix(100, 0)
	w.put(streakComponent, "r", "c", "", rules.Streak{Pending: rules.Fire, Since: at})
	if s, ok := w.read(streakComponent, "r", "c", ""); !ok || s.Pending != rules.Fire || !s.Since.Equal(at) {
		t.Fatalf("a held write read %+v, %v", s, ok)
	}
	if _, ok := w.read(streakSystem, "r", "c", ""); ok {
		t.Fatal("a component streak read as a system's")
	}
	w.put(streakComponent, "r", "c", "", rules.Streak{Pending: rules.Hold})
	if s, ok := w.read(streakComponent, "r", "c", ""); !ok || s != (rules.Streak{}) || len(w.order) != 1 {
		t.Fatalf("a held delete read %+v, %v with %d writes held; want none, once", s, ok, len(w.order))
	}
}
