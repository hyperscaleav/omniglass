package capacity

import (
	"math"
	"sort"
	"strings"
)

// Policy and cadence constants. These are not measured costs; each is a named
// ruling so the answer is reproducible.
const (
	// FallbackTarget is the target of a queue the bench has not measured a
	// target for (ingest, the database pool, the outbox): hand-picked, not
	// measured, leaving 30 percent headroom. A measured target replaces it
	// (see QueueCapacity).
	FallbackTarget = 0.7
	// ScaleThreshold is the ruled forecast threshold (epic #3281, 2026-12-05:
	// alarm at 80 percent): the default of the forecast alarm, and where a
	// queue with no measured target gets a scale action.
	ScaleThreshold = 0.8
	// FallbackPipelineTarget is the target of the evaluation pipeline's
	// queues (evaluation, the calc tick and the sweep, which share one
	// worker) while the bench has measured none: hand-picked at 50 percent
	// (2026-12-09), where the bench held, its one worker having fallen
	// behind its ticks at an estimated 71 percent busy.
	FallbackPipelineTarget = 0.5
	// FallbackPipelineScaleThreshold is where a pipeline queue with no
	// measured target gets a scale action: 10 points over its fallback.
	FallbackPipelineScaleThreshold = 0.6
	// CPUTargetUtilization is how busy a role's CPU is sized to run: an
	// estimate, hand-picked at 70 percent. The bench measures no maximum of
	// work per core yet, so cores are marked estimated (see
	// Forecast.Estimated).
	CPUTargetUtilization = 0.7
	// CalcTickSeconds is the calculation tick cadence, the ruled 30 s
	// production basis.
	CalcTickSeconds = 30.0
	// ProductionPollSeconds is the ruled production poll interval.
	ProductionPollSeconds = 30.0
	// SweepTickSeconds is the sweep's cadence: one pass every 5 s.
	SweepTickSeconds = 5.0
)

// Roles the model sizes.
const (
	RoleServer   = "server"
	RoleDatabase = "database"
	RoleOutpost  = "outpost"
)

// Forecast is the model's answer: the Result plus what it could not say.
type Forecast struct {
	Result
	// EvaluationsFrom says where the evaluation rate came from: this
	// install's measured rate, the bench's per system, or, with neither,
	// every sample counted as an evaluation (an upper bound).
	EvaluationsFrom EvaluationSource
	// EvaluationsLabel is EvaluationsFrom in plain words for the page.
	EvaluationsLabel string
	// NotForecastYet lists poll tasks never polled ("driver/task"); they
	// contribute zero and are named, not hidden.
	NotForecastYet []string
	// NotYetCalibrated lists the figures that lean on a missing unit cost
	// (queue keys and "role:resource"); their numbers are not zero, they are
	// absent.
	NotYetCalibrated []string
	// Bottleneck is the queue with the highest forecast among calibrated
	// queues; empty when nothing is forecast.
	Bottleneck Queue
	// Estimated lists the figures that still lean on an estimate, shown
	// and marked: a queue priced by a figure that is not a clean unit (its
	// key), a queue sized to a hand-picked fallback target ("<queue>:target"),
	// and "speed_ratio" when no per-core speed of this host was read, so the
	// bench's times are used as they are.
	Estimated []string
	// Host is the facts about this deployment's hosts the forecast read.
	Host HostFacts
	// Pipeline is the evaluation pipeline's formula for this fleet: its
	// cost per system, its fixed cost per pass, its workers and its target.
	// Once Complete, the evaluation queue is priced by it.
	Pipeline PipelineFormula
}

func exact(k string) func(string) bool { return func(s string) bool { return s == k } }

// evaluationRates is the rates a forecast reads: the volume's own (this
// install's, measured), else the bench's per system from the cost table.
// With neither the second result is false, and the caller counts every
// sample as an evaluation, an upper bound.
func evaluationRates(v Volume, costs SizingCosts) (EvaluationRates, bool) {
	if v.Rates.Known() {
		return v.Rates, true
	}
	if costs.Rates.Known() {
		return costs.Rates, true
	}
	return EvaluationRates{From: EvaluationsEverySample}, false
}

// Model forecasts utilization, sizing and the bottleneck for a Volume from
// unit costs under a Deployment. It is pure: the same inputs give an
// identical Forecast.
//
// The evaluation queue's arrival is the evaluations the pipeline runs, not
// the samples that land: it skips a rule whose inputs did not change, so on a
// fleet a few evaluations come of every hundred samples. The rate is the
// volume's (measured on this install) or the bench's, per system, times the
// systems; only with neither is every sample counted, as an upper bound.
// The calc tick runs the calc rules' share of those evaluations, plus each
// calc rule a delta adds once a tick.
//
// A queue's service time is the time one item holds its worker (the cost
// table's wall time), so the forecast reads in the same unit as the live
// utilization; the server's cores are sized from the CPU. calibration scales
// each queue's calibrated service time to the live one (see Calibration); a
// queue absent from it is used as calibrated.
func Model(volumes Volume, costs SizingCosts, dep Deployment, calibration map[Queue]float64) Forecast {
	var f Forecast
	missing := func(name string) { f.NotYetCalibrated = append(f.NotYetCalibrated, name) }

	samples := 0.0
	for _, p := range volumes.Polls {
		if s, ok := p.SamplesPerSecond(); ok {
			samples += nonNegative(s)
		} else {
			f.NotForecastYet = append(f.NotForecastYet, p.Driver+"/"+p.Task)
		}
	}
	sort.Strings(f.NotForecastYet)
	systems := 0
	for _, n := range volumes.SystemsByType {
		if n > 0 {
			systems += n
		}
	}

	rates, known := evaluationRates(volumes, costs)
	f.EvaluationsFrom, f.EvaluationsLabel = rates.From, evaluationsLabel(rates.From)
	evaluations := samples
	calcRules := float64(max(volumes.CalcRules, 0)) / CalcTickSeconds
	calcArrival := (float64(systems)*nonNegative(dep.CalcRulesPerSystem))/CalcTickSeconds + calcRules
	// The platform's own evaluations are a fixed load: the same at any
	// count of systems.
	ownEvals, ownCalc := 0.0, 0.0
	if known {
		ownEvals, ownCalc = nonNegative(rates.PlatformPerSecond), nonNegative(rates.PlatformCalcPerSecond)
		evaluations = nonNegative(rates.PerSystem)*float64(systems) + ownEvals
		calcArrival = nonNegative(rates.CalcPerSystem)*float64(systems) + ownCalc + calcRules
	}
	f.EvaluationsPerSecond = evaluations

	evalRows := rows(costs.UnitCosts, func(k string) bool { return k == "evaluation" || strings.HasPrefix(k, "evaluation:") })
	// A unit cost measured on the bench's host is read on this one by the
	// live calibration factor when the queue has one (this install's own
	// service time), else by the per-core speed ratio (dep.Speed): a slower
	// core takes longer on every item, whatever the core count.
	speed := dep.Speed.ratio()
	f.Host = HostFacts{ServerCores: dep.CoresByRole[RoleServer], DatabaseCores: dep.CoresByRole[RoleDatabase],
		ServerRAMBytes: dep.RAMBytesByRole[RoleServer], Speed: dep.Speed}
	scaleFor := func(q Queue) float64 {
		if fa, ok := calibration[q]; ok && positive(fa) {
			return fa
		}
		return speed
	}
	// wall is the service time of one item, in seconds; cpu its CPU, in
	// cores at one a second. A row with no measured wall time is no price
	// for a queue's service.
	// An evaluation's cost is its kinds' weighted by how many of each the
	// fleet runs, where the rate says (rates.ByKind); a row of another
	// queue, or a rate with no split by kind, is the plain mean.
	wall := func(rs []OperationCost, q Queue) (float64, bool) {
		var timed []OperationCost
		for _, r := range rs {
			if r.WallMs > 0 {
				timed = append(timed, r)
			}
		}
		if len(timed) == 0 {
			return 0, false
		}
		return mixMean(timed, rates.ByKind, func(o OperationCost) float64 { return o.WallMs }) / 1000 * scaleFor(q), true
	}
	cpu := func(rs []OperationCost, q Queue) float64 {
		return mixMean(rs, rates.ByKind, func(o OperationCost) float64 { return o.Millicores }) / 1000 * scaleFor(q)
	}
	dbCalibrated := costs.Database.State == Calibrated

	// busy is each queue's worker-seconds a second; cores the server's CPU
	// the same load takes; growth each queue's utilization as the systems
	// grow (a fixed part, the platform's own, plus a part that grows straight
	// with the systems), which says where it reaches 100 percent and its
	// target.
	busy := map[Queue]float64{}
	cores := map[Queue]float64{}
	growth := map[Queue]func(float64) float64{}
	n0 := float64(systems)
	// measuredMax is the queues whose maximum, once the bench has driven
	// them flat out, is read in place of their unit cost: the evaluation
	// pipeline's one worker and ingest's landing slots, neither of which
	// grows with the cores. The database's runs on the bench's own database
	// host, so its flat-out figure is a check, not a size for another.
	measuredMax := func(q Queue) bool { return q == QueueEvaluation || q == QueueIngest }
	// add prices queue q from measured unit costs: arrival times the service
	// time of one item over the workers that serve it at once, 100 percent
	// being every worker busy the whole time. fixed is the part of arrival
	// that does not grow with the systems, and extra a share of the workers'
	// time the queue's own items do not take (the sweep on the pipeline's
	// worker), grown by extraGrows with the systems.
	add := func(q Queue, calibrated bool, arrival, fixed, svc float64, workers int, extra float64, basis QueueBasis) *QueueResult {
		qr := QueueResult{Queue: q, Action: ScaleNone, Basis: basis}
		qr.Target, qr.ScaleAt, qr.TargetMeasured = costs.targetFor(q)
		if qr.TargetMeasured {
			qr.LateCause = costs.Queues[q].LateCause
		}
		arrival, fixed = nonNegative(arrival), math.Min(nonNegative(fixed), nonNegative(arrival))
		m, hasMax := costs.Queues[q]
		hasMax = hasMax && m.Max.Known() && measuredMax(q)
		// unitMax is the most the unit cost says the workers complete at n
		// systems: a floor under the measured curve below the smallest fleet
		// the bench drove, where the curve is only extrapolated and a
		// light-load cost is the dearest an item gets.
		unitMax := func(n float64) float64 {
			if !calibrated || !positive(svc) || workers <= 0 {
				return 0
			}
			w := float64(workers)
			return math.Max(0, (w-extra*n/math.Max(n0, 1))/svc)
		}
		if hasMax && m.Max.At(systems)/scaleFor(q) <= 0 && unitMax(n0) <= 0 {
			hasMax = false
		}
		if hasMax {
			// The most the queue completed when the bench drove it flat out
			// at this fleet's size, read on this host by the same scale as a
			// unit cost: the sweep's and the calc tick's time on the
			// pipeline's worker are inside it.
			sc := scaleFor(q)
			smallest := float64(m.Max.Points[0].Systems)
			largest := float64(m.Max.Points[len(m.Max.Points)-1].Systems)
			maxAt := func(n float64) float64 {
				v := m.Max.At(int(math.Round(n))) / sc
				// Outside the fleets measured the curve is extended, not
				// measured: under the smallest a rising one falls with the
				// fleet, past the largest a falling one keeps falling, and
				// either would reach zero (a forecast of +Inf) if the
				// light-load unit cost did not floor it.
				if n < smallest || n > largest {
					v = math.Max(v, unitMax(n))
				}
				return v
			}
			qr.Calibrated, qr.MaxMeasured = true, true
			if basis == BasisEstimated {
				qr.Basis = BasisSerial
			}
			qr.MaxPerSecond = maxAt(n0)
			qr.Forecast = StepUtilization(arrival, qr.MaxPerSecond)
			busy[q] = arrival*svc + extra
			if systems > 0 {
				growth[q] = func(n float64) float64 { return StepUtilization(fixed+(arrival-fixed)*n/n0, maxAt(n)) }
			}
			qr.Headroom = HeadroomTo(qr.Forecast, qr.Target)
		} else if calibrated {
			qr.Calibrated = true
			w := float64(max(workers, 1))
			qr.Forecast = Utilization(arrival, svc, workers) + extra/w
			if positive(svc) && workers > 0 {
				qr.MaxPerSecond = math.Max(0, (w-extra)/svc)
			}
			busy[q] = arrival*svc + extra
			u0 := Utilization(fixed, svc, workers)
			if systems > 0 {
				u := Utilization(arrival, svc, workers)
				e := extra / w
				growth[q] = func(n float64) float64 { return u0 + (u-u0)*n/n0 + e*n/n0 }
			}
			qr.Headroom = HeadroomTo(qr.Forecast, qr.Target)
		} else {
			missing(string(q))
		}
		f.Queues = append(f.Queues, qr)
		return &f.Queues[len(f.Queues)-1]
	}

	ingest := rows(costs.UnitCosts, exact("ingest"))
	ingestWall, ingestOK := wall(ingest, QueueIngest)
	cores[QueueIngest] = samples * cpu(ingest, QueueIngest)
	// Event lines land through ingest beside the samples: each holds a
	// landing slot as a sample does, and costs the CPU the bench's events
	// dial measured a line at, or a landed sample's while no dial run has.
	lines := nonNegative(volumes.EventLinesPerSecond)
	lineRows := rows(costs.UnitCosts, exact(EventLineKind))
	if len(lineRows) > 0 {
		cores[QueueIngest] += lines * cpu(lineRows, QueueIngest)
	} else {
		cores[QueueIngest] += lines * cpu(ingest, QueueIngest)
	}

	evalWall, evalOK := wall(evalRows, QueueEvaluation)
	cores[QueueEvaluation] = evaluations * cpu(evalRows, QueueEvaluation)
	// The evaluator's CPU is priced by the samples and the transitions once
	// the bench has fitted them and the rates say the kinds (#3454): an
	// evaluation that changes nothing costs almost no CPU, so one price for
	// every evaluation overstates a fleet whose marks seldom change.
	evalFixedCores, evalByRow := ownEvals*cpu(evalRows, QueueEvaluation), true
	if known {
		if c, fixed, ok := costs.EvaluatorCPU.Cores(rates, costs.Pipeline.TransitionShare, samples, systems, cpu(ingest, QueueIngest), scaleFor(QueueEvaluation)); ok {
			cores[QueueEvaluation], evalFixedCores, evalByRow = c, fixed, false
		}
	}

	calc := rows(costs.UnitCosts, exact("calc_tick"))
	calcWall, calcOK := wall(calc, QueueCalcTick)
	// With a measured rate the calc rules' evaluations are already among
	// the evaluations priced above, so only the rules a delta adds are new
	// CPU here; counted every sample, the calc tick is its own load.
	calcCPUArrival := calcArrival
	if known {
		calcCPUArrival = calcRules
	}
	cores[QueueCalcTick] = calcCPUArrival * cpu(calc, QueueCalcTick)

	// The sweep: one pass every SweepTickSeconds, each as long as the
	// systems it covers times a pass's wall time per system. Its CPU and
	// database time are the evaluations it runs, already priced above.
	sweep := rows(costs.UnitCosts, exact(SweepPassKind))
	sweepWall, sweepOK := wall(sweep, QueueSweep)

	// The evaluation pipeline is one worker (dep.EvaluatorConcurrency): its
	// evaluations and the calc tick's passes take its time, so its
	// utilization is the whole of it, a serial limit more cores do not raise.
	// With a measured rate the calc tick's evaluations are among the
	// evaluations; counted every sample, the calc tick is its own load. The
	// sweep runs on its own loop beside the worker (internal/bus), so it is
	// a serial queue of its own, not the worker's time (#3454).
	pipelineExtra := 0.0
	if calcOK && !known {
		pipelineExtra += calcArrival * calcWall
	}
	add(QueueIngest, ingestOK && dep.IngestSlots > 0, samples+lines, 0, ingestWall, dep.IngestSlots, 0, BasisEstimated)
	// The pipeline's formula: once the bench has measured each of its parts
	// it prices the evaluation queue, its calc tick and sweep inside it;
	// until then the queue is priced as above, and the formula names what
	// it lacks.
	tgt, _, tgtMeasured := costs.targetFor(QueueEvaluation)
	f.Pipeline = BuildPipelineFormula(costs.Pipeline, rates, systems, dep.EvaluatorConcurrency, tgt, tgtMeasured, scaleFor(QueueEvaluation))
	if !known {
		f.Pipeline.Complete, f.Pipeline.Systems, f.Pipeline.Utilization = false, 0, 0
		f.Pipeline.Missing = append(f.Pipeline.Missing, "pipeline:evaluation_rate")
		sort.Strings(f.Pipeline.Missing)
	}
	if f.Pipeline.Complete {
		pf := f.Pipeline
		qr := QueueResult{Queue: QueueEvaluation, Action: ScaleNone, Basis: BasisSerial, Calibrated: true}
		qr.Target, qr.ScaleAt, qr.TargetMeasured = costs.targetFor(QueueEvaluation)
		if qr.TargetMeasured {
			qr.LateCause = costs.Queues[QueueEvaluation].LateCause
		}
		qr.Forecast = pf.utilizationAt(n0)
		// 100 percent: the evaluations a second at the fleet that keeps
		// every worker busy the whole second.
		qr.MaxPerSecond = nonNegative(rates.PerSystem)*PipelineSystems(pf.CostPerSystemMs, pf.FixedNotSplitMs, pf.FixedSplitMs, pf.Workers, 1) + ownEvals
		busy[QueueEvaluation] = qr.Forecast * float64(pf.Workers)
		if systems > 0 {
			growth[QueueEvaluation] = pf.utilizationAt
		}
		qr.Headroom = HeadroomTo(qr.Forecast, qr.Target)
		f.Queues = append(f.Queues, qr)
	} else {
		add(QueueEvaluation, evalOK && dep.EvaluatorConcurrency > 0, evaluations, ownEvals, evalWall, dep.EvaluatorConcurrency, pipelineExtra, BasisSerial)
	}
	add(QueueCalcTick, calcOK && dep.EvaluatorConcurrency > 0 && (known || dep.CalcRulesPerSystem > 0), calcArrival, ownCalc, calcWall, dep.EvaluatorConcurrency, 0, BasisSerial)
	add(QueueSweep, sweepOK, 1/SweepTickSeconds, 0, float64(systems)*sweepWall, 1, 0, BasisSerial)
	// The calc tick is part of the pipeline's one worker: shown for its own
	// share, read through it. The sweep is a limit of its own.
	if q0(f.Queues, QueueEvaluation).Calibrated {
		for i := range f.Queues {
			if f.Queues[i].Queue == QueueCalcTick {
				f.Queues[i].CountedIn = QueueEvaluation
			}
		}
	}

	// Outbox arrival is not forecast until action-rule unit costs exist (#3354).
	add(QueueOutbox, false, 0, 0, 0, 0, 0, BasisEstimated)
	// The database is a resource: database time a second against the
	// database host's cores, bounded again by the pool.
	dbWorkers := min(dep.CoresByRole[RoleDatabase], dep.DatabasePoolMax)
	// A live calibration reads this install's own database; without one,
	// the bench's steps say how the database's time per item moves with
	// the fleet against the unit costs.
	dbFactor := factorFor(calibration, QueueDatabasePool)
	if _, live := calibration[QueueDatabasePool]; !live {
		dbFactor = FleetFactorAt(costs.Queues[QueueDatabasePool].Factors, systems)
	}
	lineDB := costs.Database.LandingDBMs
	if costs.Database.EventLineMeasured {
		lineDB = costs.Database.EventLineDBMs
	}
	dbSeconds := (samples*costs.Database.LandingDBMs + lines*lineDB + evaluations*costs.Database.EvaluationDBMs) / 1000 * dbFactor
	dbFixed := ownEvals * costs.Database.EvaluationDBMs / 1000 * dbFactor
	add(QueueDatabasePool, dbCalibrated && dbWorkers > 0, dbSeconds, dbFixed, 1, dbWorkers, 0, BasisResource)
	if dbCalibrated {
		f.DatabaseSecondsPerSecond = dbSeconds
	}

	// The bench's steps say how the CPU per item moves with the fleet
	// against the unit costs.
	cpuFactor := FleetFactorAt(costs.Queues[QueueServerCPU].Factors, systems)
	// The evaluator's CPU priced by the samples and the transitions is
	// itself the least-squares fit of those steps, so the steps' factor, its
	// residual at the corporate fleet, is not laid on it again.
	evalFactor := cpuFactor
	if !evalByRow {
		evalFactor = 1
	}
	for _, qq := range []Queue{QueueIngest, QueueEvaluation, QueueCalcTick} {
		if qq == QueueEvaluation {
			cores[qq] *= evalFactor
		} else {
			cores[qq] *= cpuFactor
		}
	}
	// The server runs the polls of the endpoints it collects itself: their
	// CPU is the server's, beside the queues'.
	col := collectionOf(volumes.Polls, costs)
	serverOK := true
	for _, qq := range []Queue{QueueIngest, QueueEvaluation, QueueCalcTick} {
		if _, ok := busy[qq]; !ok {
			serverOK = false
		}
		f.ServerCPUCores += cores[qq]
	}
	f.ServerCPUCores += col.server.cores
	// The server's CPU is a resource: the cores the load's measured CPU
	// takes against the cores the server has; 100 percent is every core
	// busy. Its items are cores' worth of work a second.
	fixedCores := evalFixedCores * evalFactor
	add(QueueServerCPU, serverOK && dep.CoresByRole[RoleServer] > 0, f.ServerCPUCores, fixedCores, 1, dep.CoresByRole[RoleServer], 0, BasisResource)

	for i := range f.Queues {
		qq := &f.Queues[i]
		if qq.Calibrated && qq.CountedIn == "" && known {
			if g := growth[qq.Queue]; g != nil {
				qq.FullAtSystems = reachAt(1, g)
				qq.LateAtSystems = reachAt(qq.Target, g)
			}
		}
	}

	// Bottleneck: the calibrated queue nearest its target (forecast over
	// target), first on ties; a queue read through another is not one.
	bi := -1
	for i, qq := range f.Queues {
		if qq.Calibrated && qq.CountedIn == "" && qq.Forecast > 0 && (bi < 0 || qq.Forecast/qq.Target > f.Queues[bi].Forecast/f.Queues[bi].Target) {
			bi = i
		}
	}
	for i := range f.Queues {
		qq := &f.Queues[i]
		if i == bi {
			qq.Bottleneck = true
			f.Bottleneck = qq.Queue
		}
		if qq.Calibrated && qq.CountedIn == "" && qq.Forecast >= qq.ScaleAt {
			qq.Action = ScaleOut
			if qq.Queue == QueueDatabasePool {
				qq.Action = ScaleUp
			}
		}
		if qq.Calibrated && qq.CountedIn == "" && (qq.Basis == BasisEstimated || !qq.TargetMeasured) {
			what := string(qq.Queue)
			if qq.Basis != BasisEstimated {
				what += ":target"
			}
			f.Estimated = append(f.Estimated, what)
		}
	}
	if bi >= 0 {
		f.EvaluationsPerSecondCeiling = evaluations / f.Queues[bi].Forecast
	}
	if lines > 0 && (len(lineRows) == 0 || !costs.Database.EventLineMeasured) {
		f.Estimated = append(f.Estimated, EventLineKind)
	}
	if speed == 1 && dep.Speed.From == "" {
		f.Estimated = append(f.Estimated, "speed_ratio")
	}

	f.SystemsPerServer = systemsPerServer(f.Queues, growth, systems, known)
	// Never claim a fleet larger than the bench measured: a figure past it
	// (or one that never gets there) is capped at it and marked "at least".
	if up := costs.MeasuredUpTo; up > 0 {
		f.MeasuredUpTo, f.BeyondMeasured = up, systems > up
		if f.SystemsPerServer > up {
			f.SystemsPerServer, f.SystemsPerServerAtLeast = up, true
		}
		for i := range f.Queues {
			qq := &f.Queues[i]
			if qq.FullAtSystems > up || qq.FullAtSystems < 0 {
				qq.FullAtSystems, qq.FullAtLeast = up, true
			}
			if qq.LateAtSystems > up || qq.LateAtSystems < 0 {
				qq.LateAtSystems, qq.LateAtLeast = up, true
			}
		}
	}

	f.Roles = roles(&f, volumes, costs, dep, samples, col, serverOK, busy)
	f.Plan = PlanFor(f.Queues, cores[QueueIngest], cores[QueueEvaluation]+cores[QueueCalcTick], busy[QueueDatabasePool], dep)
	// The sizing table reads the plan: each server's cores once the ingest
	// is split between the servers it names.
	for i := range f.Roles {
		if f.Roles[i].Role == RoleServer && serverOK {
			f.Roles[i].Cores = f.Plan.ServerCores
			if col.server.cores > 0 {
				f.Roles[i].Cores += int(math.Ceil(col.server.cores/CPUTargetUtilization - 1e-9))
			}
		}
	}
	return f
}

// systemsPerServer is how many systems one server holds before one of its
// queues (ingest, the evaluation pipeline, the server's CPU; the calc tick
// and the sweep are read through the pipeline) reaches its target. growth
// says how each queue's utilization grows with the systems. 0 when it cannot
// be said: no systems, the evaluation pipeline not priced, no measured
// evaluation rate (counting every sample would say far fewer than a server
// holds), or the fixed load alone at the target.
func systemsPerServer(qs []QueueResult, growth map[Queue]func(float64) float64, systems int, known bool) int {
	if systems <= 0 || !known {
		return 0
	}
	most, priced, any := math.Inf(1), false, false
	for _, q := range qs {
		switch q.Queue {
		case QueueIngest, QueueEvaluation, QueueCalcTick, QueueSweep, QueueServerCPU:
		default:
			continue
		}
		g := growth[q.Queue]
		if !q.Calibrated || q.CountedIn != "" || g == nil || !positive(g(float64(systems))) {
			continue
		}
		priced = priced || q.Queue == QueueEvaluation
		any = true
		if n := reachAt(q.Target, g); n >= 0 {
			most = math.Min(most, float64(n))
		}
	}
	if !priced || !any || math.IsInf(most, 1) {
		return 0
	}
	return int(most)
}

// reachAt is the systems at which g reaches mark: 0 when it is there with
// none, -1 when it never gets there.
func reachAt(mark float64, g func(float64) float64) int {
	if g(0) >= mark {
		return 0
	}
	if n := SystemsReaching(mark, g); n > 0 {
		return n
	}
	return -1
}

// q0 is the result of queue name in qs, empty when it is not there.
func q0(qs []QueueResult, name Queue) QueueResult {
	for _, q := range qs {
		if q.Queue == name {
			return q
		}
	}
	return QueueResult{}
}

// evaluationsLabel is the plain words the page shows beside the evaluation
// rate.
func evaluationsLabel(s EvaluationSource) string {
	switch s {
	case EvaluationsMeasured:
		return MeasuredLabel
	case EvaluationsBench:
		return BenchRateLabel
	case EvaluationsStandard:
		return StandardRateLabel
	}
	return UpperBoundLabel
}

func roles(f *Forecast, v Volume, costs SizingCosts, dep Deployment, samples float64, col collection, serverOK bool, busy map[Queue]float64) []RoleSize {
	missing := func(name string) { f.NotYetCalibrated = append(f.NotYetCalibrated, name) }
	bindings := float64(systemCount(v)) * float64(max(v.Standards, 0))

	// Server RAM: per-entity costs times the entities held. A driver task's
	// memory is the outpost's, which runs the task, and is read below.
	ram := int64(0)
	ramGap, diskGap := false, false
	serverEntities := 0
	var taskRows []EntityCost
	for _, e := range costs.Entities {
		if strings.HasPrefix(e.Entity, DriverTaskEntity) {
			if e.State == Calibrated {
				taskRows = append(taskRows, e)
			}
			continue
		}
		serverEntities++
		switch {
		case e.State != Calibrated:
			missing(RoleServer + ":ram:" + e.Entity)
			ramGap = true
		// The unit-cost file names the evaluation key's entry
		// evaluation_key_map_entry (internal/storage/eval_entity_ram.go).
		case e.Entity == "binding" || e.Entity == "fingerprint" || e.Entity == "evaluation_key" || e.Entity == "evaluation_key_map_entry":
			ram += int64(math.Ceil(e.RAMBytes * bindings))
		default:
			// A count the Volume does not carry (series, ...).
			missing(RoleServer + ":ram:" + e.Entity)
			ramGap = true
		}
	}
	if serverEntities == 0 {
		missing(RoleServer + ":ram")
		ramGap = true
	}

	// Collection RAM: a driver task's memory, by its transport, times the
	// tasks held (the polls a second times the task's own cadence), on the
	// machine that runs it. The outpost's is the default; the server holds
	// those of the endpoints it collects itself.
	outpostRAMGap := false
	if !col.anyRAM {
		missing(RoleOutpost + ":ram:" + strings.TrimSuffix(DriverTaskEntity, "/"))
		outpostRAMGap = true
	}
	for _, t := range col.outpost.noRAM {
		missing(RoleOutpost + ":ram:" + DriverTaskEntity + transportName(t))
		outpostRAMGap = true
	}
	for _, t := range col.server.noRAM {
		missing(RoleServer + ":ram:" + DriverTaskEntity + transportName(t))
		ramGap = true
	}
	ram += col.server.ramBytes
	outpostRAM := col.outpost.ramBytes

	// Database disk: per lane, the bytes one landed sample keeps there for a
	// day, times the samples landed a day, times the lane's retention days.
	// A row that is not a lane's (a whole-fleet growth figure) is not read.
	disk := int64(0)
	var laneDisk []LaneDisk
	lanes := make([]string, 0, len(dep.RetentionDaysByLane))
	for lane, days := range dep.RetentionDaysByLane {
		if days > 0 {
			lanes = append(lanes, lane)
		}
	}
	sort.Strings(lanes)
	if len(lanes) == 0 {
		missing(RoleDatabase + ":disk")
		diskGap = true
	}
	for _, lane := range lanes {
		r, ok := laneRow(costs.Retention, lane)
		if !ok {
			missing(RoleDatabase + ":disk:" + lane)
			diskGap = true
			continue
		}
		days := dep.RetentionDaysByLane[lane]
		perDay := r.BytesPerDay * samples * 86400
		held := int64(math.Ceil(perDay * float64(days)))
		disk += held
		laneDisk = append(laneDisk, LaneDisk{Lane: lane, Days: days, BytesPerDay: int64(math.Ceil(perDay)), Bytes: held})
	}

	outpostOK := col.anyCPU && len(col.outpost.noCPU) == 0
	if !col.anyCPU {
		missing(RoleOutpost + ":cores")
	}
	for _, t := range col.outpost.noCPU {
		missing(RoleOutpost + ":cores:" + transportName(t))
	}
	for _, t := range col.server.noCPU {
		missing(RoleServer + ":cores:" + transportName(t))
	}
	serverOK = serverOK && len(col.server.noCPU) == 0

	state := func(ok bool) FigureState {
		if ok {
			return FigureCalibrated
		}
		return FigureNotYetCalibrated
	}
	_, dbOK := busy[QueueDatabasePool]
	out := []RoleSize{
		{Role: RoleServer, Cores: coresFor(f.ServerCPUCores), RAMBytes: ram, CoresState: state(serverOK), CollectionCores: col.server.cores, CollectionRAMBytes: col.server.ramBytes},
		{Role: RoleDatabase, Cores: coresFor(busy[QueueDatabasePool]), DiskBytes: disk, CoresState: state(dbOK), DiskLanes: laneDisk},
		{Role: RoleOutpost, Cores: coresFor(col.outpost.cores), RAMBytes: outpostRAM, CoresState: state(outpostOK), CollectionCores: col.outpost.cores, CollectionRAMBytes: col.outpost.ramBytes},
	}
	for i := range out {
		r := &out[i]
		base, ok := costs.Base[r.Role]
		if !ok {
			missing(r.Role + ":base")
		}
		r.RAMBytes += base.RAMBytes
		r.DiskBytes += base.DiskBytes
		// A figure a role carries per entity (server and outpost memory,
		// database disk) is calibrated when those costs and the base are; any
		// other is the base alone, which is not used when it is zero.
		switch r.Role {
		case RoleServer:
			r.RAMState = figureState(ok, true, ramGap, base.RAMBytes)
		case RoleOutpost:
			r.RAMState = figureState(ok, true, outpostRAMGap, base.RAMBytes)
		default:
			r.RAMState = figureState(ok, false, false, base.RAMBytes)
		}
		r.DiskState = figureState(ok, r.Role == RoleDatabase, diskGap, base.DiskBytes)
	}
	return out
}

// transportName is a transport as a not-calibrated entry names it.
func transportName(t string) string {
	if t == "" {
		return "unknown"
	}
	return t
}

// DriverTaskEntity is the prefix of a driver task's memory row
// ("driver_task/<transport>/<cadence>"): the outpost's, per task it runs.
const DriverTaskEntity = "driver_task/"

// laneRow is the first calibrated retention row of a lane.
func laneRow(rs []RetentionCost, lane string) (RetentionCost, bool) {
	for _, r := range rs {
		if r.Kind == lane && r.State == Calibrated {
			return r, true
		}
	}
	return RetentionCost{}, false
}

func coresFor(busyCores float64) int {
	return max(1, int(math.Ceil(nonNegative(busyCores)/CPUTargetUtilization-1e-9)))
}

// rows are the calibrated rows of the kinds match takes, one per kind and
// host: a row priced for one window class refines its kind's whole row and is
// not a second price for it, so it is left out of the mean.
func rows(c UnitCosts, match func(string) bool) []OperationCost {
	var out []OperationCost
	for _, o := range c.Operations {
		if o.State == Calibrated && o.WindowClass == "" && match(o.Kind) {
			out = append(out, o)
		}
	}
	return out
}

// mixMean is the mean of f over rs, each "evaluation:<kind>" row weighted by
// its kind's rate in mix: the cost of one evaluation of that mix. With no
// mix, or no row of a kind the mix runs, it is the plain mean.
func mixMean(rs []OperationCost, mix KindRates, f func(OperationCost) float64) float64 {
	if mix.Total() > 0 {
		s, w := 0.0, 0.0
		for _, r := range rs {
			if x := mix.Of(strings.TrimPrefix(r.Kind, "evaluation:")); x > 0 && strings.HasPrefix(r.Kind, "evaluation:") {
				s += x * f(r)
				w += x
			}
		}
		if w > 0 {
			return s / w
		}
	}
	return mean(rs, f)
}

func mean(rs []OperationCost, f func(OperationCost) float64) float64 {
	if len(rs) == 0 {
		return 0
	}
	s := 0.0
	for _, r := range rs {
		s += f(r)
	}
	return s / float64(len(rs))
}

// WhatIf answers "what if we added this": Model on volumes plus delta. It is
// the same function as Model, with the volumes summed first; there is no
// separate path.
func WhatIf(volumes, delta Volume, costs SizingCosts, dep Deployment, calibration map[Queue]float64) Forecast {
	return Model(AddVolumes(volumes, delta), costs, dep, calibration)
}

// AddVolumes sums two Volumes without modifying either. Polls are
// concatenated; a task present in both stays two entries, so the arrival sums.
func AddVolumes(a, b Volume) Volume {
	out := Volume{
		SystemsByType: map[string]int{},
		Standards:     a.Standards + b.Standards,
		Drivers:       a.Drivers + b.Drivers,
		CalcRules:     a.CalcRules + b.CalcRules,
		LowerBound:    a.LowerBound || b.LowerBound,
		Rates:         a.Rates,
		// Event lines land beside the samples: both volumes' sum.
		EventLinesPerSecond: nonNegative(a.EventLinesPerSecond) + nonNegative(b.EventLinesPerSecond),
	}
	// One rate per system holds for the sum: the first volume's (the
	// install's own, when a delta is added to it), else the second's.
	if !out.Rates.Known() {
		out.Rates = b.Rates
	}
	for k, n := range a.SystemsByType {
		out.SystemsByType[k] += n
	}
	for k, n := range b.SystemsByType {
		out.SystemsByType[k] += n
	}
	out.Polls = append(append([]PollVolume{}, a.Polls...), b.Polls...)
	return out
}

// figureState reads one memory or disk figure: baseOK is whether the role has
// a measured base, counted whether the role carries the figure per entity,
// gap whether one of those costs is missing, and base the base's own figure.
func figureState(baseOK, counted, gap bool, base int64) FigureState {
	switch {
	case !baseOK || (counted && gap):
		return FigureNotYetCalibrated
	case counted || base > 0:
		return FigureCalibrated
	default:
		return FigureNotUsed
	}
}
