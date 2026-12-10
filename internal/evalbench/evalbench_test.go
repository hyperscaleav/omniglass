package evalbench

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

func TestSummarizeIsNearestRankWithTheMaximum(t *testing.T) {
	t.Parallel()
	s := make([]time.Duration, 100)
	for i := range s {
		s[len(s)-1-i] = time.Duration(i+1) * time.Millisecond
	}
	got := Summarize(s)
	if got.N != 100 || got.P50Ms != 50 || got.P99Ms != 99 || got.MaxMs != 100 {
		t.Fatalf("summary = %+v, want n 100, p50 50 ms, p99 99 ms, max 100 ms", got)
	}
	if (Summarize(nil) != Latency{}) {
		t.Fatal("no samples should summarize to zero")
	}
	if one := Summarize([]time.Duration{7 * time.Millisecond}); one.P50Ms != 7 || one.P99Ms != 7 || one.MaxMs != 7 {
		t.Fatalf("one sample = %+v, want it at every rank", one)
	}
}

func TestPerAndRateAreZeroOverNothing(t *testing.T) {
	t.Parallel()
	if per(10, 0) != 0 || rate(10, 0) != 0 {
		t.Fatal("a cost over no evaluations, or a rate over no time, should be zero")
	}
	if per(10, 4) != 2.5 || rate(30, 2*time.Second) != 15 {
		t.Fatalf("per(10, 4) = %v, rate(30, 2 s) = %v; want 2.5 and 15", per(10, 4), rate(30, 2*time.Second))
	}
}

// The digest hashes sections in order, each under its name: the same rows
// hash the same, a changed value or a row moved to another section does not.
func TestDigestIsStableAndSeesARowMove(t *testing.T) {
	t.Parallel()
	names := []string{"alarms", "events"}
	a := hashSections(names, [][]string{{"component\tproj-1\tlamp-out\thigh\topen\t1"}, {"e\t2"}})
	b := hashSections(names, [][]string{{"component\tproj-1\tlamp-out\thigh\topen\t1"}, {"e\t2"}})
	if a.SHA256 != b.SHA256 || a.Rows["alarms"] != 1 || a.Rows["events"] != 1 {
		t.Fatalf("one input hashed twice: %+v, %+v", a, b)
	}
	cleared := hashSections(names, [][]string{{"component\tproj-1\tlamp-out\thigh\tcleared\t1"}, {"e\t2"}})
	moved := hashSections(names, [][]string{{"component\tproj-1\tlamp-out\thigh\topen\t1", "e\t2"}, nil})
	if cleared.SHA256 == a.SHA256 || moved.SHA256 == a.SHA256 {
		t.Fatal("a changed row, or a row moved between sections, hashed the same")
	}
}

// testFleet is two fault units and a calc unit, on three phases.
func testFleet() ([]Unit, int) {
	units := []Unit{
		{Kind: unitComponentKey, Levels: 2, Series: []int{0}},
		{Kind: unitSystemPicture, Levels: 2, Series: []int{1, 2, 3}},
		{Kind: unitSystemCalc, Levels: 4, Series: []int{4}},
	}
	return units, 5
}

// streamHash is every sample of secs seconds after the prime, hashed.
func streamHash(cfg StreamConfig, secs int) string {
	units, n := testFleet()
	s := NewStream(cfg, units, n)
	h := sha256.New()
	fmt.Fprint(h, hashed(s.Prime()))
	for sec := range secs {
		fmt.Fprint(h, sec, hashed(s.Step(sec)))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// hashed is samples as the pinned hashes print them: the fields a sample
// had before a churn was marked on it (#3454), which a stream with no churn
// never sets.
func hashed(samples []Sample) any {
	type sample struct {
		Series, Unit, Level int
		Changed             bool
	}
	out := make([]sample, len(samples))
	for i, s := range samples {
		out[i] = sample{s.Series, s.Unit, s.Level, s.Changed}
	}
	return out
}

func TestStreamIsDeterministicBySeed(t *testing.T) {
	t.Parallel()
	cfg := StreamConfig{Seed: 7, Cadence: 3, ChangeEvery: 30, FaultHold: 6}
	if a, b := streamHash(cfg, 500), streamHash(cfg, 500); a != b {
		t.Fatalf("one seed gave two streams: %s, %s", a, b)
	}
	other := cfg
	other.Seed = 8
	if streamHash(cfg, 500) == streamHash(other, 500) {
		t.Fatal("two seeds gave one stream")
	}
}

// Each unit is sampled once per cadence, on its own phase, and changes only
// then; a fault holds for FaultHold and recovers, and any change is held
// FaultHold before the next; a sample is Changed exactly when its level
// moved since the series last carried one.
func TestStreamSamplesAtTheCadenceAndScriptsFaults(t *testing.T) {
	t.Parallel()
	units, n := testFleet()
	cfg := StreamConfig{Seed: 3, Cadence: 3, ChangeEvery: 6, FaultHold: 6}
	s := NewStream(cfg, units, n)
	prime := s.Prime()
	if len(prime) != n {
		t.Fatalf("the prime carried %d samples, want every series once (%d)", len(prime), n)
	}
	for _, p := range prime {
		if !p.Changed || p.Level != 0 {
			t.Fatalf("a primed sample %+v, want level 0, changed", p)
		}
	}
	last := map[int]int{}
	for _, p := range prime {
		last[p.Series] = p.Level
	}
	level := make([]int, len(units))
	changedAt := make([]int, len(units))
	for u := range changedAt {
		changedAt[u] = -cfg.FaultHold
	}
	faulted, recovered, moved := 0, 0, 0
	for sec := range 3000 {
		for _, smp := range s.Step(sec) {
			if smp.Unit%cfg.Cadence != sec%cfg.Cadence {
				t.Fatalf("unit %d sampled at second %d, off its phase", smp.Unit, sec)
			}
			if smp.Changed != (last[smp.Series] != smp.Level) {
				t.Fatalf("second %d: %+v, but the series last carried level %d", sec, smp, last[smp.Series])
			}
			last[smp.Series] = smp.Level
		}
		for u := range units {
			lvl := s.Level(u)
			if lvl == level[u] {
				continue
			}
			if u%cfg.Cadence != sec%cfg.Cadence {
				t.Fatalf("unit %d changed at second %d, off its phase", u, sec)
			}
			held := sec - changedAt[u]
			switch {
			case units[u].Kind == unitSystemCalc:
				moved++
				if held < cfg.FaultHold {
					t.Fatalf("calc unit %d moved again after %d s, want at least %d", u, held, cfg.FaultHold)
				}
			case lvl == 0:
				recovered++
				if held != cfg.FaultHold {
					t.Fatalf("unit %d held its fault %d s, want %d", u, held, cfg.FaultHold)
				}
			default:
				faulted++
				if held < cfg.FaultHold {
					t.Fatalf("unit %d faulted %d s after recovering, want at least %d", u, held, cfg.FaultHold)
				}
			}
			level[u], changedAt[u] = lvl, sec
		}
	}
	if faulted == 0 || recovered == 0 || moved == 0 {
		t.Fatalf("3000 s faulted %d times, recovered %d, moved a calc unit %d; want each", faulted, recovered, moved)
	}
}

// The hold outlasts the longest sustain, three of each tick and a margin,
// on the cadence.
func TestFaultHoldOutlastsSustainAndTicks(t *testing.T) {
	t.Parallel()
	if got := faultHold(15, 1, 5, 30); got != 60 {
		t.Fatalf("the shipped rules' hold = %d s, want 60 (15 + 3 + 15 + 10, on 30 s)", got)
	}
	if got := faultHold(0.5, 1, 1, 3); got != 9 {
		t.Fatalf("a short hold = %d s, want 9 (1 + 3 + 3 + 2, on 3 s)", got)
	}
}

func TestBatchesNeverSplitAUnit(t *testing.T) {
	t.Parallel()
	var samples []Sample
	for u := range 10 {
		for range u%3 + 1 {
			samples = append(samples, Sample{Unit: u})
		}
	}
	bs := batches(samples, 4)
	total := 0
	for i, b := range bs {
		total += len(b)
		if i > 0 && bs[i-1][len(bs[i-1])-1].Unit == b[0].Unit {
			t.Fatalf("unit %d split across batches %d and %d", b[0].Unit, i-1, i)
		}
		if i < len(bs)-1 && len(b) < 4 {
			t.Fatalf("batch %d closed at %d rows, under the 4 asked", i, len(b))
		}
	}
	if total != len(samples) {
		t.Fatalf("batches carried %d samples of %d", total, len(samples))
	}
}

// A change awaits what each of its unit's rules should then read, and an
// outcome is timed from the commit that carried it.
func TestOutcomesAwaitAndTimeWhatAChangeSets(t *testing.T) {
	t.Parallel()
	f := &Fleet{Series: []Series{{Lane: rules.LaneMetric, Key: "storage-utilization", Num: []float64{0.5, 0.99}}}}
	u := Unit{Kind: unitComponentKey, Levels: 2, Series: []int{0},
		Firing: []firingExpect{{Kind: storage.EvalComponentEvent, Rule: "r", Owner: "c", Want: []int{0, 1}}},
		Calc:   []calcExpect{{Kind: storage.EvalComponentCalc, Rule: "peak", Owner: "c", Series: 0}}}
	commit := time.Unix(100, 0)
	es := expectationsOf(f, u, 1, false, commit)
	if len(es) != 2 || !es[0].wantFiring || es[1].wantValue != 0.99 {
		t.Fatalf("expectations = %+v, want a firing and the value 0.99", es)
	}
	o := newOutcomes()
	for _, e := range es {
		o.expect(e)
	}
	fire := outcomeKey{storage.EvalComponentEvent, "r", "c"}
	peak := outcomeKey{storage.EvalComponentCalc, "peak", "c"}
	o.reached(map[outcomeKey]bool{}, map[outcomeKey]float64{peak: 0.5}, commit.Add(time.Second))
	if len(o.pending) != 2 {
		t.Fatalf("%d pending, want both still awaited (no firing, the old value)", len(o.pending))
	}
	o.reached(map[outcomeKey]bool{fire: true}, map[outcomeKey]float64{peak: 0.99}, commit.Add(3*time.Second))
	if len(o.pending) != 0 || o.latency[storage.EvalComponentEvent][0] != 3*time.Second || o.latency[storage.EvalComponentCalc][0] != 3*time.Second {
		t.Fatalf("pending %v, latencies %v; want both reached at 3 s", o.pending, o.latency)
	}
	o.expect(es[0])
	o.expect(es[0])
	if o.superseded[storage.EvalComponentEvent] != 1 || len(o.pending) != 1 {
		t.Fatalf("a second change before the first's outcome: superseded %v, pending %d; want 1 and 1", o.superseded, len(o.pending))
	}
}

// An outcome never reached is named by its rule, owner, series, the level
// its change set and the second it landed in, so a run's drain can say which
// ones it waited on (#3476).
func TestAwaitedLinesNameEachOutcomeStillAwaited(t *testing.T) {
	t.Parallel()
	f := &Fleet{Series: []Series{{Lane: rules.LaneMetric, Key: "battery-charge", Num: []float64{0.5, 0.05}}},
		Units: []Unit{{Kind: unitComponentKey, OwnerName: "stage-mic-1", Levels: 2, Series: []int{0}}}}
	o := newOutcomes()
	o.expect(expectation{kind: storage.EvalComponentEvent, rule: "battery-low", owner: "c", wantFiring: true, unit: 0, level: 1, sec: 300,
		committed: time.Unix(100, 0).UTC(), burst: true})
	got := awaitedLines(f, o.awaited())
	want := "component_event rule battery-low on c (stage-mic-1), unit 0 [battery-charge@-] to level 1: want fire, from second 300 committed 1970-01-01T00:01:40Z, burst true"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("awaitedLines = %q, want [%q]", got, want)
	}
}

// A rule's normal and fault values are found from its compiled criteria.
func TestRuleValuesFindAClearAndAFireValue(t *testing.T) {
	t.Parallel()
	r := componentRule{name: "storage-full", lane: "metric", key: "storage-utilization",
		fire: []byte(`{"expr": "value > 0.95"}`), clear: []byte(`{"expr": "value <= 0.9"}`)}
	vals, want, _, why := ruleValues(r)
	if why != "" || len(vals) != 2 || vals[0].(float64) > 0.9 || vals[1].(float64) <= 0.95 || want[1] != 1 {
		t.Fatalf("values %v, want %v, why %q; want a clearing then a firing value", vals, want, why)
	}
	if decideWant(r, vals[1]) != 1 || decideWant(r, vals[0]) != 0 || decideWant(r, 0.92) != -1 {
		t.Fatal("decideWant does not read the rule's fire, clear and hold")
	}
	window := componentRule{name: "w", lane: "metric", key: "k", fire: []byte(`{"expr": "growth(window) > 0.25"}`), clear: []byte("null")}
	vals, want, steady, why := ruleValues(window)
	if why != "" || want != nil || len(vals) != 1 || steady == "" {
		t.Fatalf("a rule reading a window: values %v, want %v, steady %q, why %q; want its key landed steadily and no firing expected", vals, want, steady, why)
	}
}

// Each key is landed by the writer class that owns it: the push lane for a
// collected key, an outpost's probe lane under an endpoint, the process for a
// platform key; a probe key bound where no endpoint names an instance, and a
// command's lifecycle event, have none.
func TestEachKeyIsLandedByItsWriterClass(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		key, instance string
		want          Writer
		refused       bool
	}{
		{"storage-utilization", "", WriterPush, false},
		{"endpoint-reachable", "icmp", WriterProbe, false},
		{"endpoint-reachable", "", 0, true},
		{"checkin-age", "", WriterPlatform, false},
		{"command-settled", "", 0, true},
	} {
		got, why := writerOf(componentRule{key: c.key, instance: c.instance})
		if (why != "") != c.refused || (!c.refused && got != c.want) {
			t.Errorf("%s on %q: writer %d, why %q; want writer %d, refused %v", c.key, c.instance, got, why, c.want, c.refused)
		}
	}
}

// Every statement lands on a named row: a tick's own statements are split
// over the kinds it claims for by their evaluations, the landing has its
// own row, and the run's WAL goes to the rows by statement share.
func TestCostsNameEveryRowAndSplitTheClaims(t *testing.T) {
	t.Parallel()
	var b [nPhases][nKinds]bucket
	b[PhaseIngest][0].statements.Store(10)
	b[PhaseCalc][0].statements.Store(40)
	b[PhaseCalc][kindIndex(storage.EvalComponentCalc)].statements.Store(20)
	b[PhaseCalc][kindIndex(storage.EvalComponentCalc)].evaluations.Store(1)
	b[PhaseCalc][kindIndex(storage.EvalSystemCalc)].statements.Store(30)
	b[PhaseCalc][kindIndex(storage.EvalSystemCalc)].evaluations.Store(3)
	rows := costs(&b, 1000)
	var stmts int64
	var wal float64
	claim := map[storage.EvalKind]int64{}
	for _, r := range rows {
		if r.Role == "" || (r.Kind == "") != (r.Role == RoleLanding) {
			t.Fatalf("an anonymous row: %+v", r)
		}
		stmts += r.Statements
		wal += r.WALBytes
		if r.Role == RoleClaimOverhead {
			claim[r.Kind] = r.Statements
		}
	}
	if stmts != 100 || wal != 1000 {
		t.Fatalf("rows carry %d statements and %v WAL bytes, want 100 and 1000", stmts, wal)
	}
	if claim[storage.EvalComponentCalc] != 10 || claim[storage.EvalSystemCalc] != 30 {
		t.Fatalf("claim overhead split %v, want 10 and 30 (one evaluation to three)", claim)
	}
}

// A digest is held to the reference's, unless either wall-clock run lagged
// past the hold's margin: then the comparison is void, never a mismatch. On
// the simulated clock lag voids nothing.
func TestDigestCheckVoidsALaggedComparison(t *testing.T) {
	t.Parallel()
	first := Candidate{Name: "a", Digest: Digest{SHA256: "x"}}
	margin := holdMargin(1, 5)
	if got := digestCheck(first, Candidate{Name: "b", Digest: Digest{SHA256: "x"}}, ClockWall, margin); got.Result != DigestMatch {
		t.Fatalf("same digest: %+v", got)
	}
	if got := digestCheck(first, Candidate{Name: "b", Digest: Digest{SHA256: "y"}}, ClockWall, margin); got.Result != DigestMismatch {
		t.Fatalf("another digest: %+v", got)
	}
	lagged := Candidate{Name: "b", Digest: Digest{SHA256: "y"}, BehindMaxS: 11}
	if got := digestCheck(first, lagged, ClockWall, margin); got.Result != DigestVoid || got.Reason == "" {
		t.Fatalf("a lagged run: %+v, want void with its reason", got)
	}
	first.BehindMaxS = 30
	if got := digestCheck(first, Candidate{Name: "b", Digest: Digest{SHA256: "x"}}, ClockWall, margin); got.Result != DigestVoid {
		t.Fatalf("a lagged baseline: %+v, want void", got)
	}
	if got := digestCheck(first, lagged, ClockSim, margin); got.Result != DigestMismatch {
		t.Fatalf("a lagged simulated run: %+v, want the digests compared", got)
	}
	if got := digestCheck(first, Candidate{Name: "b", Digest: Digest{SHA256: "x"}, BehindMaxS: 600}, ClockSim, margin); got.Result != DigestMatch {
		t.Fatalf("a lagged simulated run with the same digest: %+v, want match", got)
	}
}

// digestOf hashes rows into the digest's own sections by name; a section
// not named is empty.
func digestOf(t *testing.T, rows map[string][]string) Digest {
	t.Helper()
	names := make([]string, len(digestSections))
	sections := make([][]string, len(digestSections))
	seen := 0
	for i, sec := range digestSections {
		names[i] = sec.name
		if r, ok := rows[sec.name]; ok {
			sections[i] = r
			seen++
		}
	}
	if seen != len(rows) {
		t.Fatalf("rows name a section the digest does not hash: %v", rows)
	}
	return hashSections(names, sections)
}

// A candidate that records a calc rule's state but skips writing its output
// sample differs from one that writes it, and so does one that leaves a
// stale output: the output series is in the digest, not only the state.
func TestDigestHoldsTheCalcOutputNotOnlyItsState(t *testing.T) {
	t.Parallel()
	for _, tier := range []string{"component", "system"} {
		state := map[string][]string{tier + "_calc": {"rollup\towner-1\t42.50\t"}}
		wrote := map[string][]string{tier + "_calc": state[tier+"_calc"], tier + "_calc_output": {"rollup\towner-1\t42.50"}}
		skipped, written := digestOf(t, state), digestOf(t, wrote)
		if skipped.SHA256 == written.SHA256 {
			t.Fatalf("%s: a candidate that skipped the output write hashed as one that wrote it: %s", tier, skipped.SHA256)
		}
		if written.Rows[tier+"_calc_output"] != 1 || skipped.Rows[tier+"_calc_output"] != 0 {
			t.Fatalf("%s: output rows %v and %v, want 1 and 0", tier, written.Rows, skipped.Rows)
		}
		stale := map[string][]string{tier + "_calc": state[tier+"_calc"], tier + "_calc_output": {"rollup\towner-1\t40.00"}}
		if digestOf(t, stale).SHA256 == written.SHA256 {
			t.Fatalf("%s: a stale output hashed as the current one", tier)
		}
	}
	if DigestVersion < 2 {
		t.Fatalf("digest version %d: the calc output sections are version 2", DigestVersion)
	}
}

// The report holds one replica or two (its two_replicas section), so a run of
// three is refused before it seeds anything.
func TestRunRefusesMoreThanTwoReplicas(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Replicas = 3
	if _, err := Run(t.Context(), cfg); err == nil {
		t.Fatal("a run of 3 replicas was accepted, want refused")
	}
}

// The two-replica test runs again only on a void comparison: a mismatch is
// a held comparison, so it is checked (and fails) on the run that made it.
func TestVoidedByNamesOnlyAVoidComparison(t *testing.T) {
	t.Parallel()
	rep := func(checks ...DigestCheck) Report {
		r := Report{Candidates: []Candidate{{Name: "ref", DigestCheck: DigestCheck{Result: DigestBaseline}}}}
		for i, c := range checks {
			r.Candidates = append(r.Candidates, Candidate{Name: string(rune('b' + i)), DigestCheck: c})
		}
		return r
	}
	if got := voidedBy(rep(DigestCheck{Result: DigestMatch}, DigestCheck{Result: DigestMatch})); got != "" {
		t.Fatalf("all matched: %q, want none", got)
	}
	if got := voidedBy(rep(DigestCheck{Result: DigestMismatch})); got != "" {
		t.Fatalf("a mismatch: %q, want none, so the run is checked and fails", got)
	}
	if got := voidedBy(rep(DigestCheck{Result: DigestMatch}, DigestCheck{Result: DigestVoid, Reason: "lagged: x"})); got != "c: lagged: x" {
		t.Fatalf("a void comparison: %q, want its candidate and reason", got)
	}
	if got := voidedBy(rep(DigestCheck{Result: DigestVoid, Reason: "lagged: x"}, DigestCheck{Result: DigestMismatch})); got != "" {
		t.Fatalf("a mismatch beside a void comparison: %q, want none, so the mismatch fails this run", got)
	}
}
