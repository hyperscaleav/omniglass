package capacity

import (
	"bytes"
	"testing"
)

func sampleFile() UnitCostFile {
	cal := func(v float64) Figure {
		return Figure{Value: v, State: Calibrated, Source: "docs/src/generated/x.json", Run: "run 1"}
	}
	miss := Figure{State: Missing, Note: "not benched"}
	return UnitCostFile{GeneratedBy: UnitCostsGeneratedBy, Classes: []ClassCosts{{
		Host: HostRecord{Name: "8 cores, 16 GiB", Cores: 8, RAMBytes: 16 << 30},
		Operations: []OperationRow{
			{Kind: "a", Millicores: cal(2), Statements: cal(3), WALBytes: cal(4), IOBytes: Figure{State: NotApplicable}, DBMs: cal(1), WallMs: cal(1)},
			{Kind: "b", Millicores: miss, Statements: cal(3), WALBytes: cal(4), IOBytes: miss, DBMs: miss, WallMs: miss},
		},
		Entities:  []EntityRow{{Entity: "e", RAMBytes: cal(195)}, {Entity: "f", RAMBytes: miss}},
		Retention: []RetentionRow{{Kind: "m", BytesPerDay: miss}},
		Bases:     []BaseRow{{Role: "server", RAMBytes: cal(1 << 20), DiskBytes: Figure{State: NotApplicable}}},
		Rates:     []RateRow{{Kind: RateEvaluation, PerSystemPerSecond: cal(0.02)}, {Kind: RateCalcEvaluation, PerSystemPerSecond: cal(0.005)}},
	}}}
}

func TestUnitCostsRoundTrip(t *testing.T) {
	b, err := sampleFile().JSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseUnitCosts(b)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := got.JSON()
	if !bytes.Equal(b, again) {
		t.Errorf("round trip changed the file:\n%s\n%s", b, again)
	}
}

func TestMissingRowReadsMissingNotZero(t *testing.T) {
	uc := sampleFile().Classes[0].UnitCosts()
	if uc.Operations[0].State != Calibrated || uc.Operations[0].Statements != 3 || uc.Operations[0].IOBytes != 0 {
		t.Errorf("row a = %+v", uc.Operations[0])
	}
	b := uc.Operations[1]
	if b.State != Missing || b.Statements != 0 || b.WALBytes != 0 {
		t.Errorf("a row with a missing figure must be Missing and zeroed, got %+v", b)
	}
	if uc.Entities[0].State != Calibrated || uc.Entities[0].RAMBytes != 195 || uc.Entities[1].State != Missing {
		t.Errorf("entities = %+v", uc.Entities)
	}
	if uc.Retention[0].State != Missing {
		t.Errorf("retention = %+v", uc.Retention)
	}
	if uc.Operations[0].WallMs != 1 || b.WallMs != 0 {
		t.Errorf("wall time = %v / %v, want the measured figure on a calibrated row only", uc.Operations[0].WallMs, b.WallMs)
	}
	if uc.Operations[0].Host.Cores != 8 {
		t.Errorf("host not carried: %+v", uc.Operations[0].Host)
	}
}

func TestParseUnitCostsRefusesBadFigures(t *testing.T) {
	f := sampleFile()
	f.Classes[0].Operations[0].Statements.Source = ""
	b, _ := f.JSON()
	if _, err := ParseUnitCosts(b); err == nil {
		t.Error("a calibrated figure with no source was accepted")
	}
	f = sampleFile()
	f.Classes[0].Operations[1].Millicores.Value = 5
	b, _ = f.JSON()
	if _, err := ParseUnitCosts(b); err == nil {
		t.Error("a missing figure with a value was accepted")
	}
	f = sampleFile()
	f.Classes[0].Bases[0].RAMBytes.Run = ""
	b, _ = f.JSON()
	if _, err := ParseUnitCosts(b); err == nil {
		t.Error("a calibrated base with no run was accepted")
	}
	f = sampleFile()
	f.Classes[0].Rates[0].PerSystemPerSecond.Source = ""
	b, _ = f.JSON()
	if _, err := ParseUnitCosts(b); err == nil {
		t.Error("a calibrated rate with no source was accepted")
	}
	if _, err := ParseUnitCosts([]byte(`{"generated_by":"x","classes":[],"extra":1}`)); err == nil {
		t.Error("an unknown field was accepted")
	}
}

func TestSizingFromFileReadsTheBenchRates(t *testing.T) {
	c := SizingFromFile(sampleFile())
	if want := (EvaluationRates{PerSystem: 0.02, CalcPerSystem: 0.005, From: EvaluationsBench}); c.Rates != want {
		t.Errorf("rates = %+v, want %+v", c.Rates, want)
	}
	f := sampleFile()
	f.Classes[0].Rates[0].PerSystemPerSecond = Figure{State: Missing}
	if c := SizingFromFile(f); c.Rates.Known() {
		t.Errorf("a missing rate read as %+v", c.Rates)
	}
}

func TestSizingFromFileReadsThePipelinesParts(t *testing.T) {
	f := sampleFile()
	fig := func(v float64) Figure { return Figure{Value: v, State: Calibrated, Source: "s", Run: "r"} }
	none := Figure{State: Missing, Note: "needs a run"}
	f.Classes[0].Rates = append(f.Classes[0].Rates,
		RateRow{Kind: RateEvaluationKind(KindComponentEvent), PerSystemPerSecond: fig(0.015)},
		RateRow{Kind: RateEvaluationKind(KindSystemCalc), PerSystemPerSecond: fig(0.005)},
		RateRow{Kind: RateTransitionKind(KindComponentEvent), PerSystemPerSecond: fig(0.003)})
	f.Classes[0].Pipeline = &PipelineRow{
		Phases: []PipelinePhaseRow{
			{Phase: PhaseEventPass, PassesPerSecond: fig(1), FixedMsPerPass: fig(50), PerSystemMsPerPass: Figure{State: NotApplicable}},
			{Phase: PhaseSweep, PassesPerSecond: fig(0.2), FixedMsPerPass: none, PerSystemMsPerPass: none},
		},
		Kinds: []PipelineKindRow{
			{Kind: KindComponentEvent, EvaluationMs: fig(1), TransitionMs: fig(3), TransitionShare: fig(0.2)},
			{Kind: KindSystemCalc, EvaluationMs: fig(2), TransitionMs: Figure{State: NotApplicable}, TransitionShare: Figure{State: NotApplicable}},
			{Kind: KindSystemEvent, EvaluationMs: none, TransitionMs: none, TransitionShare: none},
		},
	}
	b, err := f.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseUnitCosts(b); err != nil {
		t.Fatal(err)
	}
	c := SizingFromFile(f)
	if want := (KindRates{ComponentEvent: 0.015, SystemCalc: 0.005}); c.Rates.ByKind != want {
		t.Errorf("by kind %+v, want %+v", c.Rates.ByKind, want)
	}
	if c.Rates.TransitionsByKind != (KindRates{ComponentEvent: 0.003}) || c.Rates.TransitionsFrom != TransitionsBench {
		t.Errorf("transitions %+v from %q", c.Rates.TransitionsByKind, c.Rates.TransitionsFrom)
	}
	p := c.Pipeline
	if ph, ok := p.phase(PhaseEventPass); !ok || ph.FixedMsPerPass != 50 || ph.PassesPerSecond != 1 {
		t.Errorf("event pass %+v %v", ph, ok)
	}
	if _, ok := p.phase(PhaseSweep); ok {
		t.Error("the sweep's missing fixed cost read as measured")
	}
	if k, ok := p.kind(KindComponentEvent); !ok || k.EvaluationMs != 1 || k.TransitionMs != 3 {
		t.Errorf("component event %+v %v", k, ok)
	}
	if k, ok := p.kind(KindSystemCalc); !ok || k.EvaluationMs != 2 {
		t.Errorf("a calc kind has no transitions to measure: %+v %v", k, ok)
	}
	if _, ok := p.kind(KindSystemEvent); ok {
		t.Error("a missing kind read as measured")
	}
	if p.TransitionShare != (KindRates{ComponentEvent: 0.2}) {
		t.Errorf("share %+v", p.TransitionShare)
	}
	// A rate row of a kind the evaluation rate is not split by does not
	// split it: the rates by kind are dropped unless they add up.
	f.Classes[0].Rates = f.Classes[0].Rates[:len(f.Classes[0].Rates)-2]
	if c := SizingFromFile(f); c.Rates.ByKind.Total() != 0 {
		t.Errorf("a partial split read as %+v", c.Rates.ByKind)
	}
}
