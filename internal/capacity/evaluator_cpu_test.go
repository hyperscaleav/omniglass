package capacity

import "testing"

// The evaluator's CPU row as the bench would fit it: 0.5 ms of CPU a
// sample (0.2 of it landing it, which ingest prices), a component event evaluation that changes nothing free, and 4 ms
// more for one that opens or clears a mark; a system event 2 ms more.
func cpuRow() *EvaluatorCPURow {
	cal := func(v float64) Figure {
		return Figure{Value: v, State: Calibrated, Source: "docs/src/generated/eval-bench.json", Run: "run"}
	}
	na := Figure{State: NotApplicable}
	return &EvaluatorCPURow{
		PerSampleMs: cal(0.5),
		Kinds: []EvaluatorCPUKindRow{
			{Kind: KindComponentEvent, EvaluationMs: cal(0), TransitionMs: cal(4)},
			{Kind: KindSystemEvent, EvaluationMs: cal(0), TransitionMs: cal(2)},
			{Kind: KindComponentCalc, EvaluationMs: cal(0.5), TransitionMs: na},
			{Kind: KindSystemCalc, EvaluationMs: cal(0), TransitionMs: na},
		},
	}
}

func cpuCosts(row *EvaluatorCPURow) SizingCosts {
	c := fullCosts()
	if row != nil {
		c.EvaluatorCPU = row.EvaluatorCPUCosts()
	}
	return c
}

func cpuRates() EvaluationRates {
	k := KindRates{ComponentEvent: 0.01, SystemEvent: 0.02, ComponentCalc: 0.004, SystemCalc: 0.001}
	return EvaluationRates{PerSystem: k.Total(), CalcPerSystem: 0.005, From: EvaluationsMeasured, ByKind: k,
		TransitionsByKind: KindRates{ComponentEvent: 0.004, SystemEvent: 0.001}, TransitionsFrom: TransitionsBench}
}

// The server's CPU for the evaluator is priced by the samples and the
// transitions, not by one cost for every evaluation (#3454): an evaluation
// that changes nothing costs almost no CPU.
func TestModelPricesTheEvaluatorsCPUBySamplesAndTransitions(t *testing.T) {
	v := vol(230, 10, 12) // 920 samples/s
	v.Rates = cpuRates()
	f := Model(v, cpuCosts(cpuRow()), deployment(), nil)
	// ingest's own 0.0002 a sample is kept; the evaluator's part is the row.
	evaluator := (920*0.3 + 230*(0.004*4+0.001*2+0.004*0.5)) / 1000
	if want := 920*0.0002 + evaluator; !near(f.ServerCPUCores, want) {
		t.Errorf("server CPU = %v, want %v", f.ServerCPUCores, want)
	}
	// With no transitions the evaluations alone cost what the row says.
	quiet := cpuRates()
	quiet.TransitionsByKind = KindRates{}
	v.Rates = quiet
	g := Model(v, cpuCosts(cpuRow()), deployment(), nil)
	if want := 920*0.0002 + (920*0.3+230*0.004*0.5)/1000; !near(g.ServerCPUCores, want) {
		t.Errorf("quiet server CPU = %v, want %v", g.ServerCPUCores, want)
	}
}

// Transitions the load does not know are read at the bench's share of the
// evaluations, as the pipeline's formula reads them.
func TestModelReadsTransitionsAtTheBenchShare(t *testing.T) {
	c := cpuCosts(cpuRow())
	c.Pipeline.TransitionShare = KindRates{ComponentEvent: 0.5, SystemEvent: 0.1}
	r := cpuRates()
	r.TransitionsByKind, r.TransitionsFrom = KindRates{}, ""
	v := vol(230, 10, 12)
	v.Rates = r
	f := Model(v, c, deployment(), nil)
	evaluator := (920*0.3 + 230*(0.01*0.5*4+0.02*0.1*2+0.004*0.5)) / 1000
	if want := 920*0.0002 + evaluator; !near(f.ServerCPUCores, want) {
		t.Errorf("server CPU = %v, want %v", f.ServerCPUCores, want)
	}
}

// A row with a figure missing, no rate by kind, or no row at all leaves the
// price as it was: one CPU cost for every evaluation.
func TestModelKeepsThePerEvaluationCPUWhenTheRowCannotPrice(t *testing.T) {
	v := vol(230, 10, 12)
	v.Rates = cpuRates()
	old := Model(v, cpuCosts(nil), deployment(), nil).ServerCPUCores
	if want := 920*0.0002 + 230*cpuRates().PerSystem*0.0005; !near(old, want) {
		t.Fatalf("per-evaluation price = %v, want %v", old, want)
	}
	gap := cpuRow()
	gap.PerSampleMs = Figure{State: Missing, Note: "n"}
	if got := Model(v, cpuCosts(gap), deployment(), nil).ServerCPUCores; !near(got, old) {
		t.Errorf("a missing per-sample figure: %v, want %v", got, old)
	}
	gap = cpuRow()
	gap.Kinds[0].TransitionMs = Figure{State: Missing, Note: "n"}
	if got := Model(v, cpuCosts(gap), deployment(), nil).ServerCPUCores; !near(got, old) {
		t.Errorf("a missing kind figure: %v, want %v", got, old)
	}
	nokinds := cpuRates()
	nokinds.ByKind, nokinds.TransitionsByKind, nokinds.TransitionsFrom = KindRates{}, KindRates{}, ""
	v.Rates = nokinds
	if got, want := Model(v, cpuCosts(cpuRow()), deployment(), nil).ServerCPUCores, 920*0.0002+230*nokinds.PerSystem*0.0005; !near(got, want) {
		t.Errorf("no rate by kind: %v, want %v", got, want)
	}
}

// The row's CPU is read on this host by the speed ratio, as the unit costs.
func TestEvaluatorCPUScalesWithHostSpeed(t *testing.T) {
	v := vol(230, 10, 12)
	v.Rates = cpuRates()
	c := cpuCosts(cpuRow())
	dep := deployment()
	base := Model(v, c, dep, nil).ServerCPUCores
	dep.Speed = HostSpeed{Ratio: 2, From: SpeedFromCalibrationLoop}
	if slow := Model(v, c, dep, nil).ServerCPUCores; !approx(slow, 2*base) {
		t.Errorf("a host twice as slow: %v cores, want twice %v", slow, base)
	}
}

func TestEvaluatorCPURowRoundTripsAndChecks(t *testing.T) {
	f := sampleFile()
	f.Classes[0].EvaluatorCPU = cpuRow()
	b, err := f.JSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseUnitCosts(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Classes[0].EvaluatorCPU == nil || !SizingFromFile(got).EvaluatorCPU.Measured {
		t.Fatalf("the row is not read: %+v", got.Classes[0].EvaluatorCPU)
	}
	f.Classes[0].EvaluatorCPU.PerSampleMs = Figure{State: Calibrated}
	b, _ = f.JSON()
	if _, err := ParseUnitCosts(b); err == nil {
		t.Error("a calibrated figure with no source parsed")
	}
}

// The steps' CPU factor corrects a per-evaluation price against what the
// bench measured. The fitted row is that fit already, so the factor is laid
// on the rest of the server's CPU (ingest) and not on the evaluator's.
func TestFittedEvaluatorCPUIsNotFactoredAgain(t *testing.T) {
	v := vol(230, 10, 12)
	v.Rates = cpuRates()
	c := cpuCosts(cpuRow())
	c.Queues = map[Queue]QueueCapacity{QueueServerCPU: {Factors: []FleetPoint{{Systems: 100, Value: 2}}}}
	got := Model(v, c, deployment(), nil).ServerCPUCores
	evaluator := (920*0.3 + 230*(0.004*4+0.001*2+0.004*0.5)) / 1000
	if want := 2*920*0.0002 + evaluator; !near(got, want) {
		t.Errorf("server CPU = %v, want %v: ingest doubled, the evaluator's as fitted", got, want)
	}
}
