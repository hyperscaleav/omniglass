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
	// utilization a role is sized to run at, leaving 30 percent headroom.
	TargetUtilization = 0.7
	// ScaleThreshold is the ruled forecast threshold (epic #3281, 2026-12-05:
	// alarm at 80 percent) at which a queue gets a scale action.
	ScaleThreshold = 0.8
	// CalcTickSeconds is the calculation tick cadence, the ruled 30 s
	// production basis.
	CalcTickSeconds = 30.0
	// ProductionPollSeconds is the ruled production poll interval.
	ProductionPollSeconds = 30.0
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
	// EvaluationsLabel is "upper bound": every sample is treated as a change.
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

// Model forecasts utilization, sizing and the bottleneck for a Volume from
// unit costs under a Deployment. It is pure: the same inputs give an
// identical Forecast.
//
// calibration scales each queue's calibrated service time to the live one
// (see Calibration); a queue absent from it is used as calibrated. Arrival
// follows the poll cadence in the Volume (PollsPerSecond). Evaluations per
// second is the upper bound: every sample is treated as a change.
func Model(volumes Volume, costs SizingCosts, dep Deployment, calibration map[Queue]float64) Forecast {
	var f Forecast
	f.EvaluationsLabel = UpperBoundLabel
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

	evalRows := rows(costs.UnitCosts, func(k string) bool { return k == "evaluation" || strings.HasPrefix(k, "evaluation:") })
	service := func(rs []OperationCost, q Queue) float64 {
		return mean(rs, func(o OperationCost) float64 { return o.Millicores }) / 1000 * factorFor(calibration, q)
	}
	dbCalibrated := costs.Database.State == Calibrated

	busy := map[Queue]float64{}
	add := func(q Queue, calibrated bool, arrival, svc float64, workers int) {
		qr := QueueResult{Queue: q, Action: ScaleNone}
		if calibrated {
			qr.Calibrated = true
			qr.Forecast = Utilization(arrival, svc, workers)
			qr.Headroom = Headroom(qr.Forecast)
			busy[q] = nonNegative(arrival) * svc
		} else {
			missing(string(q))
		}
		f.Queues = append(f.Queues, qr)
	}

	ingest := rows(costs.UnitCosts, exact("ingest"))
	add(QueueIngest, len(ingest) > 0 && dep.IngestSlots > 0, samples, service(ingest, QueueIngest), dep.IngestSlots)
	add(QueueEvaluation, len(evalRows) > 0 && dep.EvaluatorConcurrency > 0, samples, service(evalRows, QueueEvaluation), dep.EvaluatorConcurrency)
	calc := rows(costs.UnitCosts, exact("calc_tick"))
	calcArrival := (float64(systems)*nonNegative(dep.CalcRulesPerSystem) + float64(max(volumes.CalcRules, 0))) / CalcTickSeconds
	add(QueueCalcTick, len(calc) > 0 && dep.EvaluatorConcurrency > 0 && dep.CalcRulesPerSystem > 0, calcArrival, service(calc, QueueCalcTick), dep.EvaluatorConcurrency)
	// Outbox arrival is not forecast until action-rule unit costs exist (#3354).
	add(QueueOutbox, false, 0, 0, 0)
	// The database queue is database time: milliseconds held per second,
	// served by the database's cores, bounded again by the pool.
	dbWorkers := min(dep.CoresByRole[RoleDatabase], dep.DatabasePoolMax)
	dbSeconds := (samples*costs.Database.LandingDBMs + samples*costs.Database.EvaluationDBMs) / 1000 * factorFor(calibration, QueueDatabasePool)
	add(QueueDatabasePool, dbCalibrated && dbWorkers > 0, dbSeconds, 1, dbWorkers)

	// Bottleneck: highest forecast among calibrated queues, first on ties.
	bi := -1
	for i, q := range f.Queues {
		if q.Calibrated && q.Forecast > 0 && (bi < 0 || q.Forecast > f.Queues[bi].Forecast) {
			bi = i
		}
	}
	for i := range f.Queues {
		q := &f.Queues[i]
		if i == bi {
			q.Bottleneck = true
			f.Bottleneck = q.Queue
		}
		if q.Calibrated && q.Forecast >= ScaleThreshold {
			q.Action = ScaleOut
			if q.Queue == QueueDatabasePool {
				q.Action = ScaleUp
			}
		}
	}
	if bi >= 0 {
		f.EvaluationsPerSecondUpperBound = samples / f.Queues[bi].Forecast
	}

	f.Roles = roles(&f, volumes, costs, dep, systems, samples, pollsPerSecond, busy)
	return f
}

func roles(f *Forecast, v Volume, costs SizingCosts, dep Deployment, systems int, samples, pollsPerSecond float64, busy map[Queue]float64) []RoleSize {
	missing := func(name string) { f.NotYetCalibrated = append(f.NotYetCalibrated, name) }
	bindings := float64(systems) * float64(max(v.Standards, 0))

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
		disk += int64(math.Ceil(r.BytesPerDay * samples * 86400 * float64(dep.RetentionDaysByLane[lane])))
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
	has := func(qs ...Queue) bool {
		for _, q := range qs {
			if _, ok := busy[q]; !ok {
				return false
			}
		}
		return true
	}
	out := []RoleSize{
		{Role: RoleServer, Cores: coresFor(busy[QueueIngest] + busy[QueueEvaluation] + busy[QueueCalcTick]), RAMBytes: ram, CoresState: state(has(QueueIngest, QueueEvaluation, QueueCalcTick))},
		{Role: RoleDatabase, Cores: coresFor(busy[QueueDatabasePool]), DiskBytes: disk, CoresState: state(has(QueueDatabasePool))},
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
