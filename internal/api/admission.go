package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sort"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Admission (#3281, S7): the writes that add load (create a system, bind a
// standard to one, attach a driver) are checked against the capacity model
// before they run. Past a queue's 80 percent forecast the write proceeds and
// its response carries capacity_warnings; only a configured plan limit
// (capacity.plan_limit) refuses, with a typed 409. The check is a read made
// after the route's permission gate and before the write; it never blocks on
// its own failure (a capacity read that fails admits the write and logs), and
// a queue the unit-cost table does not yet price neither warns nor refuses.

// capacityWarningBody is one queue a write loads past the forecast threshold.
type capacityWarningBody struct {
	Queue             string  `json:"queue" doc:"The queue the write loads: ingest, evaluation, calc_tick, outbox or database_pool" example:"calc_tick"`
	UtilizationBefore float64 `json:"utilization_before" doc:"The queue's forecast utilization before this write, 1 meaning every worker busy"`
	UtilizationAfter  float64 `json:"utilization_after" doc:"The queue's forecast utilization with this write, at or past 0.8"`
}

// planLimitProblemType is the RFC 9457 type a plan-limit refusal carries.
const planLimitProblemType = "https://docs.omniglass.hyperscaleav.com/problems/plan-limit-exceeded"

// PlanLimitRefusal is the 409 a write answers with when it would exceed the
// configured plan limit (capacity.plan_limit): the problem detail every
// refusal carries, plus which limit and what the write would bring it to.
type PlanLimitRefusal struct {
	huma.ErrorModel
	Limit     string  `json:"limit" enum:"max_utilization,max_systems" doc:"Which part of the plan limit the write exceeds"`
	Queue     string  `json:"queue,omitempty" doc:"For max_utilization, the queue the write would push past its ceiling"`
	Ceiling   float64 `json:"ceiling" doc:"The configured ceiling: a utilization for max_utilization, a count of systems for max_systems"`
	Projected float64 `json:"projected" doc:"What the write would bring it to"`
}

// withPlanLimitRefusal declares an operation's 409 as a PlanLimitRefusal in
// the spec (a superset of the error model every other 409 carries), so the
// generated client types the limit.
func withPlanLimitRefusal(api huma.API, op huma.Operation) huma.Operation {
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

func planLimitRefusal(r capacity.Refusal) error {
	out := &PlanLimitRefusal{Limit: string(r.Reason), Queue: string(r.Queue), Ceiling: r.Limit, Projected: r.Projected}
	var detail string
	switch r.Reason {
	case capacity.RefusedSystems:
		detail = fmt.Sprintf("this write would bring the install to %d systems, past the plan limit of %d (capacity.plan_limit max_systems)", int(r.Projected), int(r.Limit))
	default:
		detail = fmt.Sprintf("this write would push the %s queue to a forecast utilization of %.2f, past the plan limit of %.2f (capacity.plan_limit max_utilization)", r.Queue, r.Projected, r.Limit)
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
	log     *slog.Logger
}

// capacityCostsOf is the cost table the routes read: the one a build set, else
// the table embedded in the binary.
func capacityCostsOf(set *capacity.SizingCosts) (capacity.SizingCosts, error) {
	if set != nil {
		return *set, nil
	}
	f, err := capacity.ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		return capacity.SizingCosts{}, err
	}
	return capacity.SizingFromFile(f), nil
}

// check admits a write that adds delta: the queues it loads past the
// threshold come back as warnings, and a configured plan limit it exceeds as
// a PlanLimitRefusal. A delta that adds nothing is not read for.
func (m *admission) check(ctx context.Context, delta capacity.Volume) ([]capacityWarningBody, error) {
	if m == nil || m.costErr != nil || (len(delta.SystemsByType) == 0 && len(delta.Polls) == 0 && delta.CalcRules == 0) {
		return nil, nil
	}
	in, err := m.gw.CapacityInputs(ctx)
	if err != nil {
		m.log.WarnContext(ctx, "admission skipped: read capacity inputs", "error", err)
		return nil, nil
	}
	var limit capacity.PlanLimit
	if cs, err := m.gw.CapacitySettings(ctx); err != nil {
		m.log.WarnContext(ctx, "admission read no plan limit", "error", err)
	} else {
		limit = planLimitOf(cs.PlanLimit)
	}
	readings, polls := liveReadings(in)
	vol := capacity.Volume{SystemsByType: in.SystemsByType, Standards: in.Standards, Drivers: in.Drivers, Polls: polls}
	adm := capacity.Admit(vol, delta, m.costs, m.dep, capacity.Calibrations(readings, m.costs), limit)
	if adm.Refusal != nil {
		return nil, planLimitRefusal(*adm.Refusal)
	}
	var out []capacityWarningBody
	for _, w := range adm.Warnings {
		out = append(out, capacityWarningBody{Queue: string(w.Queue), UtilizationBefore: w.Before, UtilizationAfter: w.After})
	}
	return out, nil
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

// systemCreateDelta is one more system of the type a create names.
func systemCreateDelta(systemType string) capacity.Volume { return capacity.SystemDelta(systemType) }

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

// driverAttachDelta is the load of attaching a driver to one component: its
// poll tasks' samples at their cadence. An unreadable or unparseable driver
// adds nothing here; the attach itself refuses it.
func (m *admission) driverAttachDelta(ctx context.Context, ref string) capacity.Volume {
	if m == nil || ref == "" {
		return capacity.Volume{}
	}
	d, err := m.gw.GetDriver(ctx, ref)
	if err != nil || len(d.Spec) == 0 {
		return capacity.Volume{}
	}
	spec, err := driver.Parse(d.Spec)
	if err != nil {
		return capacity.Volume{}
	}
	return capacity.DriverDelta(d.Name, driverTasks(spec))
}

// driverTasks is a spec's poll tasks as the model reads them: the emits a poll
// declares (one sample each) at its schedule. A poll reading a table emits
// once per row, which the spec does not say, so it is counted once.
func driverTasks(spec *driver.Spec) []capacity.TaskCadence {
	tasks := make([]capacity.TaskCadence, 0, len(spec.Polls))
	for _, p := range spec.Polls {
		tasks = append(tasks, capacity.TaskCadence{Task: p.Name, Samples: len(p.Emits), EverySeconds: p.Schedule.Interval().Seconds()})
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Task < tasks[j].Task })
	return tasks
}
