package evalbench

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

func ms(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }

// A run's total is put on a row by the row's share of the statements; over no
// statements there is nothing to share.
func TestApportionIsTheRowsShareOfTheRun(t *testing.T) {
	t.Parallel()
	if got := apportion(1000, 25, 100); got != 250 {
		t.Errorf("apportion(1000, 25, 100) = %v, want 250", got)
	}
	if got := apportion(1000, 0, 100); got != 0 {
		t.Errorf("a row with no statements got %v", got)
	}
	if got := apportion(1000, 5, 0); got != 0 {
		t.Errorf("over no statements got %v, want 0", got)
	}
	var b [nPhases][nKinds]bucket
	b[PhaseCalc][kindIndex(storage.EvalSystemCalc)].statements.Store(30)
	b[PhaseCalc][kindIndex(storage.EvalSystemCalc)].evaluations.Store(10)
	b[PhaseIngest][0].statements.Store(70)
	pg, io := 400.0, 8192.0
	rows := costsOf(&b, runTotals{WAL: 1000, CPUMs: 100, PGCPUMs: &pg, IOBytes: &io})
	var cpu, pgSum, ioSum float64
	for _, r := range rows {
		cpu += r.CPUMs
		if r.PGCPUMs != nil {
			pgSum += *r.PGCPUMs
		}
		if r.IOBytes != nil {
			ioSum += *r.IOBytes
		}
	}
	if math.Abs(cpu-100) > 0.01 || math.Abs(pgSum-400) > 0.01 || math.Abs(ioSum-8192) > 0.01 {
		t.Errorf("rows carry %v CPU ms, %v server CPU ms and %v I/O bytes, want the run's 100, 400 and 8192", cpu, pgSum, ioSum)
	}
	for _, r := range rows {
		if r.Kind == storage.EvalSystemCalc && r.Role == RoleEvaluation {
			if r.CPUMs != 30 || r.CPUMsPerEval != 3 || r.PGCPUMsPerEval == nil || *r.PGCPUMsPerEval != 12 || r.IOPerEval == nil || math.Abs(*r.IOPerEval-245.76) > 0.01 {
				t.Errorf("system_calc row %+v: want 30 CPU ms, 3 per evaluation, 12 server, 245.76 I/O bytes", r)
			}
		}
	}
	// With no server CPU or I/O read, the rows carry none: absent, not zero.
	for _, r := range costsOf(&b, runTotals{CPUMs: 100}) {
		if r.PGCPUMs != nil || r.IOBytes != nil || r.PGCPUMsPerEval != nil || r.IOPerEval != nil {
			t.Fatalf("a row carries a server CPU or I/O figure nobody read: %+v", r)
		}
	}
}

// The class of a window: none, short, and long from the cut, a calendar span
// being long however short.
func TestClassifyWindow(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		rolling time.Duration
		span    bool
		want    string
	}{
		{0, false, WindowNone},
		{time.Second, false, WindowShort},
		{5 * time.Minute, false, WindowShort},
		{LongWindowCut - time.Second, false, WindowShort},
		{LongWindowCut, false, WindowLong},
		{6 * time.Hour, false, WindowLong},
		{0, true, WindowLong},
		{time.Minute, true, WindowLong},
	} {
		if got := ClassifyWindow(c.rolling, c.span); got != c.want {
			t.Errorf("ClassifyWindow(%s, %v) = %s, want %s", c.rolling, c.span, got, c.want)
		}
	}
}

// A unit's wall time is shared among its rules by evaluations, each booked to
// its rule's class; a rule the fleet does not know, and evaluations that
// named no rule, are unclassified.
func TestBookClassesSharesAUnitsTimeAmongItsRules(t *testing.T) {
	t.Parallel()
	l := &ledger{classes: map[string]string{"a": WindowNone, "b": WindowLong}}
	k := kindIndex(storage.EvalComponentCalc)
	l.bookClasses(storage.EvalCost{Kind: storage.EvalComponentCalc, Evaluations: 4, Took: 400 * time.Millisecond,
		Rules: map[string]int{"a": 1, "b": 3}})
	l.bookClasses(storage.EvalCost{Kind: storage.EvalComponentCalc, Evaluations: 2, Took: 100 * time.Millisecond, Rules: map[string]int{"zzz": 2}})
	l.bookClasses(storage.EvalCost{Kind: storage.EvalComponentCalc, Evaluations: 5, Took: 50 * time.Millisecond, Rules: map[string]int{"a": 3}})
	l.bookClasses(storage.EvalCost{Kind: storage.EvalComponentCalc, Evaluations: 1, Took: 10 * time.Millisecond})
	l.bookClasses(storage.EvalCost{Kind: storage.EvalComponentCalc, Took: time.Second}) // no evaluation, no booking
	var tot [nKinds][nClasses]classTotals
	l.addClassTotals(&tot)
	get := func(c string) classTotals { return tot[k][classIndex(c)] }
	if got := get(WindowNone); got.evaluations != 4 || got.nanos != int64(100*time.Millisecond+30*time.Millisecond) {
		t.Errorf("none = %+v, want 4 evaluations (1 + 3) and 130 ms (100 + 3/5 of 50)", got)
	}
	if got := get(WindowLong); got.evaluations != 3 || got.nanos != int64(300*time.Millisecond) {
		t.Errorf("long = %+v, want 3 evaluations and 300 ms", got)
	}
	// "zzz" (2), the two a unit named none of 5 (5 - 3) and the one that named none (1).
	if got := get(WindowUnclassified); got.evaluations != 2+2+1 {
		t.Errorf("unclassified = %+v, want 5 evaluations", got)
	}
	if got := get(WindowShort); got.evaluations != 0 {
		t.Errorf("short = %+v, want none", got)
	}
}

// A kind's cost is split over its classes by wall time, per evaluation by the
// class's own evaluations; a class never evaluated has no row.
func TestWindowCostsSplitAKindByWallShare(t *testing.T) {
	t.Parallel()
	pg, io := 90.0, 900.0
	kcs := []KindCost{
		{Phase: "calc_tick", Kind: storage.EvalComponentCalc, Role: RoleEvaluation, Statements: 80, DBMs: 80, WALBytes: 800, CPUMs: 8, PGCPUMs: &pg, IOBytes: &io, WallMs: 100},
		{Phase: "calc_tick", Kind: storage.EvalComponentCalc, Role: RoleClaimOverhead, Statements: 20, DBMs: 20, WALBytes: 200, CPUMs: 2},
		{Phase: "ingest", Role: RoleLanding, Statements: 500},
	}
	var tot [nKinds][nClasses]classTotals
	k := kindIndex(storage.EvalComponentCalc)
	tot[k][classIndex(WindowNone)] = classTotals{evaluations: 30, nanos: int64(25 * time.Millisecond)}
	tot[k][classIndex(WindowLong)] = classTotals{evaluations: 10, nanos: int64(75 * time.Millisecond)}
	rows := windowCosts(kcs, tot)
	if len(rows) != 2 {
		t.Fatalf("rows %+v, want one for none and one for long", rows)
	}
	none, long := rows[0], rows[1]
	if none.WindowClass != WindowNone || long.WindowClass != WindowLong {
		t.Fatalf("classes %s, %s", none.WindowClass, long.WindowClass)
	}
	if none.Statements != 25 || none.WALBytes != 250 || none.CPUMs != 2.5 || none.WallMs != 25 || none.WallMsPerEval != 0.83 {
		t.Errorf("none = %+v, want a quarter of the kind's cost (claim overhead in) and its own 25 ms over 30 evaluations", none)
	}
	if long.Statements != 75 || long.StmtsPerEval != 7.5 || long.CPUPerEval != 0.75 || long.PGCPUPerEval == nil || *long.PGCPUPerEval != 6.75 || long.IOPerEval == nil || *long.IOPerEval != 67.5 {
		t.Errorf("long = %+v, want three quarters over 10 evaluations", long)
	}
	// Shares sum to the whole.
	if none.Statements+long.Statements != 100 || none.DBMs+long.DBMs != 100 {
		t.Errorf("statements %v and database ms %v do not add up to the kind's 100", none.Statements+long.Statements, none.DBMs+long.DBMs)
	}
	// With no wall time booked the split falls to evaluations.
	tot[k][classIndex(WindowNone)].nanos, tot[k][classIndex(WindowLong)].nanos = 0, 0
	rows = windowCosts(kcs, tot)
	if rows[0].Statements != 75 || rows[1].Statements != 25 {
		t.Errorf("by evaluations: %v and %v, want 75 and 25", rows[0].Statements, rows[1].Statements)
	}
}

// The stop rule: a step holds when no phase's p99 lag passes its tick and it
// was not cut short; the phase furthest past its tick is what lagged.
func TestStepHeldRule(t *testing.T) {
	t.Parallel()
	calc := func(p99 float64) phaseLag { return phaseLag{"calc_tick", ms(p99), time.Second} }
	sweep := func(p99 float64) phaseLag { return phaseLag{"sweep", ms(p99), 5 * time.Second} }
	ingest := func(p99 float64) phaseLag { return phaseLag{"ingest", ms(p99), time.Second} }
	for _, c := range []struct {
		name    string
		lags    []phaseLag
		aborted string
		held    bool
		phase   string
	}{
		{"everything inside its tick", []phaseLag{calc(900), sweep(4900), ingest(20)}, "", true, ""},
		{"exactly one tick holds", []phaseLag{calc(1000), sweep(5000), ingest(1000)}, "", true, ""},
		{"the calc tick passes one tick", []phaseLag{calc(1200), sweep(100), ingest(0)}, "", false, "calc_tick"},
		{"the sweep passes its own tick, not the calc's", []phaseLag{calc(100), sweep(5200), ingest(0)}, "", false, "sweep"},
		{"ingest behind its schedule", []phaseLag{calc(100), sweep(100), ingest(1500)}, "", false, "ingest"},
		{"the furthest past its tick lagged first", []phaseLag{calc(1100), sweep(9000), ingest(1500)}, "", false, "sweep"},
		{"a stream cut short does not hold", []phaseLag{calc(100), sweep(100), ingest(100)}, "ingest 40 s behind", false, ""},
	} {
		held, worst := stepHeld(c.lags, c.aborted, nil)
		if held != c.held || worst.phase != c.phase {
			t.Errorf("%s: held %v, phase %q; want %v, %q", c.name, held, worst.phase, c.held, c.phase)
		}
	}
}

// A candidate's run becomes a step by its p99s against the cadences, with its
// database time per second by phase and its CPU in millicores; the bottleneck is
// the first step that did not hold.
func TestStepsAndTheBottleneck(t *testing.T) {
	t.Parallel()
	cfg := DefaultConfig()
	fleet := &Fleet{Units: make([]Unit, 3), Series: make([]Series, 4)}
	pg := 0.25
	run := func(calcP99, sweepP99, ingestP99 float64) Candidate {
		return Candidate{Name: "production", WallSeconds: 60, DrainSeconds: 0, EvalsPerS: 50, CalcTickLag: Latency{N: 60, P99Ms: calcP99}, SweepLag: Latency{N: 12, P99Ms: sweepP99},
			IngestStartLag: Latency{N: 60, P99Ms: ingestP99}, Phases: []PhaseCost{{Phase: "ingest", DBMs: 3000}, {Phase: "calc_tick", DBMs: 30000}, {Phase: "sweep", DBMs: 600}},
			Resources: &Resources{Seconds: 60, EvaluatorCPUMs: 6000, PostgresCPUMs: &[]float64{15000}[0]}}
	}
	_ = pg
	good, bad := run(300, 900, 5), run(1800, 2000, 40)
	g := stepOf(3000, fleet, good, cfg)
	b := stepOf(6000, fleet, bad, cfg)
	if !g.Held || g.Verdict != "held" || g.Units != 3 || g.Series != 4 || g.EvaluatorMillicores != 100 || g.PostgresMillicores == nil || *g.PostgresMillicores != 250 {
		t.Errorf("held step = %+v", g)
	}
	if g.DBMsPerS["calc_tick"] != 500 || g.DBMsPerS["ingest"] != 50 || g.DBMsPerS["sweep"] != 10 {
		t.Errorf("database ms per second = %v, want calc 500, ingest 50, sweep 10", g.DBMsPerS)
	}
	if b.Held || !strings.Contains(b.Verdict, "calc_tick") {
		t.Errorf("lagged step = %+v, want the calc tick named", b)
	}
	res := &CapacityResult{Candidate: "production", Replicas: 1, Steps: []CapacityStep{g, b}}
	finishCapacity(res, cfg, map[int]Candidate{0: good, 1: bad})
	if res.LargestHeld != 3000 || res.Next == nil || res.Next.Systems != 6000 || res.Next.Phase != "calc_tick" || res.Next.LagRatio != 1.8 ||
		res.Next.PhaseDBMsPerS != 500 || res.Next.TotalDBMsPerS != 560 || res.Next.EvaluatorMillicores != 100 {
		t.Errorf("result = %+v next %+v, want 3,000 held, the calc tick at 1.8 ticks and 500 of 560 database ms/s at 6,000", res, res.Next)
	}
	// Every step held: the ceiling is above the steps, there is no bottleneck.
	all := &CapacityResult{Steps: []CapacityStep{g}}
	finishCapacity(all, cfg, map[int]Candidate{0: good})
	if all.LargestHeld != 3000 || all.Next != nil {
		t.Errorf("all held = %+v next %+v", all, all.Next)
	}
	// The first step failing: nothing held.
	none := &CapacityResult{Steps: []CapacityStep{b}}
	finishCapacity(none, cfg, map[int]Candidate{0: bad})
	if none.LargestHeld != 0 || none.Next == nil || none.Next.Systems != 6000 {
		t.Errorf("none held = %+v next %+v", none, none.Next)
	}
	// A stream cut short is ingest falling behind.
	cut := good
	cut.Aborted = "ingest started 40 s behind"
	cs := stepOf(9000, fleet, cut, cfg)
	if cs.Held || cs.Verdict != cut.Aborted {
		t.Errorf("a cut-short step = %+v", cs)
	}
	if bn := bottleneckOf(cs, cfg, cut); bn.Phase != "ingest" {
		t.Errorf("bottleneck of a cut-short stream = %+v, want ingest", bn)
	}
}

func TestValidSteps(t *testing.T) {
	t.Parallel()
	for _, ok := range [][]int{{3000}, {3000, 6000, 12000}} {
		if err := validSteps(ok); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][]int{nil, {0}, {6000, 3000}, {3000, 3000}, {-1, 5}} {
		if err := validSteps(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// The linux process table: a command with spaces and parentheses in it, the
// parent and the CPU ticks; a postmaster's CPU is its subtree's.
func TestProcStatAndSubtreeCPU(t *testing.T) {
	t.Parallel()
	line := "1234 (postgres: (checkpointer)) S 100 1234 1234 0 -1 4194560 100 0 0 0 7 3 0 0 20 0 1 0 1000 1 1 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0"
	s, ok := parseProcStat(line)
	if !ok || s.comm != "postgres: (checkpointer)" || s.ppid != 100 || s.cpuTicks != 10 {
		t.Fatalf("parsed %+v ok %v, want comm, parent 100 and 7+3 ticks", s, ok)
	}
	if _, ok := parseProcStat("1 (x) S 0"); ok {
		t.Error("a short line parsed")
	}
	table := map[int]procStat{
		100: {comm: "postgres", ppid: 1, cpuTicks: 5},
		101: {comm: "postgres: walwriter", ppid: 100, cpuTicks: 10},
		102: {comm: "postgres: backend", ppid: 100, cpuTicks: 20},
		103: {comm: "postgres: worker", ppid: 102, cpuTicks: 40},
		200: {comm: "other", ppid: 1, cpuTicks: 1000},
	}
	if got := subtreeTicks(table, 100); got != 75 {
		t.Errorf("subtree of the postmaster = %d ticks, want 75", got)
	}
}

func TestResourcesMillicores(t *testing.T) {
	t.Parallel()
	r := Resources{Seconds: 50, EvaluatorCPUMs: 12500}
	if r.EvaluatorMillicores() != 250 || r.PostgresMillicores() != nil || r.IOBytes() != nil {
		t.Errorf("%+v: %v millicores, server %v, I/O %v", r, r.EvaluatorMillicores(), r.PostgresMillicores(), r.IOBytes())
	}
	pg, rd, wr := 5000.0, 1000.0, 500.0
	r.PostgresCPUMs, r.IOReadBytes, r.IOWriteBytes = &pg, &rd, &wr
	if m := r.PostgresMillicores(); m == nil || *m != 100 || *r.IOBytes() != 1500 {
		t.Errorf("%+v: server %v, I/O %v", r, r.PostgresMillicores(), r.IOBytes())
	}
	if millicores(10, 0) != 0 {
		t.Error("CPU over no time is not zero")
	}
}

// A growth past the scenario's per-plan maximum is split into the fewest
// even chunks, each within it, together the whole difference.
func TestGrowChunksStayWithinTheMaximum(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		diff, limit int
		want        []int
	}{
		{12000, 10000, []int{6000, 6000}},
		{24000, 10000, []int{8000, 8000, 8000}},
		{10000, 10000, []int{10000}},
		{25, 10, []int{9, 8, 8}},
		{5, 10, []int{5}},
	} {
		got := growChunks(c.diff, c.limit)
		if !slices.Equal(got, c.want) {
			t.Errorf("growChunks(%d, %d) = %v, want %v", c.diff, c.limit, got, c.want)
		}
	}
	if scenarioMax != scenario.MaxSystems {
		t.Errorf("the bound is %d, not the scenario's %d", scenarioMax, scenario.MaxSystems)
	}
}

// A step that did not run is not a bottleneck: it carries its error and the
// result's largest held and bottleneck come from the steps that ran.
func TestFailedStepIsNotABottleneck(t *testing.T) {
	t.Parallel()
	res := &CapacityResult{Steps: []CapacityStep{{Systems: 3000, Held: true}, {Systems: 6000, Verdict: "failed", Failed: "boom"}}}
	finishCapacity(res, Config{}, nil)
	if res.LargestHeld != 3000 || res.Next != nil {
		t.Errorf("largest %d, bottleneck %+v, want 3000 and none", res.LargestHeld, res.Next)
	}
}

// A fleet seeds beside the one it grows from, under names of their own: no
// name a location, system, component or pusher is created under is shared.
func TestGrowPlanNamesNothingTheFirstPlanDid(t *testing.T) {
	t.Parallel()
	a, err := scenarioPlan("", 40)
	if err != nil {
		t.Fatal(err)
	}
	b := growPlan(a, "g40-")
	names := func(p *scenario.Plan) map[string]bool {
		out := map[string]bool{}
		for _, s := range p.Sites {
			out[s.Name] = true
			for _, bd := range s.Buildings {
				out[bd.Name] = true
			}
			for _, sys := range s.Systems {
				for _, n := range []string{sys.Name, sys.Floor, sys.Room} {
					out[n] = true
				}
			}
			for _, ps := range s.Pushers {
				out[ps.Name] = true
			}
		}
		return out
	}
	an, bn := names(a), names(b)
	if len(an) == 0 || len(bn) != len(an) {
		t.Fatalf("%d names and %d grown names", len(an), len(bn))
	}
	for n := range bn {
		if an[n] {
			t.Errorf("%q is in both plans", n)
		}
		if !strings.HasPrefix(n, "g40-") {
			t.Errorf("%q is not prefixed", n)
		}
	}
	// The original is untouched, and a pusher's systems are the grown names.
	if !names(a)[a.Sites[0].Name] || strings.HasPrefix(a.Sites[0].Name, "g40-") {
		t.Error("growPlan changed the plan it copied")
	}
	sys := map[string]bool{}
	for _, s := range b.Sites {
		for _, y := range s.Systems {
			sys[y.Name] = true
		}
	}
	for _, s := range b.Sites {
		for _, ps := range s.Pushers {
			for _, n := range ps.Systems {
				if !sys[n] {
					t.Errorf("pusher %s speaks for %q, which is not a system of the plan", ps.Name, n)
				}
			}
		}
	}
	if b.Size != a.Size || b.Totals.Systems != a.Totals.Systems {
		t.Error("the grown plan is not the same size")
	}
}

// The capacity section of a merge takes runs that carry capacity results and
// no candidates, and holds no digest.
func TestMergeTakesACapacitySection(t *testing.T) {
	t.Parallel()
	r1 := capacityRun(2.3)
	r2 := capacityRun(2.3)
	r2.Settings.Replicas = 2
	r2.Capacity = []CapacityResult{{Candidate: "production", Replicas: 2, LargestHeld: 3000}}
	m, err := Merge([]SectionInput{{SectionCapacity, []Report{r1, r2}}}, "VM", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Sections) != 1 || m.Sections[0].ID != SectionCapacity || m.Sections[0].Title != "Capacity" || !m.Sections[0].Measurement || len(m.Sections[0].Runs) != 2 {
		t.Fatalf("sections = %+v", m.Sections)
	}
	if m.Sections[0].Runs[1].Capacity[0].Replicas != 2 {
		t.Error("the capacity results did not survive the merge")
	}
}

// A fleet of one standard keeps every system's name and place and makes it
// one of the standard, with that standard's slots and components.
func TestOneStandardMakesEverySystemOne(t *testing.T) {
	t.Parallel()
	p, err := scenarioPlan("", 40)
	if err != nil {
		t.Fatal(err)
	}
	q, err := oneStandard(p, "mr65")
	if err != nil {
		t.Fatal(err)
	}
	var model *scenario.SystemPlan
	n := 0
	for i, s := range q.Sites {
		for j, sys := range s.Systems {
			if model == nil {
				model = &q.Sites[i].Systems[j]
			}
			n++
			if sys.Standard != "mr65" || len(sys.Slots) != len(model.Slots) || sys.Name != p.Sites[i].Systems[j].Name || sys.Room != p.Sites[i].Systems[j].Room {
				t.Fatalf("system %+v, want an mr65 under its own name and room", sys)
			}
		}
	}
	if n != 40 {
		t.Fatalf("%d systems, want 40", n)
	}
	if p.Sites[0].Systems[0].Standard == "mr65" && p.Sites[0].Systems[1].Standard == "mr65" {
		t.Log("the plan began with mr65s already")
	}
	if _, err := oneStandard(p, "no-such-standard"); err == nil {
		t.Error("a standard the plan does not hold was taken")
	}
}

// A fleet names its scenario and its standard (#3391): the corporate mix
// keeps the database it always had, and a standard of another scenario, named
// as a variant of its parent, is the standard it resolves to, in a database of
// its own.
func TestFleetOfNamesItsScenarioAndStandard(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		cfg  Config
		want fleetOf
		db   string
	}{
		{Config{}, fleetOf{Scenario: "corporate"}, "evalbench_fleet_300"},
		{Config{Standard: "mr65"}, fleetOf{Scenario: "corporate", Standard: "mr65"}, "evalbench_fleet_300_mr65"},
		{Config{Scenario: "university", Standard: "classroom/small"}, fleetOf{Scenario: "university", Standard: "small-classroom"}, "evalbench_fleet_university_300_small_classroom"},
		{Config{Scenario: "university"}, fleetOf{Scenario: "university"}, "evalbench_fleet_university_300"},
	} {
		got, err := c.cfg.fleetOf()
		if err != nil || got != c.want {
			t.Errorf("%+v names the fleet %+v (%v), want %+v", c.cfg, got, err, c.want)
			continue
		}
		if db := fleetDBFor(300, got); db != c.db {
			t.Errorf("%+v is held in %s, want %s", got, db, c.db)
		}
	}
	for _, cfg := range []Config{{Scenario: "university", Standard: "classroom/huge"}, {Scenario: "no-such-scenario"}, {Standard: "classroom/small"}} {
		if got, err := cfg.fleetOf(); err == nil {
			t.Errorf("%+v names the fleet %+v, want it refused", cfg, got)
		}
	}
}

// A fleet of one university variant is every system made that variant,
// with the slots, as many of each as it takes, of its first system.
func TestOneStandardMakesEverySystemAUniversityVariant(t *testing.T) {
	t.Parallel()
	p, err := scenarioPlan("university", 40)
	if err != nil {
		t.Fatal(err)
	}
	q, err := oneStandard(p, "large-classroom")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range q.Sites {
		for _, sys := range s.Systems {
			speakers := 0
			for _, f := range sys.Slots {
				if f.Slot == "speakers" {
					speakers = f.Count
				}
			}
			if sys.Standard != "large-classroom" || speakers != 4 {
				t.Fatalf("system %s is %s with %d speakers, want a large classroom with 4", sys.Name, sys.Standard, speakers)
			}
		}
	}
}

// The verdict reads the steady state: a burst's sweeps (from its start until
// its queue drained) are left out of the sweep p99 and reported apart, so one
// slow sweep as every sustained fault matures at once is not the run's p99.
// A burst whose queue never drained still does not hold.
func TestCapacityVerdictLeavesTheBurstOut(t *testing.T) {
	t.Parallel()
	burst := t0.Add(60 * time.Second)
	// Sixty steady sweeps of 430 ms every 5 s, and one of 5,036 ms as the
	// burst's faults mature, 20 s into it.
	var sweeps []timedPass
	for i := range 60 {
		sweeps = append(sweeps, timedPass{at: t0.Add(time.Duration(i*5) * time.Second), took: ms(430)})
	}
	sweeps[16] = timedPass{at: burst.Add(20 * time.Second), took: ms(5036)}
	drained := Backlog{PeakDepth: 400, PeakAtS: 21, Drained: true, DrainS: 9}
	steady, sb := splitBurst(sweeps, burst, drained)
	if sb == nil || sb.Sweeps != 6 || sb.SweepMaxMs != 5036 || sb.DrainS != 30 || !sb.Drained {
		t.Fatalf("burst = %+v, want the 6 sweeps from its start to 30 s on, their max 5,036 ms, drained in 30 s", sb)
	}
	if len(steady) != 54 || Summarize(steady).MaxMs != 430 {
		t.Fatalf("steady = %d sweeps, max %v ms; want 54 of 430 ms", len(steady), Summarize(steady).MaxMs)
	}
	sweepLag := func(d []time.Duration) phaseLag { return phaseLag{"sweep", ms(Summarize(d).P99Ms), 5 * time.Second} }
	all := make([]time.Duration, len(sweeps))
	for i, s := range sweeps {
		all[i] = s.took
	}
	if held, _ := stepHeld([]phaseLag{sweepLag(all)}, "", nil); held {
		t.Fatal("every sweep read together held, want the burst's 5,036 ms sweep to pass the tick")
	}
	if held, worst := stepHeld([]phaseLag{sweepLag(steady)}, "", sb); !held {
		t.Fatalf("the steady sweeps with a drained burst: lagged %+v, want held", worst)
	}
	// A burst that never drained runs to the run's end and does not hold.
	_, open := splitBurst(sweeps, burst, Backlog{PeakDepth: 400, PeakAtS: 21, DrainS: 60})
	if open.Drained || open.Sweeps != 48 {
		t.Fatalf("an undrained burst = %+v, want every sweep from its start, not drained", open)
	}
	if held, _ := stepHeld([]phaseLag{sweepLag(steady)}, "", open); held {
		t.Fatal("a burst whose queue never drained held, want not held")
	}
	// A slow sweep outside the burst is the steady state's and lags.
	slow := append([]timedPass{}, sweeps...)
	slow[2].took = ms(5200)
	steady, _ = splitBurst(slow, burst, drained)
	if held, worst := stepHeld([]phaseLag{sweepLag(steady)}, "", sb); held || worst.phase != "sweep" {
		t.Fatalf("a slow steady sweep: held %v, %+v; want the sweep lagged", held, worst)
	}
	// No burst: every sweep is the steady state's.
	if steady, sb := splitBurst(sweeps, time.Time{}, Backlog{}); sb != nil || len(steady) != 60 {
		t.Fatalf("no burst: %d steady, burst %+v; want all 60, none", len(steady), sb)
	}
	// A step reads its candidate's steady sweeps and carries the burst.
	cfg, fleet := DefaultConfig(), &Fleet{}
	steadyLag := Latency{N: 54, P50Ms: 430, P99Ms: 430, MaxMs: 430}
	c := Candidate{CalcTickLag: Latency{N: 60, P99Ms: 300}, SweepLag: Latency{N: 60, P99Ms: 5036, MaxMs: 5036}, SteadySweepLag: &steadyLag, SweepBurst: sb}
	if st := stepOf(6000, fleet, c, cfg); !st.Held || st.SweepLag.P99Ms != 430 || st.Burst == nil || st.Burst.SweepMaxMs != 5036 {
		t.Errorf("a step with a drained burst = %+v burst %+v, want held on the steady 430 ms with the burst apart", st, st.Burst)
	}
	c.SweepBurst = open
	st := stepOf(6000, fleet, c, cfg)
	if st.Held || !strings.Contains(st.Verdict, "burst") {
		t.Errorf("a step whose burst never drained = %+v, want not held, the burst named", st)
	}
	if bn := bottleneckOf(st, cfg, c); bn.Phase != PhaseDrain.String() {
		t.Errorf("bottleneck of an undrained burst = %+v, want the outbox drain", bn)
	}
}
