package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// CapacityInputs is what the capacity view reads from the database (#3281):
// the deployment's current volumes and the servers' latest queue and
// driver-task figures. The platform's own system is not a volume, and the
// read is deployment-wide: the route checks the caller before it asks.
type CapacityInputs struct {
	// SystemsByType counts the systems by their type's name ("" for an
	// untyped one), the platform system left out.
	SystemsByType map[string]int
	// SystemsByStandard counts the systems built to a standard, by its name;
	// SystemsWithoutStandard the rest (#3391). The platform system is left out
	// of both.
	SystemsByStandard      map[string]int
	SystemsWithoutStandard int
	Standards              int
	Drivers                int
	// CalcRulesPerSystem is the calc rule evaluations actually bound, a
	// system's own and its components', over the systems that hold them: what
	// the calc tick runs per system. Zero while there is no system.
	CalcRulesPerSystem float64
	// ObservedSamples is the samples a poll was last seen to return, by
	// "driver/poll", the mean over the enabled tasks of that function with a
	// figure in the latest window. A function no task has reported is absent.
	ObservedSamples map[string]float64
	// ReportSeconds is the window a window figure covers.
	ReportSeconds int
	// Figures are the latest queue-* and task-poll-* samples per instance,
	// newest across the servers when more than one reports.
	Figures []PlatformInstanceFigure
	// PollTasks are the ids of the enabled poll tasks, read at the platform
	// scope (all of them): the set a never-polled task is found against, since
	// a task that has not polled has no figure to name it.
	PollTasks []string
}

// systemsByStandard counts the fleet's systems by standard, the platform
// system left out.
func (p *PG) systemsByStandard(ctx context.Context, out *CapacityInputs) error {
	out.SystemsByStandard = map[string]int{}
	rows, err := p.pool.Query(ctx, `
		select sd.name, count(*)
		from system s left join system_type st on st.id = s.system_type_id left join standard sd on sd.id = s.standard_id
		where st.id is null or not (st.namespace = 'builtin' and st.name = $1)
		group by 1`, platformTypeName)
	if err != nil {
		return fmt.Errorf("storage: capacity systems by standard: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name *string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return fmt.Errorf("storage: capacity systems by standard: %w", err)
		}
		if name == nil {
			out.SystemsWithoutStandard += n
		} else {
			out.SystemsByStandard[*name] += n
		}
	}
	return rows.Err()
}

// capacityKeys are the keys the view reads off the server components.
func capacityKeys() []string {
	return []string{
		writerclass.QueueArrivalRate, writerclass.QueueServiceTime, writerclass.QueueWorkers,
		writerclass.TaskPollSamples, writerclass.TaskPollCount,
		writerclass.TaskTailPollSamples, writerclass.TaskTailPollCount,
	}
}

// CapacityInputs reads the volumes in three counts and the figures in one
// statement, however many systems and servers there are.
func (p *PG) CapacityInputs(ctx context.Context) (*CapacityInputs, error) {
	out := &CapacityInputs{SystemsByType: map[string]int{}, ObservedSamples: map[string]float64{}}
	rows, err := p.pool.Query(ctx, `
		select coalesce(st.name, ''), count(*)
		from system s left join system_type st on st.id = s.system_type_id
		where st.id is null or not (st.namespace = 'builtin' and st.name = $1)
		group by 1`, platformTypeName)
	if err != nil {
		return nil, fmt.Errorf("storage: capacity systems: %w", err)
	}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: capacity systems: %w", err)
		}
		out.SystemsByType[name] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: capacity systems: %w", err)
	}
	if err := p.systemsByStandard(ctx, out); err != nil {
		return nil, err
	}
	if err := p.pool.QueryRow(ctx, `select (select count(*) from standard), (select count(*) from driver)`).
		Scan(&out.Standards, &out.Drivers); err != nil {
		return nil, fmt.Errorf("storage: capacity catalog counts: %w", err)
	}
	collection, err := p.CollectionSettings(ctx)
	if err != nil {
		return nil, err
	}
	out.ReportSeconds = collection.ReportSeconds
	servers, err := p.platformServers(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(servers))
	for i, s := range servers {
		ids[i] = s.ComponentID
	}
	names := capacityKeys()
	figures, err := p.serverFigures(ctx, ids, names, make([]int, len(names)), make([]bool, len(names)))
	if err != nil {
		return nil, err
	}
	newest := map[[2]string]PlatformInstanceFigure{}
	for _, id := range ids {
		for _, fs := range figures[id] {
			for _, f := range fs {
				k := [2]string{f.Key, f.Instance}
				if cur, ok := newest[k]; !ok || f.ObservedAt.After(cur.ObservedAt) {
					newest[k] = f
				}
			}
		}
	}
	for _, f := range newest {
		out.Figures = append(out.Figures, f)
	}
	tasks, err := p.ListTasks(ctx, scope.Set{All: true})
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		if t.Enabled && t.Mode == "poll" {
			out.PollTasks = append(out.PollTasks, t.ID)
		}
	}
	if err := p.observedSamples(ctx, out, newest); err != nil {
		return nil, err
	}
	if err := p.calcRulesPerSystem(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// observedSamples fills ObservedSamples from the task-poll-samples figures:
// each figure names its task, and the task's baked spec names its driver and
// poll function.
func (p *PG) observedSamples(ctx context.Context, out *CapacityInputs, newest map[[2]string]PlatformInstanceFigure) error {
	rows, err := p.pool.Query(ctx, `select id, spec->>'driver', spec->>'function' from task where mode = 'poll' and enabled and spec ? 'driver'`)
	if err != nil {
		return fmt.Errorf("storage: capacity task functions: %w", err)
	}
	defer rows.Close()
	sum, n := map[string]float64{}, map[string]int{}
	for rows.Next() {
		var id, drv, fn string
		if err := rows.Scan(&id, &drv, &fn); err != nil {
			return fmt.Errorf("storage: capacity task functions: %w", err)
		}
		if f, ok := newest[[2]string{writerclass.TaskPollSamples, id}]; ok {
			sum[drv+"/"+fn] += f.Value
			n[drv+"/"+fn]++
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: capacity task functions: %w", err)
	}
	for k, s := range sum {
		out.ObservedSamples[k] = s / float64(n[k])
	}
	return nil
}

// calcRulesPerSystem counts the calc rule evaluations bound: each enabled
// rule once per owner it reaches, through a binding on the owner or on the
// standard or product it is built from (an owner reached both ways counts
// once; an owner-level binding that disables a rule is not weighed).
func (p *PG) calcRulesPerSystem(ctx context.Context, out *CapacityInputs) error {
	var systems int
	for _, n := range out.SystemsByType {
		systems += n
	}
	if systems == 0 {
		return nil
	}
	var evals int
	if err := p.pool.QueryRow(ctx, `
		select (select count(*) from (
			select b.rule_id, s.id from system_calc_rule_binding b join system s on s.standard_id = b.standard_id
			  where b.standard_id is not null and coalesce(b.enabled, true)
			union
			select b.rule_id, b.system_id from system_calc_rule_binding b
			  where b.system_id is not null and coalesce(b.enabled, true)) e
			join system_calc_rule r on r.id = e.rule_id where r.enabled)
		     + (select count(*) from (
			select b.rule_id, c.id from component_calc_rule_binding b join component c on c.product_id = b.product_id
			  where b.product_id is not null and coalesce(b.enabled, true)
			union
			select b.rule_id, b.component_id from component_calc_rule_binding b
			  where b.component_id is not null and coalesce(b.enabled, true)) e
			join component_calc_rule r on r.id = e.rule_id where r.enabled)`).Scan(&evals); err != nil {
		return fmt.Errorf("storage: capacity calc rules: %w", err)
	}
	out.CalcRulesPerSystem = float64(evals) / float64(systems)
	return nil
}

// CountProductComponents is how many components are of a product, named by
// name or uuid. An unknown product is ErrTypeNotFound.
func (p *PG) CountProductComponents(ctx context.Context, product string) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `select (select count(*) from component c where c.product_id = pr.id) from `+refRows("product", product)+` pr where pr.`+catalogRefCol(product)+` = $1`, product).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrTypeNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("storage: count components of product %q: %w", product, err)
	}
	return n, nil
}
