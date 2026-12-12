package capacity

import "strings"

// The operations the file names by what they measure and the model reads
// under a queue's name.
const (
	// SampleLandingKind is one landed sample's cost (the bench's landing
	// rows over the samples it landed): the ingest queue's service.
	SampleLandingKind = "sample_landing"
	// CalcTickKind is one calc rule's evaluation on the calc tick, its claim
	// included: the calc tick queue's service.
	CalcTickKind = "calc_tick"
	// SweepPassKind is one sweep pass's wall time per system it covers: the
	// sweep queue's service.
	SweepPassKind = "sweep_pass"
	// EventLineKind is one event line landed on the events lane, its CPU and
	// database time the slope of the bench's events dial (#3391).
	EventLineKind = "event_line"
	// ValueChangeKind is one more sample that carries a new value, the slope
	// of the bench's change_every dial (#3391): landing it and the rule
	// evaluations it sets off, together. The model does not price it on its
	// own, since those evaluations are already priced; the row is the check
	// the per-evaluation rows are held to.
	ValueChangeKind = "value_change"
)

// SizingFromFile is the cost table the model reads, from the generated
// unit-cost file, every host class's rows (each row names its own host).
// The file names an operation by what it measures (component_event,
// driver_poll/http/30s, sample_landing); the model reads them under its own
// kinds: every evaluation row as "evaluation:<kind>", every driver poll as
// "poll", a landed sample as "ingest". The database time per operation is
// read from the rows' db_ms: a landed sample's, and the mean of the
// evaluation rows' (the same rows and mean the evaluation queue reads). A
// role's base is its row in bases once both its figures are settled. The
// rates are the bench's evaluations a second per system, all of them and the
// calc rules' share, and the samples a second one system lands there.
func SizingFromFile(f UnitCostFile) SizingCosts {
	if len(f.Classes) == 0 {
		return SizingCosts{}
	}
	var u UnitCosts
	var rates EvaluationRates
	base := map[string]RoleBase{}
	landingDB, evalDB, evalRows := 0.0, 0.0, 0
	landingOK := false
	samples := 0.0
	var byKind, transitions KindRates
	transitionsOf, pipelineRead, cpuRead := map[string]bool{}, false, false
	queues := map[Queue]QueueCapacity{}
	var out0 SizingCosts
	lineDB, lineOK := 0.0, false
	for _, c := range f.Classes {
		cu := c.UnitCosts()
		u.Operations = append(u.Operations, cu.Operations...)
		u.Entities = append(u.Entities, cu.Entities...)
		u.Retention = append(u.Retention, cu.Retention...)
		for i, o := range c.Operations {
			if cu.Operations[i].State != Calibrated || o.WindowClass != "" || o.DBMs.State != Calibrated {
				continue
			}
			switch {
			case o.Kind == SampleLandingKind && !landingOK:
				landingDB, landingOK = o.DBMs.Value, true
			case o.Kind == EventLineKind && !lineOK:
				lineDB, lineOK = o.DBMs.Value, true
			case isEvaluationKind(o.Kind):
				evalDB += o.DBMs.Value
				evalRows++
			}
		}
		for _, r := range c.Rates {
			if r.PerSystemPerSecond.State != Calibrated {
				continue
			}
			switch r.Kind {
			case RateEvaluation:
				rates.PerSystem, rates.From = r.PerSystemPerSecond.Value, EvaluationsBench
			case RateCalcEvaluation:
				rates.CalcPerSystem = r.PerSystemPerSecond.Value
			case RateSample:
				samples = r.PerSystemPerSecond.Value
			}
			for _, k := range RuleKinds() {
				switch r.Kind {
				case RateEvaluationKind(k):
					byKind = byKind.Add(kindRate(k, r.PerSystemPerSecond.Value))
				case RateTransitionKind(k):
					transitions = transitions.Add(kindRate(k, r.PerSystemPerSecond.Value))
					transitionsOf[k] = true
				}
			}
		}
		if c.Pipeline != nil && !pipelineRead {
			out0.Pipeline, pipelineRead = c.Pipeline.PipelineCosts(), true
		}
		if c.EvaluatorCPU != nil && !cpuRead {
			out0.EvaluatorCPU, cpuRead = c.EvaluatorCPU.EvaluatorCPUCosts(), true
		}
		if c.Host.SpeedLoopNanos > 0 && out0.SpeedLoopNanos == 0 {
			out0.SpeedLoopNanos = c.Host.SpeedLoopNanos
		}
		for _, qr := range c.Queues {
			for _, m := range qr.Max {
				if m.PerSecond.State == Calibrated {
					out0.MeasuredUpTo = max(out0.MeasuredUpTo, m.Systems)
				}
			}
			for _, st := range qr.Steps {
				out0.MeasuredUpTo = max(out0.MeasuredUpTo, st.Systems)
			}
			if _, have := queues[Queue(qr.Queue)]; have {
				continue
			}
			var pts []MaxPoint
			for _, m := range qr.Max {
				if m.PerSecond.State == Calibrated {
					pts = append(pts, MaxPoint{Systems: m.Systems, PerSecond: m.PerSecond.Value, Reached: m.Reached})
				}
			}
			curve, _ := FitMax(pts)
			qc := QueueCapacity{Max: curve}
			if qr.Target.State == Calibrated && positive(qr.Target.Value) {
				qc.Target, qc.TargetMeasured = qr.Target.Value, true
			}
			late := 0
			for _, st := range qr.Steps {
				if !st.Met && st.Phase != "" && (late == 0 || st.Systems < late) {
					late, qc.LateCause = st.Systems, st.Phase
				}
				if positive(st.CostFactor) {
					qc.Factors = append(qc.Factors, FleetPoint{Systems: st.Systems, Value: st.CostFactor})
				}
			}
			if curve.Known() || qc.TargetMeasured || len(qc.Factors) > 0 || qc.LateCause != "" {
				queues[Queue(qr.Queue)] = qc
			}
		}
		for _, b := range c.Bases {
			if _, have := base[b.Role]; have || !b.RAMBytes.settled() || !b.DiskBytes.settled() {
				continue
			}
			base[b.Role] = RoleBase{RAMBytes: int64(b.RAMBytes.Value), DiskBytes: int64(b.DiskBytes.Value)}
		}
	}
	for i, o := range u.Operations {
		switch {
		case isEvaluationKind(o.Kind):
			u.Operations[i].Kind = "evaluation:" + o.Kind
		case strings.HasPrefix(o.Kind, "driver_poll/"):
			u.Operations[i].Kind = PollKindPrefix + strings.TrimPrefix(o.Kind, "driver_poll/")
		case o.Kind == SampleLandingKind:
			u.Operations[i].Kind = string(QueueIngest)
		}
	}
	db := DatabaseCosts{State: Missing}
	if landingOK && evalRows > 0 {
		db = DatabaseCosts{LandingDBMs: landingDB, EvaluationDBMs: evalDB / float64(evalRows), State: Calibrated,
			EventLineDBMs: lineDB, EventLineMeasured: lineOK}
	}
	out := SizingCosts{UnitCosts: u, Database: db, Pipeline: out0.Pipeline, EvaluatorCPU: out0.EvaluatorCPU}
	// The rate by kind only where the kinds add up to it, so no evaluation
	// is left out of the split; the transitions with it.
	if rates.Known() && byKindKnown(byKind, rates.PerSystem) {
		rates.ByKind = byKind
		// Every event kind the fleet runs must say its transitions, or
		// none is read: a kind left out would be priced as never flipping.
		known := len(transitionsOf) > 0
		for _, k := range []string{KindComponentEvent, KindSystemEvent} {
			if byKind.Of(k) > 0 && !transitionsOf[k] {
				known = false
			}
		}
		if known {
			rates.TransitionsByKind, rates.TransitionsFrom = transitions, TransitionsBench
		}
	}
	if rates.Known() {
		out.Rates = rates
	}
	out.SamplesPerSystem = samples
	out.SpeedLoopNanos = out0.SpeedLoopNanos
	out.MeasuredUpTo = out0.MeasuredUpTo
	if len(queues) > 0 {
		out.Queues = queues
	}
	if len(base) > 0 {
		out.Base = base
	}
	return out
}

// isEvaluationKind is the evaluator's four rule kinds. An action rule is priced
// per action (an outbox write and its delivery, #3354), not per evaluation, so
// its row stays "action_rule" and never joins the evaluation queue's mean; the
// outbox queue is not forecast from it yet.
func isEvaluationKind(k string) bool {
	switch k {
	case "component_event", "system_event", "component_calc", "system_calc":
		return true
	}
	return false
}

// kindRate is v as the rate of one rule kind.
func kindRate(kind string, v float64) KindRates {
	switch kind {
	case KindComponentEvent:
		return KindRates{ComponentEvent: v}
	case KindSystemEvent:
		return KindRates{SystemEvent: v}
	case KindComponentCalc:
		return KindRates{ComponentCalc: v}
	case KindSystemCalc:
		return KindRates{SystemCalc: v}
	}
	return KindRates{}
}
