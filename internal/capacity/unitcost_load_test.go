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
		PhaseModel: &PhaseModel{
			Source: PhaseModelSource{File: "docs/src/generated/x.json", Section: "standards", Runs: 2, Dates: []string{"2026-12-17"},
				Builds: []BenchBuild{{Commit: "c0ffee", EvaluatorHash: "h1", EvaluatorFiles: 73}}, Standards: []string{"a", "b"}, NeverFittedStandard: "b"},
			Phases:  []PhaseModelPhase{{Phase: PhaseEventPass, IdleMsPerPass: 2.2, Terms: []PhaseModelTerm{{Term: "BF1", MsPerUnit: 7.5}, {Term: "V", MsPerUnit: 0}}}},
			HeldOut: PhaseModelHeldOut{Verdict: VerdictProven, BandSteps: 4, BandPassed: 4, MinBandRatio: 0.9, MaxBandRatio: 1.1, Gate: PhaseModelGate{LowRatio: 0.8, HighRatio: 1.25, MinBandStepsPerStandard: 3}},
		},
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

func TestPhaseModelVerdictIsChecked(t *testing.T) {
	for name, edit := range map[string]func(*PhaseModelHeldOut){
		"unknown verdict":         func(h *PhaseModelHeldOut) { h.Verdict = "maybe" },
		"unproven with no reason": func(h *PhaseModelHeldOut) { h.Verdict = VerdictUnproven },
		"proven with a reason":    func(h *PhaseModelHeldOut) { h.Reason = "it missed" },
	} {
		f := sampleFile()
		pm := *f.Classes[0].PhaseModel
		edit(&pm.HeldOut)
		f.Classes[0].PhaseModel = &pm
		b, _ := f.JSON()
		if _, err := ParseUnitCosts(b); err == nil {
			t.Errorf("%s: parsed, want refused", name)
		}
	}
}
