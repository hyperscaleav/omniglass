package api

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"reflect"
	"sort"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
	"github.com/hyperscaleav/omniglass/sim/simfleet"
)

// Admission (#3281, S7): the writes that add load (create a system, bind a
// standard to one, attach a driver) are checked against the capacity model
// before they run. Past a queue's scale point (its measured target, or with none the
// fallback threshold, 80 percent, 60 for a pipeline queue) the write proceeds and
// its response carries capacity_warnings; only a configured plan limit
// (capacity.plan_limit) refuses, with a typed 409. The check is a read made
// after the route's permission gate and before the write; it never blocks on
// its own failure (a capacity read that fails admits the write and logs), and
// a queue the unit-cost table does not yet price neither warns nor refuses.
//
// Scope comes first (#3433): a route runs its write as a dry run before the
// check (admitted), so a write the caller may not make is refused for that,
// through the same Gateway path the write takes, before any capacity figure is
// read. And the figures are the whole install's, so only a caller who may read
// the platform across the install (a fleet-wide platform:read, the gate of GET
// /platform/capacity) is shown them: anyone else gets a warning that names the
// queue alone and a refusal that says the deployment is at its plan limit.

// capacityWarningBody is one queue a write loads past the forecast threshold.
type capacityWarningBody struct {
	Queue             string   `json:"queue" doc:"The queue the write loads: ingest, evaluation, calc_tick, outbox or database_pool" example:"calc_tick"`
	UtilizationBefore *float64 `json:"utilization_before,omitempty" doc:"The queue's forecast utilization before this write, 1 meaning every worker busy. Left out unless the caller holds a fleet-wide platform:read, since it is a figure about the whole install"`
	UtilizationAfter  *float64 `json:"utilization_after,omitempty" doc:"The queue's forecast utilization with this write, at or past its scale threshold (scale_at on GET /platform/capacity). Left out unless the caller holds a fleet-wide platform:read"`
	LowerBound        bool     `json:"lower_bound,omitempty" doc:"True when part of the write's load is counted at what a driver's spec declares because no poll of that driver has run yet to show how many rows its table returns: the utilization is at least this. Left out with the utilization"`
}

// planLimitProblemType is the RFC 9457 type a plan-limit refusal carries.
const planLimitProblemType = "https://docs.omniglass.hyperscaleav.com/problems/plan-limit-exceeded"

// PlanLimitRefusal is the 409 a write answers with when it would exceed the
// configured plan limit (capacity.plan_limit): the problem detail every
// refusal carries, plus which limit and what the write would bring it to.
type PlanLimitRefusal struct {
	huma.ErrorModel
	Limit     string   `json:"limit" enum:"max_utilization,max_systems" doc:"Which part of the plan limit the write exceeds"`
	Queue     string   `json:"queue,omitempty" doc:"For max_utilization, the queue the write would push past its ceiling"`
	Ceiling   *float64 `json:"ceiling,omitempty" doc:"The configured ceiling: a utilization for max_utilization, a count of systems for max_systems. Left out unless the caller holds a fleet-wide platform:read"`
	Projected *float64 `json:"projected,omitempty" doc:"What the write would bring it to. Left out unless the caller holds a fleet-wide platform:read, since it is a figure about the whole install"`
}

// admissionAccessNote is the part of every admitted route's description that
// says whose figures a caller sees and what answers first (#3433).
const admissionAccessNote = " The write's own checks, your scope among them, answer before admission does: a write you may not make is refused for that, never for the plan limit. The utilizations in capacity_warnings, and the ceiling and projected figures of a plan-limit refusal, are about the whole install, so they are given only to a caller with a fleet-wide platform:read; anyone else gets each queue named alone and a refusal that says the deployment is at its plan limit."

// withPlanLimitRefusal declares an operation's 409 as a PlanLimitRefusal in
// the spec (a superset of the error model every other 409 carries), so the
// generated client types the limit, and adds admissionAccessNote to its
// description.
func withPlanLimitRefusal(api huma.API, op huma.Operation) huma.Operation {
	op.Description += admissionAccessNote
	reg := api.OpenAPI().Components.Schemas
	errSchema := reg.Schema(reflect.TypeOf(huma.ErrorModel{}), true, "ErrorModel")
	refusal := reg.Schema(reflect.TypeOf(PlanLimitRefusal{}), true, "PlanLimitRefusal")
	if op.Responses == nil {
		op.Responses = map[string]*huma.Response{}
	}
	op.Responses["409"] = &huma.Response{
		Description: "Refused: the write conflicts with the name or state it names, or, with a PlanLimitRefusal body, it would exceed the install's configured plan limit (capacity.plan_limit).",
		Content:     map[string]*huma.MediaType{"application/problem+json": {Schema: refusal}},
	}
	op.Responses["default"] = &huma.Response{
		Description: "Error",
		Content:     map[string]*huma.MediaType{"application/problem+json": {Schema: errSchema}},
	}
	return op
}

// planLimitRefusal is the 409 for r. With figures it carries the ceiling and
// what the write would bring the install to; without, it says only that the
// deployment is at its plan limit, and which part of it.
func planLimitRefusal(r capacity.Refusal, figures bool) error {
	out := &PlanLimitRefusal{Limit: string(r.Reason), Queue: string(r.Queue)}
	var detail string
	switch {
	case !figures:
		detail = "this write would take the deployment past its plan limit (capacity.plan_limit), so it was not made; an administrator can tell you more"
	case r.Reason == capacity.RefusedSystems:
		detail = fmt.Sprintf("this write would bring the install to %d systems, past the plan limit of %d (capacity.plan_limit max_systems)", int(r.Projected), int(r.Limit))
	default:
		detail = fmt.Sprintf("this write would push the %s queue to a forecast utilization of %.2f, past the plan limit of %.2f (capacity.plan_limit max_utilization)", r.Queue, r.Projected, r.Limit)
	}
	if figures {
		out.Ceiling, out.Projected = floatPtr(r.Limit), floatPtr(r.Projected)
	}
	out.ErrorModel = huma.ErrorModel{Type: planLimitProblemType, Title: "Plan limit exceeded", Status: http.StatusConflict, Detail: detail}
	return out
}

// admission is the check the load-adding writes share. A nil admission checks
// nothing.
type admission struct {
	gw      storage.Gateway
	costs   capacity.SizingCosts
	costErr error
	dep     capacity.Deployment
	speed   *hostSpeed // this host's speed, retimed over time; nil when set or not read
	log     *slog.Logger
	// figures reports whether the caller may see the install-wide figures a
	// warning or a refusal carries. nil shows none.
	figures func(context.Context) bool
}

// active reports whether the admission checks anything.
func (m *admission) active() bool { return m != nil && m.costErr == nil }

// showsFigures reports whether the caller of ctx is shown the install's figures.
func (m *admission) showsFigures(ctx context.Context) bool {
	return m.figures != nil && m.figures(ctx)
}

// admitted runs a load-adding write behind its admission check (#3433). The
// write runs first as a dry run (storage.WithDryRun): every step the real
// write takes, its scope checks included, then rolled back. So a write the
// caller may not make is refused for that, by the very Gateway path the write
// takes, before any capacity figure is read. Then the check, then the write.
// Under a ctx that is already a dry run (a batch's validate_only) the write
// runs once and the check after it. write returns its error mapped as its
// route maps it; with no active admission it runs once and check never does.
func admitted[T any](ctx context.Context, m *admission, write func(context.Context) (T, error), check func(context.Context) ([]capacityWarningBody, error)) (T, []capacityWarningBody, error) {
	var zero T
	if !m.active() {
		v, err := write(ctx)
		return v, nil, err
	}
	if storage.IsDryRun(ctx) {
		v, err := write(ctx)
		if err != nil {
			return zero, nil, err
		}
		warnings, err := check(ctx)
		if err != nil {
			return zero, nil, err
		}
		return v, warnings, nil
	}
	if _, err := write(storage.WithDryRun(ctx)); err != nil {
		return zero, nil, err
	}
	warnings, err := check(ctx)
	if err != nil {
		return zero, nil, err
	}
	v, err := write(ctx)
	if err != nil {
		return zero, nil, err
	}
	return v, warnings, nil
}

// admittedSystems is admitted for a write that adds systems (#3434). The plan
// limit counts the install's systems before the write inserts one, so two
// creates at once would both count room for one more. It holds the system
// count lock across the check and the write, so each create counts the
// systems the one before it made. A dry run adds nothing and a write with no
// active admission checks nothing, so neither takes the lock.
func admittedSystems[T any](ctx context.Context, m *admission, write func(context.Context) (T, error), check func(context.Context) ([]capacityWarningBody, error)) (T, []capacityWarningBody, error) {
	if !m.active() || storage.IsDryRun(ctx) {
		return admitted(ctx, m, write, check)
	}
	var (
		v        T
		warnings []capacityWarningBody
		err      error
	)
	if lockErr := m.gw.WithSystemCountLock(ctx, func() error {
		v, warnings, err = admitted(ctx, m, write, check)
		return nil
	}); lockErr != nil {
		var zero T
		return zero, nil, lockErr
	}
	return v, warnings, err
}

// deployment is the deployment the model sizes, with this host's speed as
// the fastest timing so far.
func (m *admission) deployment() capacity.Deployment {
	d := m.dep
	if m.speed != nil {
		d.Speed = m.speed.current()
	}
	return d
}

// capacityCostsOf is the cost table the routes read: the one a build set, else
// the table embedded in the binary, read by this binary's stamped evaluator
// hash (#3620), so its evaluation range is shown only when the table's phase
// model was measured on the code this binary was built from.
func capacityCostsOf(set *capacity.SizingCosts) (capacity.SizingCosts, error) {
	if set != nil {
		return *set, nil
	}
	f, err := capacity.ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		return capacity.SizingCosts{}, err
	}
	c := capacity.SizingFromFile(f)
	c.BuildEvaluatorHash = capacity.BuildEvaluatorHash()
	return c, nil
}

// check admits a write that adds delta: the queues it loads past the
// threshold come back as warnings, and a configured plan limit it exceeds as
// a PlanLimitRefusal. A delta that adds nothing is not read for.
func (m *admission) check(ctx context.Context, delta capacity.Volume) ([]capacityWarningBody, error) {
	if empty(delta) {
		return nil, nil
	}
	return m.checkWith(ctx, func(*storage.CapacityInputs) capacity.Volume { return delta })
}

func empty(v capacity.Volume) bool {
	return len(v.SystemsByType) == 0 && len(v.Polls) == 0 && v.CalcRules == 0
}

// checkWith is check for a delta that needs the install's own figures (what
// a driver's tasks have been seen to return) to be worked out.
func (m *admission) checkWith(ctx context.Context, build func(*storage.CapacityInputs) capacity.Volume) ([]capacityWarningBody, error) {
	if m == nil || m.costErr != nil {
		return nil, nil
	}
	in, err := m.gw.CapacityInputs(ctx)
	if err != nil {
		m.log.WarnContext(ctx, "admission skipped: read capacity inputs", "error", err)
		return nil, nil
	}
	delta := build(in)
	if empty(delta) {
		return nil, nil
	}
	var limit capacity.PlanLimit
	if cs, err := m.gw.CapacitySettings(ctx); err != nil {
		m.log.WarnContext(ctx, "admission read no plan limit", "error", err)
	} else {
		limit = planLimitOf(cs.PlanLimit)
	}
	readings, vol := liveVolume(in)
	adm := capacity.Admit(vol, delta, m.costs, deploymentFor(m.deployment(), in), capacity.Calibrations(readings, m.costs), limit)
	figures := m.showsFigures(ctx)
	if adm.Refusal != nil {
		return nil, planLimitRefusal(*adm.Refusal, figures)
	}
	return warningsOf(adm, figures), nil
}

// warningsOf is the capacity_warnings an admission answers with: each queue,
// with its figures only when figures is set. A queue the write would take past
// anything it can complete forecasts +Inf, which JSON cannot carry: it reads
// as the largest finite figure instead.
func warningsOf(adm capacity.Admission, figures bool) []capacityWarningBody {
	var out []capacityWarningBody
	for _, w := range adm.Warnings {
		b := capacityWarningBody{Queue: string(w.Queue)}
		if figures {
			b.UtilizationBefore, b.UtilizationAfter, b.LowerBound = floatPtr(jsonSafe(w.Before)), floatPtr(jsonSafe(w.After)), adm.LowerBound
		}
		out = append(out, b)
	}
	return out
}

// jsonSafe is v with +Inf read as the largest float and NaN or -Inf as 0.
func jsonSafe(v float64) float64 {
	switch {
	case math.IsInf(v, 1):
		return math.MaxFloat64
	case math.IsNaN(v) || math.IsInf(v, -1):
		return 0
	}
	return v
}

// deploymentFor is the deployment with the calc rules per system the server
// computes from the rules actually bound, unless one was configured.
func deploymentFor(dep capacity.Deployment, in *storage.CapacityInputs) capacity.Deployment {
	if dep.CalcRulesPerSystem <= 0 {
		dep.CalcRulesPerSystem = in.CalcRulesPerSystem
	}
	return dep
}

func planLimitOf(p settings.PlanLimit) capacity.PlanLimit {
	l := capacity.PlanLimit{MaxSystems: p.MaxSystems}
	if len(p.MaxUtilization) > 0 {
		l.MaxUtilization = map[capacity.Queue]float64{}
		for q, v := range p.MaxUtilization {
			l.MaxUtilization[capacity.Queue(q)] = v
		}
	}
	return l
}

// standardBindDelta is the calc rules a system gains by moving from its
// current standard (none when it has none) to a new one: the new standard's
// computing rules less the old one's. A read that fails or a standard that
// does not resolve adds nothing here; the write itself refuses the latter.
func (m *admission) standardBindDelta(ctx context.Context, current *storage.System, standard string) capacity.Volume {
	if m == nil || standard == "" {
		return capacity.Volume{}
	}
	gain, err := m.computingRules(ctx, standard)
	if err != nil {
		return capacity.Volume{}
	}
	if current != nil && current.StandardID != nil {
		if had, err := m.computingRules(ctx, *current.StandardID); err == nil {
			gain -= had
		}
	}
	return capacity.BindDelta(gain)
}

func (m *admission) computingRules(ctx context.Context, standard string) (int, error) {
	rs, err := m.gw.EffectiveCalcRulesForPoint(ctx, "system", standard)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rs {
		if r.Rule.Enabled {
			n++
		}
	}
	return n, nil
}

// productAttachVolume is the load of attaching n components of a product to
// its driver, n attaches of the driver; a product with no driver, or one
// that cannot be read, adds nothing here (the attach itself refuses it).
func (m *admission) productAttachVolume(ctx context.Context, product string, n int, in *storage.CapacityInputs) capacity.Volume {
	if n <= 0 {
		return capacity.Volume{}
	}
	p, err := m.gw.GetProduct(ctx, product)
	if err != nil || p.DriverID == nil || *p.DriverID == "" {
		return capacity.Volume{}
	}
	return capacity.ScaleDelta(m.driverVolume(ctx, *p.DriverID, in), n)
}

// slotAttachVolume is the drivers the creates' slots attach: each slot
// component given an address gets its product's driver endpoint, the load
// an attach through POST /endpoints is admitted for.
func (m *admission) slotAttachVolume(ctx context.Context, in *storage.CapacityInputs, reqs ...createSystemInputBody) capacity.Volume {
	attaches := map[string]int{}
	for _, r := range reqs {
		for _, ch := range r.Slots {
			for _, inputs := range ch.Attach {
				if inputs[template.AddressInput] != "" {
					attaches[ch.Product]++
				}
			}
		}
	}
	products := make([]string, 0, len(attaches))
	for p := range attaches {
		products = append(products, p)
	}
	sort.Strings(products)
	var v capacity.Volume
	for _, p := range products {
		v = capacity.AddVolumes(v, m.productAttachVolume(ctx, p, attaches[p], in))
	}
	return v
}

// checkSystemCreates admits creating systems of the types the requests name,
// with the drivers their slots attach.
func (m *admission) checkSystemCreates(ctx context.Context, reqs ...createSystemInputBody) ([]capacityWarningBody, error) {
	if m == nil {
		return nil, nil
	}
	types := make([]string, len(reqs))
	for i, r := range reqs {
		types[i] = r.SystemTypeID
	}
	return m.checkWith(ctx, func(in *storage.CapacityInputs) capacity.Volume {
		return capacity.AddVolumes(capacity.SystemsDelta(types...), m.slotAttachVolume(ctx, in, reqs...))
	})
}

// checkSimSystem admits a planned simulated system: one system of its type,
// and each staffed slot's components attached to their product's driver
// where the caller can attach it.
func (m *admission) checkSimSystem(ctx context.Context, systemType string, plan simfleet.SystemPlan, drivers map[string]string, attachable func(string) bool) ([]capacityWarningBody, error) {
	if m == nil {
		return nil, nil
	}
	return m.checkWith(ctx, func(in *storage.CapacityInputs) capacity.Volume {
		v := capacity.SystemDelta(systemType)
		for _, f := range plan.Slots {
			d := drivers[f.Product]
			if f.Count <= 0 || d == "" || !attachable(d) {
				continue
			}
			v = capacity.AddVolumes(v, capacity.ScaleDelta(m.driverVolume(ctx, d, in), f.Count))
		}
		return v
	})
}

// checkDriverAttach admits attaching a driver to one component.
func (m *admission) checkDriverAttach(ctx context.Context, ref string) ([]capacityWarningBody, error) {
	if m == nil || ref == "" {
		return nil, nil
	}
	return m.checkWith(ctx, func(in *storage.CapacityInputs) capacity.Volume { return m.driverVolume(ctx, ref, in) })
}

// checkProductDriver admits setting a driver on a product: every component of
// the product gains the driver's polls, so the delta is its component count
// times one attach. A product already on that driver adds nothing.
func (m *admission) checkProductDriver(ctx context.Context, product, driverRef string) ([]capacityWarningBody, error) {
	if m == nil || driverRef == "" {
		return nil, nil
	}
	return m.checkWith(ctx, func(in *storage.CapacityInputs) capacity.Volume {
		d, err := m.gw.GetDriver(ctx, driverRef)
		if err != nil {
			return capacity.Volume{}
		}
		if cur, err := m.gw.GetProduct(ctx, product); err == nil && cur.DriverID != nil && *cur.DriverID == d.ID {
			return capacity.Volume{}
		}
		n, err := m.gw.CountProductComponents(ctx, product)
		if err != nil {
			return capacity.Volume{}
		}
		return capacity.ScaleDelta(m.driverVolume(ctx, driverRef, in), n)
	})
}

// driverVolume is the load of one attach of a driver: its poll tasks' samples
// at their cadence. An unreadable or unparseable driver adds nothing here;
// the attach itself refuses it.
func (m *admission) driverVolume(ctx context.Context, ref string, in *storage.CapacityInputs) capacity.Volume {
	d, err := m.gw.GetDriver(ctx, ref)
	if err != nil || len(d.Spec) == 0 {
		return capacity.Volume{}
	}
	spec, err := driver.Parse(d.Spec)
	if err != nil {
		return capacity.Volume{}
	}
	return capacity.DriverDelta(d.Name, driverTasks(d.Name, spec, in.ObservedSamples))
}

// driverTasks is a spec's poll tasks as the model reads them: the emits a poll
// declares, one sample each, at its schedule. A poll reading a table returns a
// row's worth of each emit, which the spec does not say: the samples a poll of
// the same driver was seen to return (observed, keyed "driver/poll") stand in
// for it when there is one, else the declared emits are counted and marked a
// lower bound.
func driverTasks(name string, spec *driver.Spec, observed map[string]float64) []capacity.TaskCadence {
	tasks := make([]capacity.TaskCadence, 0, len(spec.Polls))
	for _, p := range spec.Polls {
		t := capacity.TaskCadence{Task: p.Name, Samples: float64(len(p.Emits)), EverySeconds: p.Schedule.Interval().Seconds()}
		if p.ReadsTable() || p.ReadsIdentifiedTable() {
			if seen, ok := observed[name+"/"+p.Name]; ok && seen > 0 {
				t.Samples = seen
			} else {
				t.LowerBound = true
			}
		}
		tasks = append(tasks, t)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Task < tasks[j].Task })
	return tasks
}
