package api

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"sort"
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

type capacityQueueBody struct {
	Queue               string   `json:"queue" doc:"The queue: ingest, evaluation (with one evaluation:<rule kind> row per kind after it), calc_tick, outbox or database_pool" example:"ingest"`
	ActualUtilization   *float64 `json:"actual_utilization,omitempty" doc:"The latest window's utilization, arrival times service time over workers, 1 meaning every worker busy; absent when the queue reported nothing"`
	ForecastUtilization *float64 `json:"forecast_utilization,omitempty" doc:"The model's utilization at the deployment's current volumes; absent while the queue is not yet calibrated, and on a per-kind evaluation row, which the model prices as one queue"`
	Headroom            *float64 `json:"headroom,omitempty" doc:"One minus the forecast utilization, never below 0; absent with the forecast"`
	Bottleneck          bool     `json:"bottleneck" doc:"True on the queue with the highest forecast utilization, the one that saturates first"`
	ScaleAction         string   `json:"scale_action" enum:"none,scale_out,scale_up" doc:"What the forecast says to do: none, scale_out (add workers or replicas) or scale_up (a bigger database host) once the forecast reaches 80 percent"`
	Calibrated          bool     `json:"calibrated" doc:"False while the unit-cost table has no measured figure to forecast this queue from"`
	CalibrationFactor   *float64 `json:"calibration_factor,omitempty" doc:"The live service time over the calibrated one, computed on this read and never stored; absent while the queue is under the 10 percent utilization floor or has no calibrated cost"`
}

type capacityRoleBody struct {
	Role      string `json:"role" enum:"server,database,outpost" doc:"The role sized"`
	Cores     int    `json:"cores" doc:"Cores to run the forecast load at 70 percent utilization"`
	RAMBytes  int64  `json:"ram_bytes" doc:"Memory in bytes: the role's base footprint plus the entities held, when both are calibrated"`
	DiskBytes int64  `json:"disk_bytes" doc:"Disk in bytes: the role's base footprint plus retained samples, when both are calibrated"`
}

type capacityCeilingBody struct {
	Bottleneck         string   `json:"bottleneck" doc:"The queue the ceiling is read at"`
	Withheld           bool     `json:"withheld" doc:"True when the bottleneck runs under the 10 percent utilization floor, where a live ceiling would be noise"`
	Message            string   `json:"message,omitempty" doc:"Why the ceiling is withheld"`
	RatePerSecond      *float64 `json:"rate_per_second,omitempty" doc:"The arrival rate that saturates the bottleneck, derived from its live utilization; absent when withheld"`
	ReferencePerSecond *float64 `json:"reference_per_second,omitempty" doc:"The calibrated reference rate, shown only while the live ceiling is withheld"`
	ReferenceLabel     string   `json:"reference_label,omitempty" doc:"Labels the reference figure as calibrated, not live"`
}

type capacityBody struct {
	ReadAt                    time.Time           `json:"read_at" doc:"When the view was read"`
	Queues                    []capacityQueueBody `json:"queues" doc:"Every measured queue, with a per-kind evaluation row after evaluation"`
	NotMeasured               []string            `json:"not_measured" doc:"Queues the platform does not measure yet: the worklist pool and the outpost poll pools"`
	NotYetCalibrated          []string            `json:"not_yet_calibrated" doc:"Figures the unit-cost table has no measurement for; each is left out of the forecast, never counted as free"`
	NotForecastYet            []string            `json:"not_forecast_yet" doc:"Driver tasks that have not been polled, whose samples per poll are unknown"`
	Bottleneck                string              `json:"bottleneck,omitempty" doc:"The queue that saturates first at the current volumes; absent when no queue is calibrated"`
	Roles                     []capacityRoleBody  `json:"roles" doc:"The cores, memory and disk each role needs at the current volumes"`
	EvaluationsPerSecond      float64             `json:"evaluations_per_second" doc:"The evaluation rate at the bottleneck's saturation, 0 when there is no calibrated bottleneck"`
	EvaluationsPerSecondLabel string              `json:"evaluations_per_second_label" doc:"Reads upper bound: the figure assumes every sample is evaluated once and no rule is skipped"`
	Ceiling                   capacityCeilingBody `json:"ceiling" doc:"How much more load the bottleneck takes, from its live utilization"`
	SystemsPricedByStandard   int                 `json:"systems_priced_by_standard" doc:"Systems whose evaluation and database load is priced by their standard's estimated work and the unit cost of each kind of work"`
	SystemsPricedPerSample    int                 `json:"systems_priced_per_sample" doc:"Systems priced as before, by the samples their polls land: a system with no standard, and every system while a kind of work its standard makes has no unit cost yet"`
}

type capacityOutput struct{ Body capacityBody }

func toCapacityBody(v capacity.View, at time.Time) capacityBody {
	b := capacityBody{
		ReadAt: at, Queues: []capacityQueueBody{}, NotMeasured: []string{},
		NotYetCalibrated: nonNil(v.NotYetCalibrated), NotForecastYet: nonNil(v.NotForecastYet),
		Bottleneck: string(v.Bottleneck), Roles: []capacityRoleBody{},
		EvaluationsPerSecond: v.EvaluationsPerSecond, EvaluationsPerSecondLabel: v.EvaluationsLabel,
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
		}
		if q.HasFactor {
			out.CalibrationFactor = floatPtr(q.Factor)
		}
		b.Queues = append(b.Queues, out)
	}
	for _, r := range v.Roles {
		b.Roles = append(b.Roles, capacityRoleBody{Role: r.Role, Cores: r.Cores, RAMBytes: r.RAMBytes, DiskBytes: r.DiskBytes})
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

func floatPtr(v float64) *float64 { return &v }

// liveReadings turns the servers' latest figures into the queues' readings
// (service time arrives in ms) and the driver tasks' polls into volumes: a
// task's polls a second is its window's count over the report window.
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
		polls = append(polls, capacity.PollVolume{Driver: driver, Task: f.Instance, SamplesPerPoll: f.Value,
			PollsPerSecond: n / window, State: capacity.PollObserved})
	}
	polls = append(polls, neverPolled(in, polls)...)
	sort.Slice(polls, func(i, j int) bool {
		return polls[i].Driver+"/"+polls[i].Task < polls[j].Driver+"/"+polls[j].Task
	})
	return readings, polls
}

type capacityPollInput struct {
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
	Standard           string  `json:"standard" doc:"The standard's name, as systems_by_standard names it" example:"lobby-display"`
	DatapointsPerS     float64 `json:"datapoints_per_s" minimum:"0" doc:"Samples one system's devices report a second"`
	ChangesPerS        float64 `json:"changes_per_s" minimum:"0" doc:"Of those, the samples that carry a new value"`
	EventRuleEvalsPerS float64 `json:"event_rule_evaluations_per_s" minimum:"0" doc:"Event rule evaluations a second the changes set off"`
	CalcEvalsPerS      float64 `json:"calc_evaluations_per_s" minimum:"0" doc:"Calc rule evaluations a second the changes set off"`
	WindowEvalsPerS    float64 `json:"window_evaluations_per_s" minimum:"0" doc:"Evaluations a second of rules that read a window or an age, which no change skips"`
	EventLinesPerS     float64 `json:"event_lines_per_s" minimum:"0" doc:"Event lines a second one system's devices land"`
}

type capacitySizeInput struct {
	Body struct {
		SystemsByType     map[string]int              `json:"systems_by_type,omitempty" doc:"Systems to size for, by system type name"`
		SystemsByStandard map[string]int              `json:"systems_by_standard,omitempty" doc:"Systems to size for, by standard: each standard's work per system (its estimate, from the products in its slots and the rules it binds) times its count, priced by the unit cost of each kind of work. A standard needs an estimate: the lab's shipped ones, or one in standard_loads"`
		StandardLoads     []capacityStandardLoadInput `json:"standard_loads,omitempty" doc:"Your own estimate of a standard's work per system, for a standard with no shipped estimate; it replaces a shipped one of the same name"`
		Standards         int                         `json:"standards,omitempty" minimum:"0" doc:"Standards bound to each system"`
		Drivers           int                         `json:"drivers,omitempty" minimum:"0" doc:"Drivers in use"`
		Polls             []capacityPollInput         `json:"polls,omitempty" doc:"Driver tasks to size for, each with its samples per poll and polls a second"`
		Deployment        *capacityDeploymentInput    `json:"deployment,omitempty" doc:"Overrides of the deployment the model sizes; a field left out keeps the running server's"`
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
			out = append(out, capacity.LoadOf(capacity.ShapeOf(f)))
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

// priceByStandard sets the live volume's load from each system's standard:
// every standard's estimate (knownStandardLoads) times its systems, the
// systems with no standard (or with no estimate) left to be priced per
// sample by their share of the fleet. While a kind of work the load makes
// has no unit cost, nothing is priced by standard. It returns how many
// systems were priced each way.
func priceByStandard(ctx context.Context, gw storage.Gateway, vol *capacity.Volume, costs capacity.SizingCosts, in *storage.CapacityInputs) (byStandard, perSample int, err error) {
	total := in.SystemsWithoutStandard
	for _, n := range in.SystemsByStandard {
		total += n
	}
	if len(in.SystemsByStandard) == 0 {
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
	if _, _, miss := capacity.LoadCost(load, costs.Work); len(miss) > 0 || n == 0 {
		return 0, total, nil
	}
	vol.Load, vol.SampleShare = &load, float64(total-n)/float64(total)
	return n, total - n, nil
}

// registerCapacityRoutes wires the capacity view and the what-if.
func registerCapacityRoutes(api huma.API, a *authenticator, gw storage.Gateway, adm *admission, log *slog.Logger) {
	costs, costErr, dep := adm.costs, adm.costErr, adm.dep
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
		Description: "Returns, for each measured queue (ingest, evaluation with a row per rule kind, the calc tick, the outbox and the database pool), its actual utilization from the latest window of the queue metrics, its forecast utilization from the deployment's current volumes and the unit-cost table (calibrated by the live service time on this read, never stored), its headroom, the scale action, and which queue is the bottleneck. The ceiling is derived from the bottleneck's live utilization and is withheld below the 10 percent floor, where the calibrated reference stands in, labelled. The worklist and outpost poll queues are listed as not measured; figures the unit-cost table has no measurement for are listed as not yet calibrated. The evaluations a second figure is an upper bound. Systems built to a standard are priced by their standard's estimated work (its slots' products, their drivers' polls and the rules it binds) and the unit cost of each kind of work, once every kind it makes has one; the rest are priced by the samples their polls land; the response counts the systems priced each way. The read is deployment-wide, so it needs a fleet-wide platform:read, as the Platform health page does. Gated by platform:read.",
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
		readings, polls := liveReadings(in)
		vol := capacity.Volume{SystemsByType: in.SystemsByType, Standards: in.Standards, Drivers: in.Drivers, Polls: polls}
		byStandard, perSample, err := priceByStandard(ctx, gw, &vol, costs, in)
		if err != nil {
			log.ErrorContext(ctx, "read capacity standards", "error", err)
			return nil, huma.Error500InternalServerError("read capacity")
		}
		body := toCapacityBody(capacity.BuildView(readings, vol, costs, deploymentFor(dep, in)), time.Now().UTC())
		body.SystemsPricedByStandard, body.SystemsPricedPerSample = byStandard, perSample
		return &capacityOutput{Body: body}, nil
	})
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "size-platform-capacity",
		Method:      http.MethodPost,
		Path:        "/platform/capacity:size",
		Summary:     "Size a deployment for volumes you name",
		Description: "The what-if: runs the capacity model on the volumes in the body (systems by type, standards, drivers, and the driver tasks with their samples per poll and polls a second), over the running server's deployment or the overrides in the body, and returns the same shape as the live view without its actuals. A mix of standards (systems_by_standard, with standard_loads for a standard of your own) sizes from each standard's estimated work per system and the unit cost of each kind of work: a standard in the database is estimated from its slots' products, their drivers' polls and the rules it binds (every sample taken as a change, an upper bound), standard_loads overrides it, and a name the database does not hold takes the lab's shipped estimate; a standard with none is refused with 422. It reads nothing from the database but the standards a mix names, and writes nothing. Gated by platform:read, fleet-wide.",
	}, "platform", "read"), func(ctx context.Context, in *capacitySizeInput) (*capacityOutput, error) {
		if err := fleetWide(ctx); err != nil {
			return nil, err
		}
		if costErr != nil {
			log.ErrorContext(ctx, "read capacity unit costs", "error", costErr)
			return nil, huma.Error500InternalServerError("size capacity")
		}
		vol := capacity.Volume{SystemsByType: in.Body.SystemsByType, Standards: in.Body.Standards, Drivers: in.Body.Drivers}
		byStandard, perSample := 0, 0
		for _, n := range in.Body.SystemsByType {
			perSample += max(n, 0)
		}
		if len(in.Body.SystemsByStandard) > 0 {
			own := make([]capacity.StandardLoad, 0, len(in.Body.StandardLoads))
			for _, l := range in.Body.StandardLoads {
				own = append(own, capacity.StandardLoad{Name: l.Standard, Load: capacity.SystemLoad{DatapointsPerS: l.DatapointsPerS, ChangesPerS: l.ChangesPerS,
					EventRuleEvalsPerS: l.EventRuleEvalsPerS, CalcEvalsPerS: l.CalcEvalsPerS, WindowEvalsPerS: l.WindowEvalsPerS, EventLinesPerS: l.EventLinesPerS}})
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
			// The polls in the body are volume beside the mix, priced per sample.
			vol.Load, vol.SampleShare, byStandard = &load, 1, n
		}
		for _, p := range in.Body.Polls {
			vol.Polls = append(vol.Polls, capacity.PollVolume{Driver: p.Driver, Task: p.Task,
				SamplesPerPoll: p.SamplesPerPoll, PollsPerSecond: p.PollsPerSecond, State: capacity.PollObserved})
		}
		d := applyDeployment(dep, in.Body.Deployment)
		body := toCapacityBody(capacity.BuildView(nil, vol, costs, d), time.Now().UTC())
		body.SystemsPricedByStandard, body.SystemsPricedPerSample = byStandard, perSample
		return &capacityOutput{Body: body}, nil
	})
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
