package api

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/notifier"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The capacity routes (#3281): the live view of the queues beside the
// model's forecast, and the pure what-if. Both read the deployment as a whole,
// so each takes the Platform health page's gate: platform:read, fleet-wide.

// WithCapacityDeployment sets the deployment the capacity model sizes: what
// the running server knows (its ingest slots, its database pool). Unset is
// capacity.DefaultDeployment with the pipeline's and the notifier's workers.
func WithCapacityDeployment(d capacity.Deployment) Option {
	return func(o *options) { o.capacityDeployment = &d }
}

// WithCapacityCosts replaces the unit-cost table the capacity routes and the
// admission check read, which is the table embedded in the binary otherwise.
// For a test that needs a calibrated table, and a build that ships a measured
// one of its own.
func WithCapacityCosts(c capacity.SizingCosts) Option {
	return func(o *options) { o.capacityCosts = &c }
}

// capacityDeployment is the deployment the model sizes: the server's own
// when it passed one, the stock install otherwise.
func capacityDeployment(set *capacity.Deployment) capacity.Deployment {
	if set != nil {
		return *set
	}
	d := capacity.DefaultDeployment()
	d.EvaluatorConcurrency = storage.PipelineWorkers
	d.OutboxWorkers = notifier.Workers
	return d
}

// withThisHost fills in what the model reads of this server's host and was
// not set: its memory, and its per-core speed against the bench's (none when
// the table carries no timing: the bench's times are read as they are, and
// the answer lists the speed as estimated). The speed is timed once here and
// again from time to time (see hostSpeed), since a server starts at its
// busiest and a busy host times slow. The tracker is nil when the speed is
// set or not read; time is the loop timer and now the clock.
func withThisHost(d capacity.Deployment, costs capacity.SizingCosts, timer func() float64, now func() time.Time) (capacity.Deployment, *hostSpeed) {
	h := thisHost()
	if d.RAMBytesByRole == nil && h.RAMBytes > 0 {
		d.RAMBytesByRole = map[string]int64{capacity.RoleServer: h.RAMBytes}
	}
	if d.Speed.Ratio != 0 || costs.SpeedLoopNanos <= 0 {
		return d, nil
	}
	hs := &hostSpeed{tracker: capacity.NewSpeedTracker(timer(), now()), bench: costs.SpeedLoopNanos, timer: timer, now: now}
	d.Speed = hs.speed()
	return d, hs
}

// hostSpeed is this host's per-core speed as the fastest timing seen. A read
// that finds a timing due starts one in the background, so no request waits
// on it and no goroutine outlives its one timing.
type hostSpeed struct {
	tracker *capacity.SpeedTracker
	bench   float64
	timer   func() float64
	now     func() time.Time
}

func (h *hostSpeed) speed() capacity.HostSpeed {
	return capacity.SpeedFromLoop(h.tracker.Best(), h.bench)
}

// current is the speed now, and starts a timing when one is due.
func (h *hostSpeed) current() capacity.HostSpeed {
	if h.tracker.TryStart(h.now()) {
		go func() { h.tracker.Observe(h.timer(), h.now()) }()
	}
	return h.speed()
}

// liveBacklogs are the servers' backlog depths as the model's queues: the
// calc pipeline's pending marks are the evaluation pipeline's, the outbox's
// queued rows the outbox's, summed over the servers.
func liveBacklogs(in *storage.CapacityInputs) []capacity.Backlog {
	by := map[capacity.Queue]*capacity.Backlog{}
	var order []capacity.Queue
	for _, d := range in.Backlogs {
		q := capacity.QueueEvaluation
		if d.Key == writerclass.OutboxQueuedDepth {
			q = capacity.QueueOutbox
		}
		b := by[q]
		if b == nil {
			b = &capacity.Backlog{Queue: q, Seconds: d.Seconds}
			by[q] = b
			order = append(order, q)
		}
		b.Then += d.Then
		b.Now += d.Now
		if d.Seconds > 0 && (b.Seconds == 0 || d.Seconds < b.Seconds) {
			b.Seconds = d.Seconds
		}
	}
	out := make([]capacity.Backlog, 0, len(order))
	for _, q := range order {
		out = append(out, *by[q])
	}
	return out
}

type capacityQueueBody struct {
	Queue               string   `json:"queue" doc:"The queue: ingest, evaluation (the rule evaluation pipeline's one worker as a whole, with one evaluation:<rule kind> row per kind after it), calc_tick (part of that worker, forecast only), sweep (its own loop beside that worker, forecast only), outbox, database_pool or server_cpu (forecast only)" example:"ingest"`
	ActualUtilization   *float64 `json:"actual_utilization,omitempty" doc:"The latest window's utilization, arrival times service time over workers, 1 meaning every worker busy; absent when the queue reported nothing"`
	ForecastUtilization *float64 `json:"forecast_utilization,omitempty" doc:"The model's utilization at the deployment's current volumes: 1 (100 percent) is the very limit of what the queue can keep up with (see basis); past it its backlog grows without end. Absent while the queue is not yet calibrated, and on a per-kind evaluation row, which the model prices as one queue"`
	Basis               string   `json:"basis,omitempty" enum:"serial,resource,estimated" doc:"What 100 percent is: serial (one worker that more cores do not help: the rule evaluation pipeline with its calc tick, and the sweep's own loop; 100 percent is the worker busy the whole of every second, from its items' measured wall time scaled by this host's per-core speed), resource (the server's CPU or the database's cores: 100 percent is all of it used, from the measured cost per item over what the host has) or estimated (not yet a clean unit: ingest's slot time includes its waits on the database). Absent with the forecast"`
	MaxPerSecond        *float64 `json:"max_per_second,omitempty" doc:"The arrival a second at 100 percent, in the queue's own unit (samples, evaluations, passes, database seconds or cores of work): the most it can keep up with. Absent with the forecast"`
	MaxMeasured         bool     `json:"max_measured" doc:"True when max_per_second is the most the evaluation bench saw the queue complete when it drove it flat out at this fleet's size, read on this host by its per-core speed; false when it comes from a unit cost"`
	Target              *float64 `json:"target,omitempty" doc:"The utilization the queue is sized to: the busiest the bench ran it while its p99 delay still met its deadline (target_measured), else a hand-picked fallback (50 percent for a pipeline queue, 70 for the others). Past it the queue keeps up but its work lands late. Absent with the forecast"`
	TargetMeasured      bool     `json:"target_measured" doc:"True when target was measured on the bench; false when it is the hand-picked fallback"`
	ScaleAt             *float64 `json:"scale_at,omitempty" doc:"The forecast at which the queue gets a scale action and a write that raises it warns: its measured target, or with none the fallback's threshold (60 percent for a pipeline queue, 80 for the others). Absent with the forecast"`
	FullAtSystems       *int     `json:"full_at_systems,omitempty" doc:"The systems at which the queue reaches 100 percent and cannot keep up; absent when it cannot be said, and -1 when the queue never gets there"`
	LateAtSystems       *int     `json:"late_at_systems,omitempty" doc:"The systems at which the queue reaches its target and its work starts to land late; absent when it cannot be said, and -1 when the queue never gets there"`
	FullAtLeast         bool     `json:"full_at_least" doc:"True when full_at_systems is the largest fleet the bench has measured, not where the queue reaches 100 percent: it keeps up at least that far, and nothing larger is claimed"`
	LateAtLeast         bool     `json:"late_at_least" doc:"True when late_at_systems is the largest fleet the bench has measured, not where the queue reaches its target: it is not late at least that far, and nothing larger is claimed"`
	LateCause           string   `json:"late_cause,omitempty" enum:"calc_tick,sweep,ingest" doc:"What made the bench's first late step late for this queue: calc_tick (a calc tick ran past its second), sweep (a sweep ran past its 5 seconds) or ingest (a landing started past its second); absent when no step fell late"`
	CountedIn           string   `json:"counted_in,omitempty" doc:"The queue whose measured maximum already holds this one's work (the calc tick, on the evaluation pipeline's one worker): this row is shown for its own figures and is read through that queue"`
	Headroom            *float64 `json:"headroom,omitempty" doc:"The room left before the queue's target, never below 0; absent with the forecast"`
	Bottleneck          bool     `json:"bottleneck" doc:"True on the queue nearest its target, the one that falls late first"`
	ScaleAction         string   `json:"scale_action" enum:"none,scale_out,scale_up" doc:"What the forecast says to do: none, scale_out (add workers or replicas) or scale_up (a bigger database host) once the forecast reaches scale_at"`
	Calibrated          bool     `json:"calibrated" doc:"False while the unit-cost table has no measured figure to forecast this queue from"`
	CalibrationFactor   *float64 `json:"calibration_factor,omitempty" doc:"The live service time over the calibrated one, computed on this read and never stored; absent while the queue is under the 10 percent utilization floor or has no calibrated cost"`
	BacklogGrowing      bool     `json:"backlog_growing" doc:"True when the queue's backlog grew across the latest five minutes of its depth readings: it is not keeping up now, over 100 percent on this machine whatever the forecast says. Read this first"`
	BacklogPerSecond    *float64 `json:"backlog_per_second,omitempty" doc:"How fast the backlog grew, items a second; present while backlog_growing"`
}

type capacityHostFactsBody struct {
	ServerCores    int     `json:"server_cores" doc:"The cores the server's CPU is read against"`
	ServerRAMBytes int64   `json:"server_ram_bytes" doc:"The server host's memory in bytes; 0 when unknown"`
	DatabaseCores  int     `json:"database_cores" doc:"The cores the database's time is read against"`
	SpeedRatio     float64 `json:"speed_ratio" doc:"How much slower one core of this host is than one of the bench's: 2 means each serial item takes twice the bench's time. 1 when it was not read"`
	SpeedFrom      string  `json:"speed_from,omitempty" doc:"Where the speed ratio came from; empty when it was not read, and the bench's times are used as they are (listed in estimated)"`
}

type capacityRoleBody struct {
	Role              string             `json:"role" enum:"server,database,outpost" doc:"The role sized"`
	Cores             int                `json:"cores" doc:"Cores to run the forecast load: an estimate, the CPU the unit costs say it takes over a hand-picked 70 percent, since no bench run measures the most work a core completes yet (listed in estimated); read it only when cores_state is calibrated"`
	CoresState        string             `json:"cores_state" enum:"calibrated,not_yet_calibrated,not_used" doc:"calibrated: a measured figure. not_yet_calibrated: a cost it leans on is not measured, so the number is not a size. not_used: the role never needs it"`
	RAMBytes          int64              `json:"ram_bytes" doc:"Memory in bytes: the role's base footprint plus the entities held; read it only when ram_state is calibrated"`
	RAMState          string             `json:"ram_state" enum:"calibrated,not_yet_calibrated,not_used" doc:"calibrated, not_yet_calibrated or not_used, as cores_state"`
	DiskBytes         int64              `json:"disk_bytes" doc:"Disk in bytes: the role's base footprint plus retained samples; read it only when disk_state is calibrated"`
	DiskState         string             `json:"disk_state" enum:"calibrated,not_yet_calibrated,not_used" doc:"calibrated, not_yet_calibrated or not_used, as cores_state"`
	DiskFullAfterDays *int               `json:"disk_full_after_days,omitempty" doc:"The days until every lane holds its full retention, when the disk reaches disk_bytes: the longest lane's retention. Absent for a role with no lanes"`
	DiskBytesPerDay   *int64             `json:"disk_bytes_per_day,omitempty" doc:"How many bytes the disk grows by a day at first, while every lane fills. Absent for a role with no lanes"`
	DiskLanes         []capacityLaneBody `json:"disk_lanes,omitempty" doc:"The disk lane by lane: the days each keeps and the bytes it holds once full"`
}

type capacityLaneBody struct {
	Lane        string `json:"lane" doc:"The retention lane: metric, property or trend" example:"metric"`
	Days        int    `json:"days" doc:"The days the lane keeps"`
	BytesPerDay int64  `json:"bytes_per_day" doc:"Bytes the lane grows by a day until it is full"`
	Bytes       int64  `json:"bytes" doc:"Bytes the lane holds once full"`
}

type capacityGapBody struct {
	Queue         string  `json:"queue" doc:"The queue more servers do not bring under its target" example:"evaluation"`
	Forecast      float64 `json:"forecast" doc:"Its forecast utilization"`
	WorkersNeeded int     `json:"workers_needed" doc:"The workers that would serve it at its target"`
	WorkersNow    int     `json:"workers_now" doc:"The workers it has"`
	Why           string  `json:"why" doc:"Why adding servers does not bring it under, in plain words"`
}

type capacityPlanBody struct {
	Servers               int               `json:"servers" doc:"Servers that carry the ingest under its target; at least 1"`
	ServerCores           int               `json:"server_cores" doc:"Cores each server needs: its share of the ingest plus the evaluation pipeline, which one server runs whole"`
	DatabaseCores         int               `json:"database_cores" doc:"The database host's cores: an estimate, its time a second over a hand-picked 70 percent; 0 while the database costs are not measured"`
	DatabasePoolPerServer int               `json:"database_pool_per_server" doc:"Connections each server's pool opens, so the servers together reach every database core"`
	Fits                  bool              `json:"fits" doc:"True when this deployment brings every calibrated queue under its target"`
	Gaps                  []capacityGapBody `json:"gaps" doc:"Queues adding servers does not bring under their target, each with the reason"`
}

type capacityCeilingBody struct {
	Bottleneck         string   `json:"bottleneck" doc:"The queue the ceiling is read at"`
	Withheld           bool     `json:"withheld" doc:"True when the bottleneck runs under the 10 percent utilization floor, where a live ceiling would be noise"`
	Message            string   `json:"message,omitempty" doc:"Why the ceiling is withheld"`
	RatePerSecond      *float64 `json:"rate_per_second,omitempty" doc:"The arrival rate that saturates the bottleneck, derived from its live utilization; absent when withheld"`
	ReferencePerSecond *float64 `json:"reference_per_second,omitempty" doc:"The calibrated reference rate, shown only while the live ceiling is withheld"`
	ReferenceLabel     string   `json:"reference_label,omitempty" doc:"Labels the reference figure as calibrated, not live"`
}

type capacityHostBody struct {
	Name           string `json:"name" doc:"The machine class the costs were measured on" example:"8 cores, 16 GiB, QEMU Virtual CPU version 2.5+"`
	Cores          int    `json:"cores" doc:"Its cores"`
	RAMBytes       int64  `json:"ram_bytes" doc:"Its memory in bytes"`
	SameAsThisHost bool   `json:"same_as_this_host" doc:"True when this server runs on the same class (the same cores and memory to the nearest GiB). False means the costs were measured on another machine and are read as they are: a cost per operation hardly moves with the core count"`
}

type capacityPipelinePhaseBody struct {
	Phase       string  `json:"phase" enum:"event_pass,calc_drain,system_pass,sweep" doc:"The part of the pipeline's work: event_pass (component event rules), calc_drain (calc rules), system_pass (system event rules) or sweep (held streaks, every 5 seconds, on its own loop beside the worker, so not a term of the formula)"`
	FixedMs     float64 `json:"fixed_ms" doc:"Worker milliseconds a second its passes cost whatever the fleet"`
	PerSystemMs float64 `json:"per_system_ms" doc:"Worker milliseconds a second it costs for each system"`
	FixedSplits bool    `json:"fixed_splits" doc:"True when its fixed cost divides between the workers; false when every worker pays it"`
}

type capacityPipelineBody struct {
	Formula         string                      `json:"formula" doc:"The formula the pipeline is sized by, in words: systems = (W x 1000 ms x u - F) / c"`
	Workers         int                         `json:"workers" doc:"W: the evaluation pipeline's workers; 0 when unknown"`
	Target          float64                     `json:"target" doc:"u: the share of each worker's second the pipeline is sized to"`
	TargetMeasured  bool                        `json:"target_measured" doc:"True when the target was measured on the bench; false when it is the hand-picked fallback"`
	Complete        bool                        `json:"complete" doc:"True when the bench has measured every part of the formula, and the evaluation queue is priced by it; false while it is priced by its measured maximum, missing naming what is not measured"`
	Missing         []string                    `json:"missing" doc:"The parts of the formula the bench has not measured: pipeline:<phase or rule kind>:<figure>, pipeline:transitions, pipeline:evaluations_by_kind, pipeline:workers or pipeline:evaluation_rate"`
	CostPerSystemMs *float64                    `json:"cost_per_system_ms,omitempty" doc:"c: worker milliseconds a second one system costs (its evaluations by rule kind, and more for each that opens or clears a mark), divided between the workers. Absent while the formula is not complete"`
	FixedMs         *float64                    `json:"fixed_ms,omitempty" doc:"F: worker milliseconds a second the passes cost whatever the fleet, at these workers: the part that does not divide counted once per worker, plus the part that does. Absent while the formula is not complete"`
	FixedNotSplitMs *float64                    `json:"fixed_not_split_ms,omitempty" doc:"The fixed cost every worker pays, of the phases in not_split. Absent while the formula is not complete"`
	FixedSplitMs    *float64                    `json:"fixed_split_ms,omitempty" doc:"The fixed cost the workers divide: the calc drain's and the platform's own rules'. Absent while the formula is not complete"`
	NotSplit        []string                    `json:"not_split" doc:"The phases whose fixed cost does not divide between workers: each reads its whole set on every worker"`
	Phases          []capacityPipelinePhaseBody `json:"phases" doc:"Each phase's part of c and F. Empty while the formula is not complete"`
	Systems         *int                        `json:"systems,omitempty" doc:"The systems the pipeline holds at the target, from the formula. Absent while the formula is not complete"`
	Utilization     *float64                    `json:"utilization,omitempty" doc:"Each worker's busy share at this fleet, from the formula. Absent while the formula is not complete"`
	TransitionsFrom string                      `json:"transitions_from,omitempty" enum:"bench,bench_share" doc:"Where the transitions came from: bench (counted on the bench's own fleet) or bench_share (a standard's evaluations times the bench's measured share of them that open or clear a mark)"`
}

// pipelineFormulaWords is the formula as the page and the docs write it.
const pipelineFormulaWords = "systems = (W x 1000 ms x u - F) / c"

func toPipelineBody(p capacity.PipelineFormula) capacityPipelineBody {
	b := capacityPipelineBody{Formula: pipelineFormulaWords, Workers: p.Workers, Target: p.Target, TargetMeasured: p.TargetMeasured,
		Complete: p.Complete, Missing: nonNil(p.Missing), NotSplit: nonNil(p.NotSplit), Phases: []capacityPipelinePhaseBody{},
		TransitionsFrom: p.TransitionsFrom}
	if !p.Complete {
		return b
	}
	b.CostPerSystemMs, b.FixedMs = floatPtr(p.CostPerSystemMs), floatPtr(p.FixedMs)
	b.FixedNotSplitMs, b.FixedSplitMs = floatPtr(p.FixedNotSplitMs), floatPtr(p.FixedSplitMs)
	b.Systems, b.Utilization = intPtr(p.Systems), floatPtr(p.Utilization)
	for _, ph := range p.Phases {
		b.Phases = append(b.Phases, capacityPipelinePhaseBody{Phase: ph.Phase, FixedMs: ph.FixedMs, PerSystemMs: ph.PerSystemMs, FixedSplits: ph.FixedSplits})
	}
	return b
}

type capacityBody struct {
	ReadAt                    time.Time             `json:"read_at" doc:"When the view was read"`
	CostHosts                 []capacityHostBody    `json:"cost_hosts" doc:"Each machine class the unit costs this answer read were measured on, and whether it is this server's class"`
	Queues                    []capacityQueueBody   `json:"queues" doc:"Every measured queue, with a per-kind evaluation row after evaluation"`
	NotMeasured               []string              `json:"not_measured" doc:"Queues the platform does not measure yet: the worklist pool and the outpost poll pools"`
	NotYetCalibrated          []string              `json:"not_yet_calibrated" doc:"Figures the unit-cost table has no measurement for; each is left out of the forecast, never counted as free"`
	FallingBehind             []string              `json:"falling_behind" doc:"Queues whose backlog is growing now: not keeping up on this machine, whatever the forecast says"`
	HostFacts                 capacityHostFactsBody `json:"host_facts" doc:"The facts about the hosts the forecast read: cores, memory and the per-core speed against the bench's host"`
	Estimated                 []string              `json:"estimated" doc:"Figures that still lean on an estimate, shown and marked: a queue priced by a figure that is not yet a clean unit (its name), a queue sized to a hand-picked fallback target (queue:target), and speed_ratio when this host's per-core speed was not read"`
	NotForecastYet            []string              `json:"not_forecast_yet" doc:"Driver tasks that have not been polled, whose samples per poll are unknown"`
	Bottleneck                string                `json:"bottleneck,omitempty" doc:"The queue that saturates first at the current volumes; absent when no queue is calibrated"`
	Roles                     []capacityRoleBody    `json:"roles" doc:"The cores, memory and disk each role needs at the current volumes"`
	EvaluationsPerSecond      float64               `json:"evaluations_per_second" doc:"The rule evaluations a second the forecast counts: what the evaluation pipeline runs once it skips the rules whose inputs did not change, not the samples that land"`
	EvaluationsPerSecondLabel string                `json:"evaluations_per_second_label" doc:"Where the evaluation rate came from: measured on this install (its pipeline's own evaluations, scaled to the tasks' cadence), the bench's rate per system (no rate of its own yet), or upper bound, every sample counted (no rate known at all)"`
	SystemsPerServer          *int                  `json:"systems_per_server,omitempty" doc:"How many systems one server holds before one of its queues reaches its target (each queue's target field) or its estimated CPU reaches 70 percent; absent when it cannot be said (no systems, no evaluation cost, or no measured evaluation rate)"`
	SystemsPerServerAtLeast   bool                  `json:"systems_per_server_at_least" doc:"True when systems_per_server is the largest fleet the bench has measured: one server holds at least that many, and no larger fleet is claimed"`
	MeasuredUpTo              *int                  `json:"measured_up_to,omitempty" doc:"The largest fleet, in systems, the evaluation bench has measured (a capacity step or a flat-out run); absent when the cost table records none"`
	BeyondMeasured            bool                  `json:"beyond_measured" doc:"True when the fleet this answer is for is larger than measured_up_to: its utilizations are extrapolated past anything the bench measured"`
	Ceiling                   capacityCeilingBody   `json:"ceiling" doc:"How much more load the bottleneck takes, from its live utilization"`
	Plan                      capacityPlanBody      `json:"plan" doc:"The deployment that brings every calibrated queue under its target (each queue's target field): the servers, each server's cores, the database's cores and each server's pool, and any queue adding servers cannot bring under, with why"`
	Basis                     string                `json:"basis" enum:"install,bench" doc:"The load per system the answer reads: install (this install's own) or bench (the evaluation bench's corporate fleet's). The live view is always install"`
	BasisLabel                string                `json:"basis_label" doc:"The basis in plain words"`
	SystemsPricedByStandard   int                   `json:"systems_priced_by_standard" doc:"Systems whose evaluations a second are estimated from their standard (the rules it binds and how often its products' values change), until this install measures its own rate"`
	SystemsPricedByRate       int                   `json:"systems_priced_by_rate" doc:"Systems that evaluate at a rate per system: this install's measured rate, or the bench's (a system with no standard, and every system once the install has measured its own rate)"`
	Pipeline                  capacityPipelineBody  `json:"pipeline" doc:"The evaluation pipeline's formula for this fleet, systems = (W x 1000 ms x u - F) / c: its cost per system, its fixed cost per pass, its workers, its target and which fixed cost does not divide between workers"`
}

type capacityOutput struct{ Body capacityBody }

func toCapacityBody(v capacity.View, hosts []capacity.CostHost, basis capacity.Basis, at time.Time) capacityBody {
	if basis == "" {
		basis = capacity.BasisInstall
	}
	b := capacityBody{
		Basis: string(basis), BasisLabel: basis.Label(), Plan: toPlanBody(v.Plan),
		ReadAt: at, CostHosts: []capacityHostBody{}, Queues: []capacityQueueBody{}, NotMeasured: []string{},
		NotYetCalibrated: nonNil(v.NotYetCalibrated), NotForecastYet: nonNil(v.NotForecastYet), Estimated: nonNil(v.Estimated),
		FallingBehind: []string{},
		HostFacts: capacityHostFactsBody{ServerCores: v.Host.ServerCores, ServerRAMBytes: v.Host.ServerRAMBytes, DatabaseCores: v.Host.DatabaseCores,
			SpeedRatio: v.Host.Speed.Ratio, SpeedFrom: v.Host.Speed.From},
		Bottleneck: string(v.Bottleneck), Roles: []capacityRoleBody{},
		EvaluationsPerSecond: v.EvaluationsPerSecond, EvaluationsPerSecondLabel: v.EvaluationsLabel,
		Pipeline: toPipelineBody(v.Pipeline),
	}
	if v.SystemsPerServer > 0 {
		n := v.SystemsPerServer
		b.SystemsPerServer = &n
		b.SystemsPerServerAtLeast = v.SystemsPerServerAtLeast
	}
	if v.MeasuredUpTo > 0 {
		b.MeasuredUpTo = intPtr(v.MeasuredUpTo)
	}
	b.BeyondMeasured = v.BeyondMeasured
	for _, h := range hosts {
		b.CostHosts = append(b.CostHosts, capacityHostBody{Name: h.Class.Name, Cores: h.Class.Cores, RAMBytes: h.Class.RAMBytes, SameAsThisHost: h.SameAsThisHost})
	}
	if b.HostFacts.SpeedRatio == 0 {
		b.HostFacts.SpeedRatio = 1
	}
	for _, q := range v.FallingBehind {
		b.FallingBehind = append(b.FallingBehind, string(q))
	}
	for _, q := range v.NotMeasured {
		b.NotMeasured = append(b.NotMeasured, string(q))
	}
	for _, q := range v.Queues {
		out := capacityQueueBody{Queue: string(q.Queue), Bottleneck: q.Bottleneck, ScaleAction: string(q.Action), Calibrated: q.Calibrated}
		if q.HasActual {
			out.ActualUtilization = floatPtr(q.Actual)
		}
		if q.Calibrated {
			out.ForecastUtilization, out.Headroom = floatPtr(q.Forecast), floatPtr(q.Headroom)
			out.Basis, out.MaxPerSecond, out.MaxMeasured = string(q.Basis), floatPtr(q.MaxPerSecond), q.MaxMeasured
			out.Target, out.TargetMeasured, out.ScaleAt = floatPtr(q.Target), q.TargetMeasured, floatPtr(q.ScaleAt)
			out.CountedIn = string(q.CountedIn)
			out.FullAtLeast, out.LateAtLeast, out.LateCause = q.FullAtLeast, q.LateAtLeast, q.LateCause
			if q.FullAtSystems != 0 {
				out.FullAtSystems = intPtr(q.FullAtSystems)
			}
			if q.LateAtSystems != 0 {
				out.LateAtSystems = intPtr(q.LateAtSystems)
			}
		}
		if q.HasFactor {
			out.CalibrationFactor = floatPtr(q.Factor)
		}
		if q.BacklogGrowing {
			out.BacklogGrowing, out.BacklogPerSecond = true, floatPtr(q.BacklogPerSecond)
		}
		b.Queues = append(b.Queues, out)
	}
	for _, r := range v.Roles {
		rb := capacityRoleBody{Role: r.Role, Cores: r.Cores, CoresState: string(r.CoresState), RAMBytes: r.RAMBytes, RAMState: string(r.RAMState), DiskBytes: r.DiskBytes, DiskState: string(r.DiskState)}
		if len(r.DiskLanes) > 0 {
			days, perDay := r.DiskFullAfterDays(), r.DiskBytesPerDay()
			rb.DiskFullAfterDays, rb.DiskBytesPerDay = &days, &perDay
			for _, l := range r.DiskLanes {
				rb.DiskLanes = append(rb.DiskLanes, capacityLaneBody{Lane: l.Lane, Days: l.Days, BytesPerDay: l.BytesPerDay, Bytes: l.Bytes})
			}
		}
		b.Roles = append(b.Roles, rb)
	}
	c := v.Ceiling
	b.Ceiling = capacityCeilingBody{Bottleneck: string(c.Bottleneck), Withheld: c.Withheld, Message: c.Message}
	if !c.Withheld {
		b.Ceiling.RatePerSecond = floatPtr(c.RatePerSecond)
	}
	if c.HasReference {
		b.Ceiling.ReferencePerSecond, b.Ceiling.ReferenceLabel = floatPtr(c.Reference), c.ReferenceLabel
	}
	return b
}

// floatPtr is v as an optional figure; a figure that is not finite (a
// forecast over a maximum of zero is +Inf) is left out, since JSON cannot
// carry it and the response would not encode.
func floatPtr(v float64) *float64 {
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return nil
	}
	return &v
}

func intPtr(v int) *int { return &v }

func toPlanBody(p capacity.Plan) capacityPlanBody {
	out := capacityPlanBody{Servers: p.Servers, ServerCores: p.ServerCores, DatabaseCores: p.DatabaseCores,
		DatabasePoolPerServer: p.DatabasePoolPerServer, Fits: p.Fits, Gaps: []capacityGapBody{}}
	for _, g := range p.Gaps {
		out.Gaps = append(out.Gaps, capacityGapBody{Queue: string(g.Queue), Forecast: g.Forecast,
			WorkersNeeded: g.WorkersNeeded, WorkersNow: g.WorkersNow, Why: g.Why})
	}
	return out
}

// liveReadings turns the servers' latest figures into the queues' readings
// (service time arrives in ms) and the driver tasks' polls into volumes: a
// task's polls a second is its configured cadence, and only for a task with
// none (or the long tail rolled up by transport) its window's count over the
// report window. A window's count misleads at startup: every task polls at
// once when the server starts, so a 5 minute task counted in a 60 s window
// reads five times its cadence.
func liveReadings(in *storage.CapacityInputs) ([]capacity.QueueReading, []capacity.PollVolume) {
	type key struct{ k, inst string }
	val := map[key]float64{}
	insts := map[string]bool{}
	for _, f := range in.Figures {
		val[key{f.Key, f.Instance}] = f.Value
	}
	window := float64(in.ReportSeconds)
	if window <= 0 {
		window = 60
	}
	var readings []capacity.QueueReading
	for _, f := range in.Figures {
		if f.Key == writerclass.QueueArrivalRate {
			insts[f.Instance] = true
		}
	}
	names := make([]string, 0, len(insts))
	for i := range insts {
		names = append(names, i)
	}
	sort.Strings(names)
	for _, i := range names {
		readings = append(readings, capacity.QueueReading{
			Queue:            capacity.Queue(i),
			ArrivalPerSecond: val[key{writerclass.QueueArrivalRate, i}],
			ServiceSeconds:   val[key{writerclass.QueueServiceTime, i}] / 1000,
			Workers:          int(math.Round(val[key{writerclass.QueueWorkers, i}])),
		})
	}
	var polls []capacity.PollVolume
	for _, f := range in.Figures {
		var driver string
		switch f.Key {
		case writerclass.TaskPollSamples:
		case writerclass.TaskTailPollSamples:
			driver = "transport"
		default:
			continue
		}
		count := writerclass.TaskPollCount
		if driver != "" {
			count = writerclass.TaskTailPollCount
		}
		n, ok := val[key{count, f.Instance}]
		if !ok {
			continue
		}
		rate := n / window
		pv := capacity.PollVolume{Driver: driver, Task: f.Instance, SamplesPerPoll: f.Value, State: capacity.PollObserved}
		if driver == "" {
			tc := in.TaskCollection[f.Instance]
			pv.Transport, pv.Collector = tc.Transport, tc.Collector
			if every := in.TaskEverySeconds[f.Instance]; every > 0 {
				rate, pv.EverySeconds = capacity.PollsAtCadence(1, every), every
			} else if rate > 0 {
				// No cadence on record: the task is one task, held at the
				// rate the window counted.
				pv.EverySeconds = 1 / rate
			}
		} else {
			// A rolled-up tail names a transport, not a task.
			pv.Transport = f.Instance
		}
		pv.PollsPerSecond = rate
		polls = append(polls, pv)
	}
	polls = append(polls, neverPolled(in, polls)...)
	sort.Slice(polls, func(i, j int) bool {
		return polls[i].Driver+"/"+polls[i].Task < polls[j].Driver+"/"+polls[j].Task
	})
	return readings, polls
}

// liveVolume is the install as it runs: its queues' readings and its volumes,
// with the evaluation rate its own pipeline measured (the evaluations it ran,
// scaled to the tasks' cadence) when it has one. The platform's own
// evaluations (eval-platform-evaluated-count, by kind) are taken out of the
// rate per system and kept as a fixed load: they do not grow with the fleet.
func liveVolume(in *storage.CapacityInputs) ([]capacity.QueueReading, capacity.Volume) {
	readings, polls := liveReadings(in)
	vol := capacity.Volume{SystemsByType: in.SystemsByType, Standards: in.Standards, Drivers: in.Drivers, Polls: polls}
	window := float64(in.ReportSeconds)
	if window <= 0 {
		window = 60
	}
	observed := 0.0
	var platform []capacity.QueueReading
	for _, f := range in.Figures {
		switch {
		case f.Key == writerclass.IngestSampleCount && f.Instance == "":
			observed = f.Value / window
		case f.Key == writerclass.EvalPlatformEvaluatedCount:
			platform = append(platform, capacity.QueueReading{Queue: capacity.Queue(f.Instance), ArrivalPerSecond: f.Value / window})
		}
	}
	forecast, _ := capacity.ForecastSamplesPerSecond(polls)
	if r, ok := capacity.MeasuredRates(readings, platform, systemTotal(in.SystemsByType), observed, forecast); ok {
		vol.Rates = r
	}
	return readings, vol
}

func systemTotal(by map[string]int) int {
	n := 0
	for _, c := range by {
		n += max(c, 0)
	}
	return n
}

type capacityPollInput struct {
	Transport      string  `json:"transport,omitempty" doc:"The transport the task runs on. It picks the task's measured CPU and memory; left out, the task is priced at the mean of the measured transports" example:"snmp"`
	EverySeconds   float64 `json:"every_seconds,omitempty" minimum:"0" doc:"The task's own cadence in seconds, which sets how many tasks the polls a second hold; left out, the 30 s production cadence" example:"300"`
	Collector      string  `json:"collector,omitempty" enum:"outpost,server" doc:"Which machine collects the task, and so carries its CPU and memory; left out, an outpost" example:"server"`
	Driver         string  `json:"driver" doc:"The driver the task belongs to" example:"snmp-switch"`
	Task           string  `json:"task" doc:"The driver task" example:"status"`
	SamplesPerPoll float64 `json:"samples_per_poll" minimum:"0" doc:"Samples one poll returns"`
	PollsPerSecond float64 `json:"polls_per_second" minimum:"0" doc:"Polls a second across every target of the task, 1 over the cadence times the targets"`
}

type capacityDeploymentInput struct {
	IngestSlots          *int           `json:"ingest_slots,omitempty" minimum:"1" doc:"Batches landed at once; default is the stock install's"`
	EvaluatorConcurrency *int           `json:"evaluator_concurrency,omitempty" minimum:"1" doc:"Goroutines serving the evaluation pipeline"`
	OutboxWorkers        *int           `json:"outbox_workers,omitempty" minimum:"1" doc:"Rows the notification drain delivers at once"`
	DatabasePoolMax      *int           `json:"database_pool_max,omitempty" minimum:"1" doc:"The most connections the database pool opens"`
	CoresByRole          map[string]int `json:"cores_by_role,omitempty" doc:"Cores per role (server, database, outpost)"`
	RetentionDaysByLane  map[string]int `json:"retention_days_by_lane,omitempty" doc:"Days kept per lane (metric, property, trend)"`
	CalcRulesPerSystem   *float64       `json:"calc_rules_per_system,omitempty" minimum:"0" doc:"Calc rules bound to each system"`
}

// capacityStandardLoadInput is one standard's estimated work per system, for
// a standard with no shipped estimate (an operator's own) or to replace one.
type capacityStandardLoadInput struct {
	Standard           string                  `json:"standard" doc:"The standard's name, as systems_by_standard names it" example:"lobby-display"`
	SamplesPerS        float64                 `json:"samples_per_s" minimum:"0" doc:"Samples one system's devices report a second"`
	ChangesPerS        float64                 `json:"changes_per_s" minimum:"0" doc:"Of those, the samples that carry a new value"`
	EventRuleEvalsPerS float64                 `json:"event_rule_evaluations_per_s" minimum:"0" doc:"Event rule evaluations a second the changes set off"`
	CalcEvalsPerS      float64                 `json:"calc_evaluations_per_s" minimum:"0" doc:"Calc rule evaluations a second the changes set off"`
	WindowEvalsPerS    float64                 `json:"window_evaluations_per_s" minimum:"0" doc:"Evaluations a second of rules that read a window or an age, which no change skips"`
	EventLinesPerS     float64                 `json:"event_lines_per_s" minimum:"0" doc:"Event lines a second one system's devices land"`
	EvaluationsByKind  *capacityKindRatesInput `json:"evaluations_by_kind,omitempty" doc:"The same evaluations (event rule, calc and window) by the rule kind that runs them, which the pipeline prices each at its own cost; left out, the pipeline's formula cannot price this standard by kind"`
}

// capacityKindRatesInput is evaluations a second by rule kind.
type capacityKindRatesInput struct {
	ComponentEvent float64 `json:"component_event" minimum:"0" doc:"Component event rule evaluations a second"`
	SystemEvent    float64 `json:"system_event" minimum:"0" doc:"System event rule evaluations a second"`
	ComponentCalc  float64 `json:"component_calc" minimum:"0" doc:"Component calc rule evaluations a second"`
	SystemCalc     float64 `json:"system_calc" minimum:"0" doc:"System calc rule evaluations a second"`
}

type capacitySizeInput struct {
	Body struct {
		SystemsByType     map[string]int              `json:"systems_by_type,omitempty" doc:"Systems to size for, by system type name"`
		Standards         int                         `json:"standards,omitempty" minimum:"0" doc:"Standards bound to each system; left out, the fleet's"`
		Drivers           int                         `json:"drivers,omitempty" minimum:"0" doc:"Drivers in use; left out, the fleet's"`
		Polls             []capacityPollInput         `json:"polls,omitempty" doc:"Driver tasks to size for, each with its samples per poll and polls a second; left out, the polls the fleet runs now, scaled to the systems asked for"`
		Deployment        *capacityDeploymentInput    `json:"deployment,omitempty" doc:"Overrides of the deployment the model sizes; a field left out keeps the running server's"`
		Basis             string                      `json:"basis,omitempty" enum:"install,bench" default:"install" doc:"The load per system to size at, for what the body leaves out: install (this install's own polls and evaluations a second per system, the default) or bench (the evaluation bench's corporate fleet's samples and evaluations a second per system)"`
		SystemsByStandard map[string]int              `json:"systems_by_standard,omitempty" doc:"Systems to size for, by standard: each standard's estimate per system (its evaluations, samples and event lines a second, from the products in its slots and the rules it binds) times its count, priced at the measured unit costs as any fleet is. A standard needs an estimate: one in the database, the lab's shipped ones, or one in standard_loads"`
		StandardLoads     []capacityStandardLoadInput `json:"standard_loads,omitempty" doc:"Your own estimate of a standard's work per system, for a standard with no shipped estimate; it replaces a shipped one of the same name"`
	}
}

func applyDeployment(d capacity.Deployment, o *capacityDeploymentInput) capacity.Deployment {
	if o == nil {
		return d
	}
	set := func(dst *int, v *int) {
		if v != nil {
			*dst = *v
		}
	}
	set(&d.IngestSlots, o.IngestSlots)
	set(&d.EvaluatorConcurrency, o.EvaluatorConcurrency)
	set(&d.OutboxWorkers, o.OutboxWorkers)
	set(&d.DatabasePoolMax, o.DatabasePoolMax)
	if o.CalcRulesPerSystem != nil {
		d.CalcRulesPerSystem = *o.CalcRulesPerSystem
	}
	merge := func(base, over map[string]int) map[string]int {
		out := map[string]int{}
		for k, v := range base {
			out[k] = v
		}
		for k, v := range over {
			out[k] = v
		}
		return out
	}
	d.CoresByRole = merge(d.CoresByRole, o.CoresByRole)
	d.RetentionDaysByLane = merge(d.RetentionDaysByLane, o.RetentionDaysByLane)
	return d
}

// standardLoads are the shipped estimates of the lab's standards
// (standardloads.json), which a sizing's mix of standards reads by name. A
// file that does not parse is a build bug the package's test catches; the
// route then knows no standard and refuses a mix naming one.
var standardLoads, _ = capacity.ParseStandardLoads(generated.StandardLoadsJSON)

// knownStandardLoads are the estimates of the standards a mix names: each
// standard the database holds, shaped from its facts (storage.StandardFacts,
// capacity.ShapeOf), and for a name it does not hold, the lab's shipped
// estimate. A name in neither is left for MixLoad to refuse.
func knownStandardLoads(ctx context.Context, gw storage.Gateway, mix map[string]int) ([]capacity.StandardLoad, error) {
	names := make([]string, 0, len(mix))
	for n := range mix {
		names = append(names, n)
	}
	sort.Strings(names)
	facts, err := gw.StandardFacts(ctx, names)
	if err != nil {
		return nil, err
	}
	var out []capacity.StandardLoad
	for _, n := range names {
		if f, ok := facts[n]; ok {
			out = append(out, capacity.LoadOfFacts(f))
			continue
		}
		for _, s := range standardLoads.Standards {
			if s.Name == n {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

// priceByStandard prices the live fleet's systems built to a standard by
// their standard's estimate (knownStandardLoads), until this install has
// measured its own evaluation rate (capacity.PricedByStandards); the rest
// evaluate at the bench's rate per system. It returns how many systems were
// priced each way: by their standard, and by a rate (the install's measured
// one, or the bench's).
func priceByStandard(ctx context.Context, gw storage.Gateway, vol *capacity.Volume, costs capacity.SizingCosts, in *storage.CapacityInputs) (byStandard, byRate int, err error) {
	total := in.SystemsWithoutStandard
	for _, n := range in.SystemsByStandard {
		total += n
	}
	if len(in.SystemsByStandard) == 0 || vol.Rates.From == capacity.EvaluationsMeasured {
		return 0, total, nil
	}
	known, err := knownStandardLoads(ctx, gw, in.SystemsByStandard)
	if err != nil {
		return 0, 0, err
	}
	mix := map[string]int{}
	for _, s := range known {
		mix[s.Name] = in.SystemsByStandard[s.Name]
	}
	load, n, err := capacity.MixLoad(mix, known, nil)
	if err != nil {
		return 0, 0, err
	}
	priced, ok := capacity.PricedByStandards(*vol, capacity.StandardMix{Systems: n, Load: load, Polls: capacity.MixPolls(mix, known, nil)}, costs)
	if !ok {
		return 0, total, nil
	}
	*vol = priced
	return n, total - n, nil
}

// registerCapacityRoutes wires the capacity view and the what-if.
func registerCapacityRoutes(api huma.API, a *authenticator, gw storage.Gateway, adm *admission, log *slog.Logger) {
	costs, costErr := adm.costs, adm.costErr
	hosts := capacity.CostHosts(costs, thisHost())
	fleetWide := func(ctx context.Context) error {
		if !a.scopeFor(ctx, "platform", "read").All {
			return huma.Error403Forbidden("forbidden")
		}
		return nil
	}
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-platform-capacity",
		Method:      http.MethodGet,
		Path:        "/platform/capacity",
		Summary:     "Read how much load Omniglass has and how much it can take",
		Description: "Returns, for each measured queue (ingest, evaluation with a row per rule kind, the calc tick, the outbox and the database pool, and the sweep, which is forecast only), its actual utilization from the latest window of the queue metrics, its forecast utilization from the deployment's current volumes and the unit-cost table (calibrated by the live service time on this read, never stored), its headroom, the scale action, and which queue is the bottleneck. The ceiling is derived from the bottleneck's live utilization and is withheld below the 10 percent floor, where the calibrated reference stands in, labelled. The worklist and outpost poll queues are listed as not measured; figures the unit-cost table has no measurement for are listed as not yet calibrated. The evaluations a second figure is what the pipeline runs: measured on this install, else, for a system built to a standard, its standard's estimate, and the bench's rate per system for the rest; the response counts the systems priced each way. The systems one server holds is given where the model can say it. The read is deployment-wide, so it needs a fleet-wide platform:read, as the Platform health page does. Gated by platform:read.",
	}, "platform", "read"), func(ctx context.Context, _ *struct{}) (*capacityOutput, error) {
		if err := fleetWide(ctx); err != nil {
			return nil, err
		}
		if costErr != nil {
			log.ErrorContext(ctx, "read capacity unit costs", "error", costErr)
			return nil, huma.Error500InternalServerError("read capacity")
		}
		in, err := gw.CapacityInputs(ctx)
		if err != nil {
			log.ErrorContext(ctx, "read capacity inputs", "error", err)
			return nil, huma.Error500InternalServerError("read capacity")
		}
		readings, vol := liveVolume(in)
		byStandard, byRate, err := priceByStandard(ctx, gw, &vol, costs, in)
		if err != nil {
			log.ErrorContext(ctx, "read capacity standards", "error", err)
			return nil, huma.Error500InternalServerError("read capacity")
		}
		view := capacity.BuildViewWith(readings, vol, costs, deploymentFor(adm.deployment(), in), liveBacklogs(in))
		body := toCapacityBody(view, hosts, capacity.BasisInstall, time.Now().UTC())
		body.SystemsPricedByStandard, body.SystemsPricedByRate = byStandard, byRate
		return &capacityOutput{Body: body}, nil
	})
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "size-platform-capacity",
		Method:      http.MethodPost,
		Path:        "/platform/capacity:size",
		Summary:     "Size a deployment for volumes you name",
		Description: "The what-if: runs the capacity model on the volumes in the body (systems by type, standards, drivers, and the driver tasks with their samples per poll and polls a second), over the running server's deployment or the overrides in the body, and returns the same shape as the live view without its actuals. A figure left out is the live fleet's: with no polls, the polls the fleet runs now, scaled to the systems asked for; with no standards, drivers or calc rules per system, the fleet's. With basis bench, the polls and evaluations left out are the evaluation bench's corporate fleet's per system instead, and the answer names its basis. A mix of standards (systems_by_standard, with standard_loads for your own figures) adds systems at each standard's estimate: a standard in the database is estimated from its slots' products, their drivers' polls and the rules it binds (every sample taken as a change, an upper bound), standard_loads overrides it, and a name the database does not hold takes the lab's shipped estimate; a standard with none is refused with 422. The estimate is their evaluations, samples and event lines a second, which the model prices at the bench's measured unit costs, as it prices any fleet. It reads the fleet and the standards a mix names, and writes nothing. Gated by platform:read, fleet-wide.",
	}, "platform", "read"), func(ctx context.Context, in *capacitySizeInput) (*capacityOutput, error) {
		if err := fleetWide(ctx); err != nil {
			return nil, err
		}
		if costErr != nil {
			log.ErrorContext(ctx, "read capacity unit costs", "error", costErr)
			return nil, huma.Error500InternalServerError("size capacity")
		}
		vol := capacity.Volume{SystemsByType: in.Body.SystemsByType, Standards: in.Body.Standards, Drivers: in.Body.Drivers}
		for _, p := range in.Body.Polls {
			vol.Polls = append(vol.Polls, capacity.PollVolume{Driver: p.Driver, Task: p.Task,
				SamplesPerPoll: p.SamplesPerPoll, PollsPerSecond: p.PollsPerSecond, State: capacity.PollObserved,
				Transport: p.Transport, EverySeconds: p.EverySeconds, Collector: p.Collector})
		}
		var mix capacity.StandardMix
		if len(in.Body.SystemsByStandard) > 0 {
			own := make([]capacity.StandardLoad, 0, len(in.Body.StandardLoads))
			for _, l := range in.Body.StandardLoads {
				load := capacity.SystemLoad{SamplesPerS: l.SamplesPerS, ChangesPerS: l.ChangesPerS,
					EventRuleEvalsPerS: l.EventRuleEvalsPerS, CalcEvalsPerS: l.CalcEvalsPerS, WindowEvalsPerS: l.WindowEvalsPerS, EventLinesPerS: l.EventLinesPerS}
				if k := l.EvaluationsByKind; k != nil {
					load.EvaluationsByKind = capacity.KindRates{ComponentEvent: k.ComponentEvent, SystemEvent: k.SystemEvent, ComponentCalc: k.ComponentCalc, SystemCalc: k.SystemCalc}
				}
				own = append(own, capacity.StandardLoad{Name: l.Standard, Load: load})
			}
			known, err := knownStandardLoads(ctx, gw, in.Body.SystemsByStandard)
			if err != nil {
				log.ErrorContext(ctx, "read capacity standards", "error", err)
				return nil, huma.Error500InternalServerError("size capacity")
			}
			load, n, err := capacity.MixLoad(in.Body.SystemsByStandard, known, own)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			mix = capacity.StandardMix{Systems: n, Load: load, Polls: capacity.MixPolls(in.Body.SystemsByStandard, known, own)}
		}
		basis := capacity.Basis(in.Body.Basis)
		if basis == "" {
			basis = capacity.BasisInstall
		}
		if basis == capacity.BasisBench {
			at, ok := capacity.AtBenchRate(vol, costs)
			if !ok {
				return nil, huma.Error422UnprocessableEntity("the unit-cost table has no bench rate per system to size at")
			}
			vol = at
		}
		base := adm.deployment()
		if sameAsNow(in) {
			// A figure left empty is the live fleet's, per system: read it.
			live, err := gw.CapacityInputs(ctx)
			if err != nil {
				log.ErrorContext(ctx, "read capacity inputs", "error", err)
				return nil, huma.Error500InternalServerError("size capacity")
			}
			_, fleet := liveVolume(live)
			if len(in.Body.SystemsByType) == 0 && mix.Systems > 0 {
				// A mix alone brings its own samples: the fleet's polls are
				// not scaled onto it.
				fleet.SystemsByType, fleet.Polls = nil, nil
			}
			vol = capacity.AtFleetMix(fleet, vol)
			base = deploymentFor(base, live)
		}
		// The standards' systems join on the model's one path: their
		// estimate is their evaluation rate, samples and event lines.
		byRate := systemTotal(vol.SystemsByType)
		vol = capacity.WithStandards(vol, in.Body.SystemsByStandard, mix, costs)
		d := applyDeployment(base, in.Body.Deployment)
		body := toCapacityBody(capacity.BuildView(nil, vol, costs, d), hosts, basis, time.Now().UTC())
		body.SystemsPricedByStandard, body.SystemsPricedByRate = mix.Systems, byRate
		return &capacityOutput{Body: body}, nil
	})
}

// thisHost is the machine this server runs on: its cores, and its memory from
// /proc/meminfo (0 where there is none, which matches no measured class).
func thisHost() capacity.HostClass {
	h := capacity.HostClass{Cores: runtime.NumCPU()}
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return h
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			if kb, err := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "kB")), 10, 64); err == nil {
				h.RAMBytes = kb << 10
			}
		}
	}
	return h
}

// sameAsNow is whether a what-if leaves a figure to the live fleet: no
// polls, no standards, no drivers, or no calc rules per system.
func sameAsNow(in *capacitySizeInput) bool {
	b := in.Body
	return len(b.Polls) == 0 || b.Standards == 0 || b.Drivers == 0 ||
		b.Deployment == nil || b.Deployment.CalcRulesPerSystem == nil
}

// neverPolled lists each enabled poll task with no figure as a never-polled
// volume, adding nothing to the forecast. A task is polled when its id is a
// named row of the window's costliest cut; once the long tail rolls rows up by
// transport (a tail figure exists) an absent id may sit in the tail, so none
// is claimed never polled then rather than guessing.
func neverPolled(in *storage.CapacityInputs, observed []capacity.PollVolume) []capacity.PollVolume {
	for _, f := range in.Figures {
		if f.Key == writerclass.TaskTailPollCount || f.Key == writerclass.TaskTailPollSamples {
			return nil
		}
	}
	seen := map[string]bool{}
	for _, p := range observed {
		seen[p.Task] = true
	}
	var out []capacity.PollVolume
	for _, id := range in.PollTasks {
		if !seen[id] {
			out = append(out, capacity.PollVolume{Task: id, State: capacity.PollNeverPolled})
		}
	}
	return out
}
