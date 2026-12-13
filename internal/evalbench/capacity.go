package evalbench

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// The capacity mode (#3353): step the fleet size on the wall clock, run the
// chosen candidates at each size until a size does not hold one tick, and report
// the largest that held and what gave out at the next.

// serverIngestEvery is the seconds between ingest's scheduled seconds.
const serverIngestEvery = 1

// defaultAbortLate is how far behind its schedule ingest may start before a
// capacity step's stream is cut short: a step that far behind has failed
// already and would only run on.
const defaultAbortLate = 30 * time.Second

// CapacityStep is one fleet size, or one value of a dial, one candidate ran
// at.
type CapacityStep struct {
	Systems int `json:"systems"`
	// Value is the dial's value at this step, on a run over a dial (#3391).
	Value float64 `json:"value,omitempty"`
	// Load is the step's load profile.
	Load   LoadProfile `json:"load_profile"`
	Units  int         `json:"units"`
	Series int         `json:"series"`
	// Held is true when neither queue's backlog grew past what holding
	// allows, every outcome came no later than its limit beyond its sustain
	// (Lateness), the stream was not cut short, and a scripted burst's
	// queue drained (stepVerdict, #3454). The ticks' p99s are reported,
	// not read by it.
	Held bool `json:"held"`
	// Verdict says "held", or what gave out and by how much.
	Verdict string `json:"verdict"`
	// Backlogs and Lateness are what the verdict read; DrainSeconds is the
	// wall time the ticks ran on after the stream for the outcomes, and
	// TickBusyShare and SweepBusyShare the share of the measured window
	// the pipeline's tick (its three phases) and the sweep were busy, on the
	// busiest replica: between 0 and 1. The seconds those passes ran on after
	// the window, in the drain, are TickBusyAfterS and SweepBusyAfterS, kept
	// out of the shares.
	Backlogs       []StepBacklog  `json:"backlogs,omitempty"`
	Lateness       []KindLateness `json:"lateness,omitempty"`
	Stages         *StageReport   `json:"stages,omitempty"`
	DrainSeconds   float64        `json:"drain_seconds"`
	TickBusyShare  float64        `json:"tick_busy_share"`
	SweepBusyShare float64        `json:"sweep_busy_share"`
	// TickBusyAfterS and SweepBusyAfterS: see above.
	TickBusyAfterS  float64 `json:"tick_busy_after_s"`
	SweepBusyAfterS float64 `json:"sweep_busy_after_s"`
	// HostIsolation is the host's CPU steal share and its 1-minute load at
	// the start and end of the measured window; left out where /proc is not
	// readable.
	HostIsolation
	// BusiestHeldTickShare is the busiest tick of the steps that held
	// before this one in the same run, 0 when none did: outcomes past their
	// limit fail the step only at a busier tick (lateFails).
	BusiestHeldTickShare float64 `json:"busiest_held_tick_share"`
	// Late marks a step where any kind's p99 lateness passed its reference
	// limit, and KeptUp one where neither backlog grew, the stream ran to
	// its end and a burst drained (markStep). A capacity run learns the
	// curve: it goes on past a late step and stops only at one that did not
	// keep up (stopsAt).
	Late   bool `json:"late"`
	KeptUp bool `json:"kept_up"`
	// WallSeconds is the measured window (the steady window, after the
	// warm-up), the seconds every rate and share of the step is over;
	// WarmupSeconds is the warm-up before it, which no figure covers.
	WallSeconds   float64 `json:"wall_seconds"`
	WarmupSeconds int     `json:"warmup_seconds"`
	SteadySeconds float64 `json:"steady_seconds"`
	CalcTickLag   Latency `json:"calc_tick_lag"`
	// SweepLag is the steady state's sweeps: a scripted burst's are left
	// out (Burst has them), so the p99 of a run's sixty-odd sweeps is not
	// the one sweep that met every sustained fault maturing at once.
	SweepLag Latency     `json:"sweep_lag"`
	Burst    *SweepBurst `json:"burst,omitempty"`
	// BurstOutcomes is the same burst as the outcomes saw it: the changes
	// it made and how long their outcomes took to land (#3391).
	BurstOutcomes  *BurstFigures `json:"burst_outcomes,omitempty"`
	IngestStartLag Latency       `json:"ingest_start_lag"`
	BehindMaxS     float64       `json:"behind_max_s"`
	SamplesPerS    float64       `json:"samples_per_s"`
	EvalsPerS      float64       `json:"evaluations_per_s"`
	// ChangesPerS, WindowEvalsPerS and EventLinesPerS are the step's rates of
	// the other kinds of work (#3391), the rates a dial's unit cost is the
	// slope against.
	ChangesPerS     float64 `json:"changes_per_s"`
	WindowEvalsPerS float64 `json:"window_evaluations_per_s"`
	EventLinesPerS  float64 `json:"event_lines_per_s,omitempty"`
	// PerSystem is the step's work a second per system (#3454), read beside
	// the standard's estimate on a standard run.
	PerSystem *SystemRates `json:"per_system,omitempty"`
	// PipelinePhases are the step's pipeline phases and sweep (#3391), the
	// figures the capacity model's pipeline formula is fitted from.
	PipelinePhases []PipelinePhase `json:"pipeline_phases,omitempty"`
	// Pool and DBWaits are the step's gateway pool and the database's sessions
	// over its measured window (dbwindow.go).
	Pool       *PoolFigures `json:"pool,omitempty"`
	DBWaits    *DBWaits     `json:"db_waits,omitempty"`
	Unresolved int          `json:"unresolved_outcomes"`
	// DBMsPerS is each phase's database time per second of the run: how many
	// connections' worth of Postgres each phase keeps busy.
	DBMsPerS map[string]float64 `json:"db_ms_per_s"`
	// EvaluatorMillicores and PostgresMillicores are the CPU of the evaluator
	// and of the server over the run; the server's is nil when its processes
	// are not visible to the bench.
	EvaluatorMillicores float64  `json:"evaluator_millicores"`
	PostgresMillicores  *float64 `json:"postgres_millicores,omitempty"`
	// EvaluatorHeapPeakBytes and EvaluatorHeapMeanBytes are the evaluator's
	// Go heap in use over the window; PostgresMem* the server container's
	// anonymous plus shared memory; NetSent* and NetReceived* the bytes the
	// evaluator's side sent to and received from the server, in all and a
	// second. The server's and the network's are nil on a DSN run. See
	// Resources.
	EvaluatorHeapPeakBytes float64  `json:"evaluator_heap_peak_bytes,omitempty"`
	EvaluatorHeapMeanBytes float64  `json:"evaluator_heap_mean_bytes,omitempty"`
	PostgresMemPeakBytes   *float64 `json:"postgres_mem_peak_bytes,omitempty"`
	PostgresMemMeanBytes   *float64 `json:"postgres_mem_mean_bytes,omitempty"`
	NetSentBytes           *float64 `json:"net_sent_bytes,omitempty"`
	NetReceivedBytes       *float64 `json:"net_received_bytes,omitempty"`
	NetSentBytesPerS       *float64 `json:"net_sent_bytes_per_s,omitempty"`
	NetReceivedBytesPerS   *float64 `json:"net_received_bytes_per_s,omitempty"`
	Aborted                string   `json:"aborted,omitempty"`
	// Queues are the step as each queue saw it: its arrival and its p99
	// delay against its deadline (see StepQueue).
	Queues []StepQueue `json:"queues,omitempty"`
	// Failed is the error that stopped the run at this size, when the step
	// could not be run at all (the fleet would not grow, the candidate
	// errored): the step carries no figures and did not hold.
	Failed string `json:"failed,omitempty"`
}

// Bottleneck is the first size, or dial value, that did not hold, and what
// gave out.
type Bottleneck struct {
	Systems int     `json:"systems"`
	Value   float64 `json:"value,omitempty"`
	// Phase is what gave out (stepVerdict): a queue whose backlog grew
	// (evaluation, ingest), a rule kind whose outcomes came late or never,
	// ingest for a stream cut short, or the outbox drain for a burst that
	// never drained.
	Phase string `json:"phase"`
	// LagRatio is how far past its limit: a backlog's growth over what
	// holding allows, a kind's p99 lateness over its limit; 0 when there is
	// no ratio to read.
	LagRatio float64 `json:"lag_ratio"`
	Reason   string  `json:"reason"`
	// PhaseDBMsPerS is the database time per second of the phase that
	// lagged, and TotalDBMsPerS every phase's together.
	PhaseDBMsPerS       float64            `json:"phase_db_ms_per_s"`
	TotalDBMsPerS       float64            `json:"total_db_ms_per_s"`
	DBMsPerS            map[string]float64 `json:"db_ms_per_s"`
	EvaluatorMillicores float64            `json:"evaluator_millicores"`
	PostgresMillicores  *float64           `json:"postgres_millicores,omitempty"`
}

// CapacityResult is one candidate's steps on one replica count.
type CapacityResult struct {
	Candidate string `json:"candidate"`
	Replicas  int    `json:"replicas"`
	// Dial is the dial a run over a dial stepped (#3391); empty for a run
	// over fleet sizes.
	Dial  string         `json:"dial,omitempty"`
	Steps []CapacityStep `json:"steps"`
	// StatementTexts is the whole text of each statement shape the steps'
	// pipeline phases report, by the hash they carry: kept once for the run.
	StatementTexts map[string]string `json:"statement_texts,omitempty"`
	// FallsLateAt is the first step marked late and CannotKeepUpAt the
	// first that did not keep up (markStep), 0 when none was: the two
	// marked points of the run's curve (#3454).
	FallsLateAt    int `json:"falls_late_at_systems,omitempty"`
	CannotKeepUpAt int `json:"cannot_keep_up_at_systems,omitempty"`
	// LargestHeld is the largest step that held, 0 when the first did not.
	LargestHeld int `json:"largest_held_systems"`
	// HeldValue is, over a dial, the value of the heaviest step that held;
	// nil when the first did not.
	HeldValue *float64 `json:"held_value,omitempty"`
	// Next is the step after the largest held that did not hold, nil when
	// every step held (the ceiling is above the steps given).
	Next *Bottleneck `json:"bottleneck,omitempty"`
}

// SweepBurst is the sweeps of a run's scripted burst (#3354): those started
// from the burst's start until its queue drained.
type SweepBurst struct {
	Sweeps     int     `json:"sweeps"`
	SweepMaxMs float64 `json:"sweep_max_ms"`
	// DrainS is the seconds from the burst's start until its queue was
	// empty, and Drained whether it was by the run's end (when not, DrainS
	// runs to the last sample and is a lower bound).
	DrainS  float64 `json:"drain_s"`
	Drained bool    `json:"drained"`
}

// timedPass is one pass of a phase: when it started and how long it took.
type timedPass struct {
	at   time.Time
	took time.Duration
}

// splitBurst splits a run's sweeps at its burst, which began at burst (zero:
// none) and whose queue b read: the sweeps started from then until the queue
// drained (the peak, then its drain; the run's end when it never did) are
// the burst's, the rest the steady state's.
func splitBurst(sweeps []timedPass, burst time.Time, b Backlog) ([]time.Duration, *SweepBurst) {
	var steady, in []time.Duration
	if burst.IsZero() {
		for _, s := range sweeps {
			steady = append(steady, s.took)
		}
		return steady, nil
	}
	sb := &SweepBurst{DrainS: round2(b.PeakAtS + b.DrainS), Drained: b.Drained}
	end := burst.Add(time.Duration(sb.DrainS * float64(time.Second)))
	for _, s := range sweeps {
		if !s.at.Before(burst) && (!b.Drained || s.at.Before(end)) {
			in = append(in, s.took)
			continue
		}
		steady = append(steady, s.took)
	}
	sb.Sweeps, sb.SweepMaxMs = len(in), Summarize(in).MaxMs
	return steady, sb
}

// phaseLag is one phase's p99 lag against its tick.
type phaseLag struct {
	phase  string
	p99    time.Duration
	budget time.Duration
}

func (p phaseLag) ratio() float64 { return float64(p.p99) / float64(p.budget) }

// lagsOf are c's phases' p99 lags against their ticks, the sweep's its
// steady state's when it had a burst.
func lagsOf(c Candidate, cfg Config) []phaseLag {
	ms := func(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }
	return []phaseLag{
		{PhaseCalc.String(), ms(c.CalcTickLag.P99Ms), time.Duration(cfg.CalcEvery) * time.Second},
		{PhaseSweep.String(), ms(steadySweepLag(c).P99Ms), time.Duration(cfg.SweepEvery) * time.Second},
		{PhaseIngest.String(), ms(c.IngestStartLag.P99Ms), serverIngestEvery * time.Second},
	}
}

// steadySweepLag is c's sweeps with its burst's left out, all of them when
// it had none.
func steadySweepLag(c Candidate) Latency {
	if c.SteadySweepLag != nil {
		return *c.SteadySweepLag
	}
	return c.SweepLag
}

// factsOf are what a step's verdict reads, from the step alone, so a
// report's steps can be held again from what they recorded (Recheck).
func factsOf(st CapacityStep) stepFacts {
	return stepFacts{backlogs: st.Backlogs, lateness: st.Lateness, aborted: st.Aborted, burst: st.Burst,
		tickBusy: st.TickBusyShare, heldBusy: st.BusiestHeldTickShare}
}

// stepOf is c, a candidate's run at systems systems, as a capacity step;
// heldBusy is the busiest tick of the steps that held before it in the run.
func stepOf(systems int, fleet *Fleet, c Candidate, cfg Config, heldBusy float64) CapacityStep {
	st := CapacityStep{Systems: systems, Load: cfg.Load, Units: len(fleet.Units), Series: len(fleet.Series), Verdict: "held",
		WallSeconds: c.WallSeconds, CalcTickLag: c.CalcTickLag, SweepLag: steadySweepLag(c), Burst: c.SweepBurst, IngestStartLag: c.IngestStartLag,
		BehindMaxS: c.BehindMaxS, SamplesPerS: c.SamplesPerS, EvalsPerS: c.EvalsPerS, Aborted: c.Aborted, DBMsPerS: map[string]float64{},
		ChangesPerS: c.ChangesPerS, WindowEvalsPerS: c.WindowEvalsPerS, EventLinesPerS: c.EventLinesPerS, BurstOutcomes: c.Burst, PerSystem: c.PerSystem,
		PipelinePhases: c.PipelinePhases, Pool: c.Pool, DBWaits: c.DBWaits, Backlogs: c.Backlogs, Lateness: c.Lateness, Stages: c.Stages, DrainSeconds: c.DrainSeconds}
	st.WarmupSeconds, st.SteadySeconds = cfg.WarmupSeconds, c.WallSeconds
	st.TickBusyShare, st.SweepBusyShare, st.TickBusyAfterS, st.SweepBusyAfterS = c.TickBusyShare, c.SweepBusyShare, c.TickBusyAfterS, c.SweepBusyAfterS
	st.HostIsolation = c.HostIsolation
	st.BusiestHeldTickShare = heldBusy
	f := factsOf(st)
	held, why := stepVerdict(f)
	st.Held = held
	markStep(&st)
	st.Queues = stepQueues(c, cfg, f)
	for _, o := range c.Outcome {
		st.Unresolved += o.Unresolved
	}
	secs := c.WallSeconds + c.DrainSeconds
	for _, p := range c.Phases {
		if secs > 0 {
			st.DBMsPerS[p.Phase] = round2(p.DBMs / secs)
		}
	}
	if r := c.Resources; r != nil {
		st.EvaluatorMillicores, st.PostgresMillicores = r.EvaluatorMillicores(), r.PostgresMillicores()
		st.EvaluatorHeapPeakBytes, st.EvaluatorHeapMeanBytes = r.EvaluatorHeapPeakBytes, r.EvaluatorHeapMeanBytes
		st.PostgresMemPeakBytes, st.PostgresMemMeanBytes = r.PostgresMemPeakBytes, r.PostgresMemMeanBytes
		st.NetSentBytes, st.NetReceivedBytes = r.NetSentBytes, r.NetReceivedBytes
		st.NetSentBytesPerS, st.NetReceivedBytesPerS = perSecond(r.NetSentBytes, r.Seconds), perSecond(r.NetReceivedBytes, r.Seconds)
	}
	if !held {
		st.Verdict = why.reason
	}
	return st
}

// bottleneckOf is what gave out at a step that did not hold (stepVerdict):
// ingest for a stream cut short, the outbox drain for a burst that never
// drained, else the queue whose backlog grew or the kind whose outcomes were
// late, furthest past its limit.
func bottleneckOf(st CapacityStep) *Bottleneck {
	_, why := stepVerdict(factsOf(st))
	var total float64
	for _, v := range st.DBMsPerS {
		total += v
	}
	return &Bottleneck{Systems: st.Systems, Value: st.Value, Phase: why.phase, LagRatio: why.ratio, Reason: st.Verdict,
		PhaseDBMsPerS: st.DBMsPerS[why.phase], TotalDBMsPerS: round2(total), DBMsPerS: st.DBMsPerS,
		EvaluatorMillicores: st.EvaluatorMillicores, PostgresMillicores: st.PostgresMillicores}
}

// markStep marks st late when any kind's p99 lateness passed its reference
// limit, and kept up when neither backlog grew, its stream ran to its end and
// a burst drained.
func markStep(st *CapacityStep) {
	st.Late = false
	for _, l := range st.Lateness {
		st.Late = st.Late || (l.LimitMs > 0 && l.Lateness.P99Ms > l.LimitMs)
	}
	st.KeptUp = st.Aborted == "" && (st.Burst == nil || st.Burst.Drained)
	for _, b := range st.Backlogs {
		st.KeptUp = st.KeptUp && !b.Grew
	}
}

// stopsAt is whether a capacity run stops after st: only when it did not keep
// up (a backlog grew, its stream was cut short or its burst never drained),
// never because its outcomes came late.
func stopsAt(st CapacityStep) bool { return st.Failed != "" || !st.KeptUp }

// busiestHeld is the busiest tick among steps that held, 0 when none did.
func busiestHeld(steps []CapacityStep) float64 {
	most := 0.0
	for _, st := range steps {
		if st.Held && st.Failed == "" {
			most = max(most, st.TickBusyShare)
		}
	}
	return most
}

// finishCapacity sets a result's largest held size (over a dial, the value
// of the heaviest step held) and its bottleneck from its steps.
func finishCapacity(res *CapacityResult) {
	for _, st := range res.Steps {
		if st.Failed != "" {
			continue
		}
		if st.Late && res.FallsLateAt == 0 {
			res.FallsLateAt = st.Systems
		}
		if !st.KeptUp && res.CannotKeepUpAt == 0 && len(st.Lateness) > 0 {
			res.CannotKeepUpAt = st.Systems
		}
		if st.Held {
			res.LargestHeld = max(res.LargestHeld, st.Systems)
			if res.Dial != "" && res.Next == nil {
				v := st.Value
				res.HeldValue = &v
			}
			continue
		}
		if res.Next == nil {
			res.Next = bottleneckOf(st)
		}
	}
}

// validSteps refuses steps that are not strictly increasing sizes of 0 or
// more: a first step of 0 is the idle baseline, the server and its platform
// rules with no fleet.
func validSteps(steps []int) error {
	if len(steps) == 0 {
		return fmt.Errorf("capacity: no steps")
	}
	for i, s := range steps {
		if s < 0 || (i > 0 && s <= steps[i-1]) {
			return fmt.Errorf("capacity: steps %v: want strictly increasing fleet sizes of 0 or more", steps)
		}
	}
	return nil
}

// fleetDBFor is the database holding the fleet of size systems of fleet's
// scenario, of one standard when it names one. The corporate scenario's
// keep the names they had before a run could name another.
func fleetDBFor(systems int, fleet fleetOf) string {
	name := fmt.Sprintf("evalbench_fleet_%d", systems)
	if fleet.Scenario != "" && fleet.Scenario != Scenario {
		name = fmt.Sprintf("evalbench_fleet_%s_%d", strings.ReplaceAll(fleet.Scenario, "-", "_"), systems)
	}
	if fleet.Standard == "" {
		return name
	}
	return name + "_" + strings.ReplaceAll(fleet.Standard, "-", "_")
}

// capacityLandingSlots is how many batches a capacity step lands at once on
// each replica (#3560): the count the run names (Config.LandingSlots, the
// -landing-slots flag), else the server's (capacity.DefaultDeployment().
// IngestSlots), so a step that falls behind on ingest fell behind where the
// server would, not on a slot the server does not have.
func capacityLandingSlots(cfg Config) int {
	if cfg.LandingSlots > 0 {
		return cfg.LandingSlots
	}
	return capacity.DefaultDeployment().IngestSlots
}

// capStep is one step of a capacity run: the fleet size and the profile it
// runs at, and the dial's value when the run steps a dial.
type capStep struct {
	systems int
	load    LoadProfile
	value   float64
}

// capacityPlan is a capacity run's steps: cfg.CapacitySteps' sizes at
// cfg.Load, or cfg.Systems at each of the dial's values, the other dials at
// cfg.Load's.
func capacityPlan(cfg Config) ([]capStep, error) {
	if cfg.CapacityDial == "" {
		if err := validSteps(cfg.CapacitySteps); err != nil {
			return nil, err
		}
		var out []capStep
		for _, n := range cfg.CapacitySteps {
			out = append(out, capStep{systems: n, load: cfg.Load})
		}
		return out, nil
	}
	if err := validDialSteps(cfg.CapacityDial, cfg.CapacityDialSteps); err != nil {
		return nil, err
	}
	var out []capStep
	for _, v := range cfg.CapacityDialSteps {
		p, err := cfg.Load.With(cfg.CapacityDial, v)
		if err != nil {
			return nil, err
		}
		out = append(out, capStep{systems: cfg.Systems, load: p, value: v})
	}
	return out, nil
}

// stepName is how the log and the report name a step.
func stepName(cfg Config, st capStep) string {
	if cfg.CapacityDial != "" {
		return fmt.Sprintf("%s %v at %d systems", cfg.CapacityDial, st.value, st.systems)
	}
	return fmt.Sprintf("%d systems", st.systems)
}

// runCapacity steps through the capacity plan (capacityPlan). Each size's
// fleet is the previous size's fleet copied and grown by the difference
// (prepare), never reseeded from zero, and a size already seeded by an
// earlier run is reused; a step whose profile seeds rows runs on a copy with
// them (withProfile). Every candidate that held the step before runs the
// next; a candidate that did not hold a step stops there (unless
// Config.pastLag).
func runCapacity(ctx context.Context, cfg Config, rep Report, db *database, admin *pgx.Conn, names []string) (Report, error) {
	plan, err := capacityPlan(cfg)
	if err != nil {
		return Report{}, err
	}
	if cfg.AbortLate <= 0 {
		cfg.AbortLate = defaultAbortLate
	}
	rep.Settings.CapacitySteps = cfg.CapacitySteps
	rep.Settings.CapacityDial, rep.Settings.CapacityDialSteps = cfg.CapacityDial, cfg.CapacityDialSteps
	cfg.ingestWorkers = capacityLandingSlots(cfg)
	rep.Settings.LandingSlots = cfg.ingestWorkers
	results := make([]*CapacityResult, len(names))
	active := make([]bool, len(names))
	for i, n := range names {
		results[i] = &CapacityResult{Candidate: n, Replicas: cfg.Replicas, Dial: cfg.CapacityDial}
		active[i] = true
	}
	// A step that cannot run ends the run, but not its report: the steps that
	// finished stay, the failed one carries its error, and the caller writes
	// the report before it exits non-zero.
	finish := func() Report {
		for _, r := range results {
			finishCapacity(r)
			rep.Capacity = append(rep.Capacity, *r)
		}
		return rep
	}
	fail := func(st capStep, only int, err error) (Report, error) {
		for i, r := range results {
			if (only >= 0 && i != only) || (only < 0 && !active[i]) {
				continue
			}
			r.Steps = append(r.Steps, CapacityStep{Systems: st.systems, Value: st.value, Load: st.load, Verdict: "failed", Failed: err.Error()})
		}
		rep.NotMeasured = append([]Omission{{fmt.Sprintf("The step at %s and every step after it", stepName(cfg, st)), "the run failed at this step: " + err.Error()}}, rep.NotMeasured...)
		return finish(), err
	}
	prev := ""
	for _, step := range plan {
		if !slices.Contains(active, true) {
			break
		}
		size := step.systems
		if fleetDBFor(size, cfg.fleet()) != prev {
			if _, prev, err = growFleet(ctx, cfg, &rep, db, admin, size, prev); err != nil {
				return fail(step, -1, err)
			}
		}
		fleetDB := prev
		stepCfg := cfg
		stepCfg.Systems = size
		stepCfg.Load, stepCfg.Stream = settle(step.load, cfg.Stream, cfg.WarmupSeconds, cfg.SimSeconds)
		stepCfg.probeBacklog = true
		stepDB, err := withProfile(ctx, stepCfg, admin, db, fleetDB)
		if err != nil {
			return fail(step, -1, err)
		}
		stepDSN, err := withDatabase(db.dsn, stepDB)
		if err != nil {
			return fail(step, -1, err)
		}
		if cfg.sustainCap > 0 {
			if err := capSustains(ctx, stepDSN, cfg.sustainCap); err != nil {
				return fail(step, -1, err)
			}
		}
		fleet, err := discoverFor(ctx, stepDSN, stepCfg)
		if err != nil {
			return fail(step, -1, err)
		}
		stepCfg.Stream.FaultHold = faultHold(fleet.LongestSustain, cfg.CalcEvery, cfg.SweepEvery, stepCfg.Stream.Cadence)
		stepCfg.DrainLimit = max(cfg.DrainLimit, 2*stepCfg.Stream.FaultHold)
		rep.Settings.Systems, rep.Settings.Stream, rep.Settings.DrainLimitS = size, stepCfg.Stream, stepCfg.DrainLimit
		rep.Settings.LongestSustainS = fleet.LongestSustain
		rep.Fleet.Units, rep.Fleet.Series, rep.Fleet.Devices = len(fleet.Units), len(fleet.Series), len(fleet.Devices)
		rep.Fleet.BoundOwners, rep.Fleet.Driven, rep.Fleet.Undriven = fleet.BoundOwners, fleet.Driven, fleet.Undriven
		for i, name := range names {
			if !active[i] {
				continue
			}
			runDB := "evalbench_run"
			if err := ensureDatabase(ctx, admin, runDB, stepDB); err != nil {
				return fail(step, -1, err)
			}
			runDSN, err := withDatabase(db.dsn, runDB)
			if err != nil {
				return fail(step, -1, err)
			}
			cfg.logf("capacity: candidate %s on %d replica(s) at %s for %d s", name, cfg.Replicas, stepName(cfg, step), stepCfg.SimSeconds)
			c, rtt, err := runCandidate(ctx, stepCfg, fleet, runDSN, name)
			if err != nil {
				return fail(step, i, fmt.Errorf("evalbench: candidate %s at %s: %w", name, stepName(cfg, step), err))
			}
			if rep.Host.CommitRoundTripMs == 0 {
				rep.Host.CommitRoundTripMs = rtt
			}
			st := stepOf(size, fleet, c, stepCfg, busiestHeld(results[i].Steps))
			st.Value = step.value
			cfg.logf("capacity: %s at %s: %s", name, stepName(cfg, step), st.Verdict)
			results[i].Steps = append(results[i].Steps, st)
			if len(c.StatementTexts) > 0 && results[i].StatementTexts == nil {
				results[i].StatementTexts = map[string]string{}
			}
			maps.Copy(results[i].StatementTexts, c.StatementTexts)
			active[i] = !stopsAt(st) || cfg.pastLag
		}
	}
	return finish(), nil
}

func orNone(s string) string {
	if s == "" {
		return "nothing"
	}
	return s
}

// databaseSystems is how many systems the database named holds, 0 when it
// does not exist or holds none.
func databaseSystems(ctx context.Context, admin *pgx.Conn, db *database, name string) (int, error) {
	var have bool
	if err := admin.QueryRow(ctx, `select exists (select 1 from pg_database where datname = $1)`, name).Scan(&have); err != nil {
		return 0, err
	}
	if !have {
		return 0, nil
	}
	dsn, err := withDatabase(db.dsn, name)
	if err != nil {
		return 0, err
	}
	n, err := countSystems(ctx, dsn)
	if err != nil {
		return 0, nil // seeded but never migrated: not a fleet
	}
	return n, nil
}

// growFleet readies the fleet of size systems: the database already seeded
// at that size, or the one before (prev) copied and grown by the difference
// (prepare), never reseeded from zero. It records the seed on rep.
func growFleet(ctx context.Context, cfg Config, rep *Report, db *database, admin *pgx.Conn, size int, prev string) (*Fleet, string, error) {
	fleetDB := fleetDBFor(size, cfg.fleet())
	have, err := databaseSystems(ctx, admin, db, fleetDB)
	if err != nil {
		return nil, "", err
	}
	if have == 0 {
		if err := ensureDatabase(ctx, admin, fleetDB, prev); err != nil {
			return nil, "", err
		}
	}
	fleetDSN, err := withDatabase(db.dsn, fleetDB)
	if err != nil {
		return nil, "", err
	}
	cfg.logf("fleet: %d %s systems in %s (grown from %s, standard %s)", size, cfg.Scenario, fleetDB, orNone(prev), orNone(cfg.Standard))
	if rep.Fleet.Seed, err = prepare(ctx, fleetDSN, size, cfg.fleet()); err != nil {
		return nil, "", err
	}
	if rep.Fleet.Seed.Systems != size {
		return nil, "", fmt.Errorf("evalbench: %s holds %d systems, not %d: drop it so the step grows from the one before", fleetDB, rep.Fleet.Seed.Systems, size)
	}
	cfg.logf("fleet: ready in %.1f s (reused %v)", rep.Fleet.Seed.Seconds, rep.Fleet.Seed.Reused)
	// A test's cap (Config.sustainCap) holds on every step's fleet, the
	// grown systems' rules included, as it does on a single run's.
	if cfg.sustainCap > 0 {
		if err := capSustains(ctx, fleetDSN, cfg.sustainCap); err != nil {
			return nil, "", err
		}
	}
	fleet, err := discoverAt(ctx, fleetDSN)
	if err != nil {
		return nil, "", err
	}
	return fleet, fleetDB, nil
}

// perSecond is v over seconds, nil when v was not read.
func perSecond(v *float64, seconds float64) *float64 {
	if v == nil || seconds <= 0 {
		return nil
	}
	r := round2(*v / seconds)
	return &r
}
