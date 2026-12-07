package capacity

import (
	"math"
	"sort"
	"strings"
)

// Sizing assumptions. They are the model's own arithmetic, not measured
// costs; each is a named constant so the answer is reproducible.
const (
	// TargetUtilization is the utilization a role is sized to run at.
	TargetUtilization = 0.7
	// ScaleThreshold is the forecast utilization at which a bottleneck gets a
	// scale action.
	ScaleThreshold = 0.8
	// CalcTickSeconds is the calculation tick cadence (30 s production basis).
	CalcTickSeconds = 30.0
	// RetentionDays is the retention window disk is sized for.
	RetentionDays = 30.0
	// OutboxPerEvaluation is outbox rows per evaluation: 1, an upper bound.
	OutboxPerEvaluation = 1.0

	baseServerRAM   = int64(512 << 20)
	baseDatabaseRAM = int64(1 << 30)
	baseOutpostRAM  = int64(256 << 20)
	baseDiskBytes   = int64(10 << 30)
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

// queueSpec ties a queue to its unit-cost kind and arrival.
type kindMatch func(kind string) bool

func exact(k string) kindMatch { return func(s string) bool { return s == k } }

// Model forecasts utilization, sizing and the bottleneck for a Volume from
// unit costs. It is pure: the same inputs give an identical Forecast.
//
// calibration scales each queue's calibrated service time to the live one
// (see Calibration); a queue absent from it is used as calibrated. Workers per
// queue are the cores of the host class the costs were measured on.
func Model(volumes Volume, costs UnitCosts, calibration map[Queue]float64) Forecast {
	var f Forecast
	f.EvaluationsLabel = UpperBoundLabel

	samples := 0.0
	for _, p := range volumes.Polls {
		if s, ok := p.SamplesPerSecond(); ok {
			samples += nonNegative(s)
		} else {
			f.NotForecastYet = append(f.NotForecastYet, p.Driver+"/"+p.Task)
		}
	}
	sort.Strings(f.NotForecastYet)
	pollsPerSecond := 0.0
	for _, p := range volumes.Polls {
		pollsPerSecond += nonNegative(p.PollsPerSecond)
	}
	systems := 0
	for _, n := range volumes.SystemsByType {
		if n > 0 {
			systems += n
		}
	}

	evalRows := rows(costs, func(k string) bool { return k == "evaluation" || strings.HasPrefix(k, "evaluation:") })
	ingest := rows(costs, exact("ingest"))
	statementsIngest := mean(ingest, func(o OperationCost) float64 { return o.Statements })
	statementsEval := mean(evalRows, func(o OperationCost) float64 { return o.Statements })

	type qdef struct {
		q       Queue
		arrival float64
		rows    []OperationCost
	}
	defs := []qdef{
		{QueueIngest, samples, ingest},
		{QueueEvaluation, samples, evalRows},
		{QueueCalcTick, float64(systems) / CalcTickSeconds, rows(costs, exact("calc_tick"))},
		{QueueOutbox, samples * OutboxPerEvaluation, rows(costs, exact("outbox"))},
		{QueueDatabasePool, samples*statementsIngest + samples*statementsEval, rows(costs, exact("database_pool"))},
	}

	busy := map[Queue]float64{}
	for _, d := range defs {
		qr := QueueResult{Queue: d.q}
		if len(d.rows) == 0 {
			f.NotYetCalibrated = append(f.NotYetCalibrated, string(d.q))
			qr.Action = ScaleNone
			f.Queues = append(f.Queues, qr)
			continue
		}
		service := mean(d.rows, func(o OperationCost) float64 { return o.Millicores }) / 1000 * factorFor(calibration, d.q)
		workers := workersOf(d.rows)
		qr.Calibrated = true
		qr.Forecast = Utilization(d.arrival, service, workers)
		qr.Headroom = Headroom(qr.Forecast)
		busy[d.q] = nonNegative(d.arrival) * service
		f.Queues = append(f.Queues, qr)
	}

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
		} else {
			q.Action = ScaleNone
		}
	}
	if bi >= 0 && f.Queues[bi].Forecast > 0 {
		f.EvaluationsPerSecondUpperBound = samples / f.Queues[bi].Forecast
	}

	f.Roles = roles(&f, volumes, costs, systems, samples, pollsPerSecond, busy)
	return f
}

func roles(f *Forecast, v Volume, costs UnitCosts, systems int, samples, pollsPerSecond float64, busy map[Queue]float64) []RoleSize {
	bindings := float64(systems) * float64(max(v.Standards, 0))

	serverBusy := busy[QueueIngest] + busy[QueueEvaluation] + busy[QueueCalcTick] + busy[QueueOutbox]
	ram := baseServerRAM
	entityOK := len(costs.Entities) > 0
	for _, e := range costs.Entities {
		if e.State != Calibrated {
			entityOK = false
			continue
		}
		ram += int64(math.Ceil(e.RAMBytes * bindings))
	}
	if !entityOK {
		f.NotYetCalibrated = append(f.NotYetCalibrated, RoleServer+":ram")
	}

	// Each retention row prices one retained sample per day of retention;
	// disk is the mean row times samples kept over the retention window.
	diskBytes, retentionOK, n := 0.0, len(costs.Retention) > 0, 0
	for _, r := range costs.Retention {
		if r.State != Calibrated {
			retentionOK = false
			continue
		}
		diskBytes += r.BytesPerDay
		n++
	}
	if n > 0 {
		diskBytes = diskBytes / float64(n) * samples * 86400 * RetentionDays
	}
	if !retentionOK {
		f.NotYetCalibrated = append(f.NotYetCalibrated, RoleDatabase+":disk")
	}
	disk := baseDiskBytes + int64(math.Ceil(diskBytes))

	outpostBusy := 0.0
	poll := rows(costs, exact("poll"))
	if len(poll) > 0 {
		outpostBusy = pollsPerSecond * mean(poll, func(o OperationCost) float64 { return o.Millicores }) / 1000
	} else {
		f.NotYetCalibrated = append(f.NotYetCalibrated, RoleOutpost+":cores")
	}

	return []RoleSize{
		{Role: RoleServer, Cores: coresFor(serverBusy), RAMBytes: ram, DiskBytes: baseDiskBytes},
		{Role: RoleDatabase, Cores: coresFor(busy[QueueDatabasePool]), RAMBytes: baseDatabaseRAM + disk/10, DiskBytes: disk},
		{Role: RoleOutpost, Cores: coresFor(outpostBusy), RAMBytes: baseOutpostRAM, DiskBytes: baseDiskBytes},
	}
}

func coresFor(busyCores float64) int {
	return max(1, int(math.Ceil(nonNegative(busyCores)/TargetUtilization-1e-9)))
}

func rows(c UnitCosts, match kindMatch) []OperationCost {
	var out []OperationCost
	for _, o := range c.Operations {
		if o.State == Calibrated && match(o.Kind) {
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

func workersOf(rs []OperationCost) int {
	w := 0
	for _, r := range rs {
		if r.Host.Cores > 0 && (w == 0 || r.Host.Cores < w) {
			w = r.Host.Cores
		}
	}
	return max(w, 1)
}

// WhatIf answers "what if we added this": Model on volumes plus delta. It is
// the same function as Model, with the volumes summed first; there is no
// separate path.
func WhatIf(volumes, delta Volume, costs UnitCosts, calibration map[Queue]float64) Forecast {
	return Model(AddVolumes(volumes, delta), costs, calibration)
}

// AddVolumes sums two Volumes without modifying either. Polls are
// concatenated; a task present in both stays two entries, so the arrival sums.
func AddVolumes(a, b Volume) Volume {
	out := Volume{
		SystemsByType: map[string]int{},
		Standards:     a.Standards + b.Standards,
		Drivers:       a.Drivers + b.Drivers,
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
