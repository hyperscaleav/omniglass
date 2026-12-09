package capacity

import (
	"math"
	"sort"
	"strings"
)

// Policy and cadence constants. These are not measured costs; each is a named
// ruling so the answer is reproducible.
const (
	// TargetUtilization is a sizing policy, not a measurement: the
	// utilization a queue or a role's CPU is sized to run at, leaving 30
	// percent headroom. The pipeline's queues have their own (see
	// PipelineTargetUtilization and TargetFor).
	TargetUtilization = 0.7
	// ScaleThreshold is the ruled forecast threshold (epic #3281, 2026-12-05:
	// alarm at 80 percent) at which a queue gets a scale action.
	ScaleThreshold = 0.8
	// PipelineTargetUtilization is the target of the evaluation pipeline's
	// queues: evaluation, the calc tick and the sweep, which share one
	// worker. The architect ruled 50 percent (2026-12-09), where the bench
	// held: its one worker fell behind its ticks at about 71 percent busy, so
	// 70 percent leaves no room.
	PipelineTargetUtilization = 0.5
	// PipelineScaleThreshold is where a pipeline queue gets a scale action:
	// 10 points over its target, as ScaleThreshold is over
	// TargetUtilization, and under the 71 percent the bench fell behind at.
	PipelineScaleThreshold = 0.6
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
	pollsPerSecond := 0.0
	for _, p := range volumes.Polls {
		pollsPerSecond += nonNegative(p.PollsPerSecond)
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
	// wall is the service time of one item, in seconds; cpu its CPU, in
	// cores at one a second. A row with no measured wall time is no price
	// for a queue's service.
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
		return mean(timed, func(o OperationCost) float64 { return o.WallMs }) / 1000 * factorFor(calibration, q), true
	}
	cpu := func(rs []OperationCost, q Queue) float64 {
		return mean(rs, func(o OperationCost) float64 { return o.Millicores }) / 1000 * factorFor(calibration, q)
	}
	dbCalibrated := costs.Database.State == Calibrated

	// busy is each queue's worker-seconds a second; cores the server's CPU
	// the same load takes.
	busy := map[Queue]float64{}
	cores := map[Queue]float64{}
	add := func(q Queue, calibrated bool, arrival, svc float64, workers int) {
		qr := QueueResult{Queue: q, Action: ScaleNone}
		if calibrated {
			qr.Calibrated = true
			qr.Forecast = Utilization(arrival, svc, workers)
			qr.Headroom = HeadroomTo(qr.Forecast, TargetFor(q))
			busy[q] = nonNegative(arrival) * svc
		} else {
			missing(string(q))
		}
		f.Queues = append(f.Queues, qr)
	}

	ingest := rows(costs.UnitCosts, exact("ingest"))
	ingestWall, ingestOK := wall(ingest, QueueIngest)
	add(QueueIngest, ingestOK && dep.IngestSlots > 0, samples, ingestWall, dep.IngestSlots)
	cores[QueueIngest] = samples * cpu(ingest, QueueIngest)

	evalWall, evalOK := wall(evalRows, QueueEvaluation)
	add(QueueEvaluation, evalOK && dep.EvaluatorConcurrency > 0, evaluations, evalWall, dep.EvaluatorConcurrency)
	cores[QueueEvaluation] = evaluations * cpu(evalRows, QueueEvaluation)

	calc := rows(costs.UnitCosts, exact("calc_tick"))
	calcWall, calcOK := wall(calc, QueueCalcTick)
	add(QueueCalcTick, calcOK && dep.EvaluatorConcurrency > 0 && (known || dep.CalcRulesPerSystem > 0), calcArrival, calcWall, dep.EvaluatorConcurrency)
	// With a measured rate the calc rules' evaluations are already among
	// the evaluations priced above, so only the rules a delta adds are new
	// CPU here; counted every sample, the calc tick is its own load.
	calcCPUArrival := calcArrival
	if known {
		calcCPUArrival = calcRules
	}
	cores[QueueCalcTick] = calcCPUArrival * cpu(calc, QueueCalcTick)

	// The sweep: one pass a tick, one pass at a time, each as long as the
	// systems it covers times a pass's wall time per system. The bench's
	// sweep fell behind its tick first, so it is its own queue. Its CPU and
	// database time are the evaluations it runs, already priced above.
	sweep := rows(costs.UnitCosts, exact(SweepPassKind))
	sweepWall, sweepOK := wall(sweep, QueueSweep)
	add(QueueSweep, sweepOK, 1/SweepTickSeconds, float64(systems)*sweepWall, 1)

	// Outbox arrival is not forecast until action-rule unit costs exist (#3354).
	add(QueueOutbox, false, 0, 0, 0)
	// The database queue is database time: milliseconds held per second,
	// served by the database's cores, bounded again by the pool.
	dbWorkers := min(dep.CoresByRole[RoleDatabase], dep.DatabasePoolMax)
	dbSeconds := (samples*costs.Database.LandingDBMs + evaluations*costs.Database.EvaluationDBMs) / 1000 * factorFor(calibration, QueueDatabasePool)
	add(QueueDatabasePool, dbCalibrated && dbWorkers > 0, dbSeconds, 1, dbWorkers)
	if dbCalibrated {
		f.DatabaseSecondsPerSecond = dbSeconds
	}

	// Bottleneck: the calibrated queue nearest its target (forecast over
	// target), first on ties.
	bi := -1
	for i, q := range f.Queues {
		if q.Calibrated && q.Forecast > 0 && (bi < 0 || q.Forecast/TargetFor(q.Queue) > f.Queues[bi].Forecast/TargetFor(f.Queues[bi].Queue)) {
			bi = i
		}
	}
	for i := range f.Queues {
		q := &f.Queues[i]
		if i == bi {
			q.Bottleneck = true
			f.Bottleneck = q.Queue
		}
		if q.Calibrated && q.Forecast >= ScaleThresholdFor(q.Queue) {
			q.Action = ScaleOut
			if q.Queue == QueueDatabasePool {
				q.Action = ScaleUp
			}
		}
	}
	if bi >= 0 {
		f.EvaluationsPerSecondCeiling = evaluations / f.Queues[bi].Forecast
	}

	serverOK := true
	for _, q := range []Queue{QueueIngest, QueueEvaluation, QueueCalcTick} {
		if _, ok := busy[q]; !ok {
			serverOK = false
		}
		f.ServerCPUCores += cores[q]
	}
	// The fixed part of each server queue's utilization and of the CPU: what
	// the platform's own rules take at no systems at all.
	fixed := map[Queue]float64{}
	if evalOK && dep.EvaluatorConcurrency > 0 {
		fixed[QueueEvaluation] = Utilization(ownEvals, evalWall, dep.EvaluatorConcurrency)
	}
	if calcOK && dep.EvaluatorConcurrency > 0 {
		fixed[QueueCalcTick] = Utilization(ownCalc, calcWall, dep.EvaluatorConcurrency)
	}
	fixedCores := ownEvals * cpu(evalRows, QueueEvaluation)
	f.SystemsPerServer = systemsPerServer(f.Queues, fixed, f.ServerCPUCores, fixedCores, dep.CoresByRole[RoleServer], systems, known)

	f.Roles = roles(&f, volumes, costs, dep, samples, pollsPerSecond, serverOK, busy)
	f.Plan = PlanFor(f.Queues, cores[QueueIngest], cores[QueueEvaluation]+cores[QueueCalcTick], busy[QueueDatabasePool], dep)
	// The sizing table reads the plan: each server's cores once the ingest
	// is split between the servers it names.
	for i := range f.Roles {
		if f.Roles[i].Role == RoleServer && serverOK {
			f.Roles[i].Cores = f.Plan.ServerCores
		}
	}
	return f
}

// systemsPerServer is how many systems one server holds before its busiest
// queue (ingest, evaluation, the calc tick, the sweep) reaches its target
// (TargetFor: 50 percent for the pipeline's queues, 70 for ingest) or its CPU
// reaches TargetUtilization. Each figure is a fixed
// part (fixed, fixedCores: the platform's own rules, there at no systems)
// plus a part that grows straight with the systems, so a figure u at the
// systems now reaches the target at systems x (target - fixed) / (u - fixed).
// The bench shows why the pipeline's target is 50 percent: its one worker
// held at about half busy and fell behind at about 71 percent. 0 when it
// cannot be said: no
// systems, the evaluation queue not priced, no measured evaluation rate
// (counting every sample would say far fewer than a server holds), or the
// fixed load alone at the target.
func systemsPerServer(qs []QueueResult, fixed map[Queue]float64, cpuCores, fixedCores float64, serverCores, systems int, known bool) int {
	if systems <= 0 || !known {
		return 0
	}
	most, priced, any := math.Inf(1), false, false
	reach := func(u, u0, target float64) {
		u0 = math.Min(nonNegative(u0), u)
		if !positive(u) {
			return
		}
		any = true
		if u0 >= target {
			most = 0
			return
		}
		if grows := u - u0; positive(grows) {
			most = math.Min(most, float64(systems)*(target-u0)/grows)
		}
	}
	for _, q := range qs {
		switch q.Queue {
		case QueueIngest, QueueEvaluation, QueueCalcTick, QueueSweep:
		default:
			continue
		}
		if q.Calibrated {
			reach(q.Forecast, fixed[q.Queue], TargetFor(q.Queue))
			priced = priced || q.Queue == QueueEvaluation
		}
	}
	if serverCores > 0 {
		reach(cpuCores/float64(serverCores), fixedCores/float64(serverCores), TargetUtilization)
	}
	if !priced || !any || math.IsInf(most, 1) {
		return 0
	}
	return int(math.Floor(most))
}

// evaluationsLabel is the plain words the page shows beside the evaluation
// rate.
func evaluationsLabel(s EvaluationSource) string {
	switch s {
	case EvaluationsMeasured:
		return MeasuredLabel
	case EvaluationsBench:
		return BenchRateLabel
	}
	return UpperBoundLabel
}

func roles(f *Forecast, v Volume, costs SizingCosts, dep Deployment, samples, pollsPerSecond float64, serverOK bool, busy map[Queue]float64) []RoleSize {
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

	// Outpost RAM: a driver task's memory times the tasks run. A task polls
	// once a cadence, so the tasks are the polls a second times the cadence,
	// the ruled production basis (ProductionPollSeconds); the memory is the
	// mean of the measured driver tasks, as the poll's CPU is.
	outpostRAM, outpostRAMGap := int64(0), false
	if len(taskRows) == 0 {
		missing(RoleOutpost + ":ram:" + strings.TrimSuffix(DriverTaskEntity, "/"))
		outpostRAMGap = true
	} else {
		perTask := 0.0
		for _, e := range taskRows {
			perTask += e.RAMBytes
		}
		perTask /= float64(len(taskRows))
		tasks := math.Round(pollsPerSecond * ProductionPollSeconds)
		outpostRAM = int64(math.Ceil(perTask * tasks))
	}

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

	outpostBusy, outpostOK := 0.0, false
	if poll := rows(costs.UnitCosts, exact("poll")); len(poll) > 0 {
		outpostBusy = pollsPerSecond * mean(poll, func(o OperationCost) float64 { return o.Millicores }) / 1000
		outpostOK = true
	}
	if !outpostOK {
		missing(RoleOutpost + ":cores")
	}

	state := func(ok bool) FigureState {
		if ok {
			return FigureCalibrated
		}
		return FigureNotYetCalibrated
	}
	_, dbOK := busy[QueueDatabasePool]
	out := []RoleSize{
		{Role: RoleServer, Cores: coresFor(f.ServerCPUCores), RAMBytes: ram, CoresState: state(serverOK)},
		{Role: RoleDatabase, Cores: coresFor(busy[QueueDatabasePool]), DiskBytes: disk, CoresState: state(dbOK), DiskLanes: laneDisk},
		{Role: RoleOutpost, Cores: coresFor(outpostBusy), RAMBytes: outpostRAM, CoresState: state(outpostOK)},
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
	return max(1, int(math.Ceil(nonNegative(busyCores)/TargetUtilization-1e-9)))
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
