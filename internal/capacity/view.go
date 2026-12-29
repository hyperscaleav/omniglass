package capacity

import (
	"math"
	"sort"
	"strings"
)

// The live view (#3281): the model's forecast set beside what each queue is
// doing now. Pure: the readings, the volumes and the costs come in, the view
// goes out, so the route is a thin read of both.

// ViewQueue is one queue of the live view. Actual is the latest window's
// utilization (HasActual false when the queue reported nothing). Forecast,
// Headroom, Bottleneck and Action come from the model, and only when the
// queue is Calibrated; a per-kind evaluation row has an actual and no
// forecast, the model prices the evaluation queue as a whole.
type ViewQueue struct {
	Queue      Queue
	Actual     float64
	HasActual  bool
	Forecast   float64
	Headroom   float64
	Bottleneck bool
	Action     ScaleAction
	Calibrated bool
	// Basis, MaxPerSecond, Target, TargetMeasured, ScaleAt, FullAtSystems,
	// LateAtSystems and CountedIn are the model's (see QueueResult).
	Basis          QueueBasis
	MaxPerSecond   float64
	MaxMeasured    bool
	Target         float64
	TargetMeasured bool
	ScaleAt        float64
	FullAtSystems  int
	LateAtSystems  int
	FullAtLeast    bool
	LateAtLeast    bool
	LateCause      string
	CountedIn      Queue
	// Factor is the calibration read against the live service time (live
	// over calibrated), HasFactor false while the queue is under the
	// utilization floor or has no calibrated cost.
	Factor    float64
	HasFactor bool
	// BacklogGrowing is true when the queue's backlog grew across the
	// latest readings (see Backlog): it is not keeping up now, over 100
	// percent on this machine whatever the forecast says.
	// BacklogPerSecond is how fast it grew.
	BacklogGrowing   bool
	BacklogPerSecond float64
	// Withheld is why the queue's forecast and the figures that come from it
	// are left out (see QueueResult.Withheld); empty when they are shown.
	Withheld string
	// ForecastLow and ForecastHigh are the evaluation queue's forecast as a
	// range (#3619), in Forecast's unit: the catalog priced with every rate
	// at the bench's low bound and at its high bound (PriceEvaluationRange).
	// HasRange is false on every other queue and when no range was priced.
	// Whether a reader sees it is Withheld's to say, as for Forecast
	// (ShowEvaluationRange).
	ForecastLow, ForecastHigh float64
	HasRange                  bool
}

// View is what GET /platform/capacity serves.
type View struct {
	Queues           []ViewQueue
	NotMeasured      []Queue
	NotYetCalibrated []string
	NotForecastYet   []string
	// Estimated is the figures not yet read against a measured maximum
	// (see Forecast.Estimated).
	Estimated  []string
	Bottleneck Queue
	// FallingBehind lists the queues whose backlog is growing now, the
	// ground truth over any forecast.
	FallingBehind []Queue
	// Host is the facts about the hosts the forecast read.
	Host  HostFacts
	Roles []RoleSize
	// EvaluationsPerSecond is the rule evaluations a second the forecast
	// counts, labelled EvaluationsLabel by where its rate came from.
	EvaluationsPerSecond float64
	EvaluationsLabel     string
	// SystemsPerServer is how many systems one server holds (see
	// Result.SystemsPerServer); 0 when it cannot be said.
	SystemsPerServer int
	// SystemsPerServerAtLeast, MeasuredUpTo and BeyondMeasured are the
	// model's (see Result).
	SystemsPerServerAtLeast bool
	MeasuredUpTo            int
	BeyondMeasured          bool
	Ceiling                 CeilingResult
	// Plan is the deployment that brings every calibrated queue under
	// its target (see Result.Plan).
	Plan Plan
}

// ServiceSeconds is the calibrated service time of one arrival at q, the
// figure a live service time is compared with, or false when the table has
// none or the live reading is not in the same unit. Only the evaluation
// queue is: its live service is the wall time of one evaluation, as the
// table's wall time is.
func ServiceSeconds(costs SizingCosts, q Queue) (float64, bool) {
	if q != QueueEvaluation {
		return 0, false
	}
	var timed []OperationCost
	for _, r := range rows(costs.UnitCosts, func(k string) bool { return k == "evaluation" || strings.HasPrefix(k, "evaluation:") }) {
		if r.WallMs > 0 {
			timed = append(timed, r)
		}
	}
	if len(timed) == 0 {
		return 0, false
	}
	s := mean(timed, func(o OperationCost) float64 { return o.WallMs }) / 1000
	return s, positive(s)
}

// MeasuredRates is this install's evaluation rates per system, from its
// evaluation pipeline's own readings (one "evaluation:<kind>" reading per
// rule kind, whose arrival is the evaluations it ran, the skipped ones not
// counted). platform is the same readings for the platform's own rules alone
// (on the server's and the outposts' platform components): they are taken out
// of the fleet's and kept as a fixed load a second, since they do not grow
// with the systems. The fleet's rate is scaled to the forecast's cadence: by
// the samples a second the polls ask for over the samples a second landing
// now, so a task polled faster than it ran brings its evaluations up with it.
// It is never scaled down, as ForecastUtilization never reads under the
// observed: a forecast does not hide evaluations already measured. With no
// evaluation reading or no systems it reports false and the model reads the
// bench's rate. Pure.
func MeasuredRates(live, platform []QueueReading, systems int, observedSamplesPerSecond, forecastSamplesPerSecond float64) (EvaluationRates, bool) {
	if systems <= 0 {
		return EvaluationRates{}, false
	}
	all, calc, found := evaluationArrivals(live)
	if !found {
		return EvaluationRates{}, false
	}
	own, ownCalc, _ := evaluationArrivals(platform)
	own, ownCalc = math.Min(own, all), math.Min(ownCalc, calc)
	scale := 1.0
	if positive(observedSamplesPerSecond) && positive(forecastSamplesPerSecond) {
		scale = math.Max(1, forecastSamplesPerSecond/observedSamplesPerSecond)
	}
	n := float64(systems)
	return EvaluationRates{
		PerSystem: (all - own) * scale / n, CalcPerSystem: (calc - ownCalc) * scale / n,
		PlatformPerSecond: own, PlatformCalcPerSecond: ownCalc, From: EvaluationsMeasured,
	}, true
}

// evaluationArrivals sums the "evaluation:<kind>" arrivals: every kind's, and
// the calc kinds' share. found is whether any evaluation reading was there.
func evaluationArrivals(rs []QueueReading) (all, calc float64, found bool) {
	for _, r := range rs {
		kind, ok := strings.CutPrefix(string(r.Queue), string(QueueEvaluation)+":")
		if !ok {
			continue
		}
		found = true
		a := nonNegative(r.ArrivalPerSecond)
		all += a
		if kind == "component_calc" || kind == "system_calc" {
			calc += a
		}
	}
	return all, calc, found
}

// CombineEvaluation folds the per-kind evaluation readings into the one
// reading of the evaluation queue: arrivals add, the service time is the
// arrival-weighted mean, and the workers are the pipeline's, which serve
// every kind.
func CombineEvaluation(live []QueueReading) (QueueReading, bool) {
	out := QueueReading{Queue: QueueEvaluation}
	var busy float64
	found := false
	for _, r := range live {
		if !strings.HasPrefix(string(r.Queue), string(QueueEvaluation)+":") {
			continue
		}
		found = true
		out.ArrivalPerSecond += nonNegative(r.ArrivalPerSecond)
		busy += nonNegative(r.ArrivalPerSecond) * nonNegative(r.ServiceSeconds)
		out.Workers = max(out.Workers, r.Workers)
	}
	if out.ArrivalPerSecond > 0 {
		out.ServiceSeconds = busy / out.ArrivalPerSecond
	}
	return out, found
}

// Calibrations computes the calibration factor of every queue the live
// readings and the cost table both speak for, on this call and never stored.
func Calibrations(live []QueueReading, costs SizingCosts) map[Queue]float64 {
	byQueue := map[Queue]QueueReading{}
	for _, r := range live {
		byQueue[r.Queue] = r
	}
	if r, ok := CombineEvaluation(live); ok {
		byQueue[QueueEvaluation] = r
	}
	return calibrationsOf(byQueue, costs)
}

func calibrationsOf(byQueue map[Queue]QueueReading, costs SizingCosts) map[Queue]float64 {
	factors := map[Queue]float64{}
	for q, r := range byQueue {
		if svc, ok := ServiceSeconds(costs, q); ok {
			if f, ok := Calibration(r, svc); ok {
				factors[q] = f
			}
		}
	}
	return factors
}

// BuildView is BuildViewWith no backlog readings.
func BuildView(live []QueueReading, volumes Volume, costs SizingCosts, dep Deployment) View {
	return BuildViewWith(live, volumes, costs, dep, nil)
}

// BuildViewWith is BuildLiveView with no catalog to price: the evaluation
// queue's forecast is withheld as not priced, or as not proven when the
// phase model failed its check (EvaluationGate).
func BuildViewWith(live []QueueReading, volumes Volume, costs SizingCosts, dep Deployment, backlogs []Backlog) View {
	return BuildLiveView(live, volumes, costs, dep, backlogs, nil)
}

// BuildLiveView assembles the live view from the queues' latest readings
// (every reporting instance, "evaluation:<kind>" included), the deployment's
// volumes and costs. Calibration is computed here on every call and never
// stored. The evaluation queue's forecast is the range cat is priced at by
// the cost table's phase model, shown only when the gate lets it through
// (ShowEvaluationRange); a nil cat prices nothing.
//
// A queue whose backlog is growing (backlogs) is marked so, listed in
// FallingBehind and made the bottleneck: it is past 100 percent now.
func BuildLiveView(live []QueueReading, volumes Volume, costs SizingCosts, dep Deployment, backlogs []Backlog, cat *EvaluationCatalog) View {
	byQueue := map[Queue]QueueReading{}
	var kinds []QueueReading
	for _, r := range live {
		if strings.HasPrefix(string(r.Queue), string(QueueEvaluation)+":") {
			kinds = append(kinds, r)
		}
		byQueue[r.Queue] = r
	}
	if r, ok := CombineEvaluation(live); ok {
		byQueue[QueueEvaluation] = r
	}

	factors := calibrationsOf(byQueue, costs)
	f := ShowEvaluationRange(Proven(Model(volumes, costs, dep, factors)), costs.PhaseModel, costs.BuildEvaluatorHash, cat, dep)

	v := View{
		NotMeasured:             NotMeasured(),
		NotYetCalibrated:        f.NotYetCalibrated,
		NotForecastYet:          f.NotForecastYet,
		Estimated:               f.Estimated,
		Host:                    f.Host,
		Bottleneck:              f.Bottleneck,
		Roles:                   f.Roles,
		EvaluationsLabel:        f.EvaluationsLabel,
		SystemsPerServer:        f.SystemsPerServer,
		SystemsPerServerAtLeast: f.SystemsPerServerAtLeast, MeasuredUpTo: f.MeasuredUpTo, BeyondMeasured: f.BeyondMeasured,
		Plan: f.Plan,
	}
	v.EvaluationsPerSecond = f.EvaluationsPerSecond
	for _, mq := range f.Queues {
		vq := ViewQueue{Queue: mq.Queue, Forecast: mq.Forecast, Headroom: mq.Headroom,
			Bottleneck: mq.Bottleneck, Action: mq.Action, Calibrated: mq.Calibrated,
			Basis: mq.Basis, MaxPerSecond: mq.MaxPerSecond, MaxMeasured: mq.MaxMeasured, Target: mq.Target, TargetMeasured: mq.TargetMeasured,
			ScaleAt: mq.ScaleAt, FullAtSystems: mq.FullAtSystems, LateAtSystems: mq.LateAtSystems, FullAtLeast: mq.FullAtLeast, LateAtLeast: mq.LateAtLeast, LateCause: mq.LateCause, CountedIn: mq.CountedIn, Withheld: mq.Withheld,
			ForecastLow: mq.ForecastLow, ForecastHigh: mq.ForecastHigh, HasRange: mq.HasRange}
		if r, ok := byQueue[mq.Queue]; ok {
			vq.Actual, vq.HasActual = finite(r.Utilization()), true
		}
		if fa, ok := factors[mq.Queue]; ok {
			vq.Factor, vq.HasFactor = fa, true
		}
		v.Queues = append(v.Queues, vq)
		if mq.Queue != QueueEvaluation {
			continue
		}
		sort.Slice(kinds, func(i, j int) bool { return kinds[i].Queue < kinds[j].Queue })
		for _, k := range kinds {
			v.Queues = append(v.Queues, ViewQueue{Queue: k.Queue, Actual: finite(k.Utilization()),
				HasActual: true, Action: ScaleNone})
		}
	}

	grows := map[Queue]Backlog{}
	for _, b := range backlogs {
		if b.Growing() {
			grows[b.Queue] = b
		}
	}
	first := -1
	for i := range v.Queues {
		if b, ok := grows[v.Queues[i].Queue]; ok {
			v.Queues[i].BacklogGrowing, v.Queues[i].BacklogPerSecond = true, b.PerSecond()
			v.FallingBehind = append(v.FallingBehind, v.Queues[i].Queue)
			if first < 0 {
				first = i
			}
		}
	}
	if first >= 0 {
		for i := range v.Queues {
			v.Queues[i].Bottleneck = i == first
		}
		v.Bottleneck = v.Queues[first].Queue
	}

	var bu float64
	var rate float64
	if r, ok := byQueue[f.Bottleneck]; ok && f.Bottleneck != "" {
		bu, rate = r.Utilization(), r.ArrivalPerSecond
	}
	// The reference is the arrival a second at which the bottleneck fills,
	// in that queue's own unit, the unit of the live arrival it stands in for.
	ref, hasRef := f.ReferencePerSecond, f.ReferencePerSecond > 0
	v.Ceiling = Ceiling(rate, f.Bottleneck, bu, ref, hasRef)
	if v.Ceiling.HasReference {
		v.Ceiling.ReferenceUnit = f.ReferenceUnit
	}
	return v
}

func finite(v float64) float64 {
	if v != v || v > 1e18 {
		return 0
	}
	return v
}
