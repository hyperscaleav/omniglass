package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	// Figures are the latest queue-*, task-poll-* and ingest-sample-count
	// samples per instance, newest across the servers when more than one
	// reports.
	Figures []PlatformInstanceFigure
	// PollTasks are the ids of the enabled poll tasks, read at the platform
	// scope (all of them): the set a never-polled task is found against, since
	// a task that has not polled has no figure to name it.
	PollTasks []string
	// TaskEverySeconds is each enabled poll task's configured cadence in
	// seconds (its shortest poll schedule), by task id; a task whose spec
	// names none is absent. The forecast prices a task at this cadence, not
	// at the polls one window happened to count.
	TaskEverySeconds map[string]float64
	// TaskCollection is each enabled poll task's transport and who collects
	// it, by task id: the transport prices the task, and the collector says
	// which machine carries its cost.
	TaskCollection map[string]TaskCollection
	// Backlogs are each server's backlog depths (calc-pending-depth,
	// outbox-queued-depth) read twice: the newest and the newest at least
	// BacklogWindow before it, so a depth that keeps rising shows a queue
	// that is not keeping up. A series with one reading has Seconds 0.
	Backlogs []BacklogDepth
}

// TaskCollection is a poll task's transport, and the machine that collects it:
// "outpost", "server" (an endpoint no outpost holds, while server collection is
// on), or "none" (no outpost holds it and the server does not collect).
type TaskCollection struct {
	Transport string
	Collector string
}

// taskCollection reads each enabled poll task's transport and collector from
// its endpoint's effective placement, as the worklist reads them.
func (p *PG) taskCollection(ctx context.Context) (map[string]TaskCollection, error) {
	serverOn, err := p.ServerCollectionEnabled(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `select t.id, e.transport, pl.outpost_id is not null, `+serverCollectsSQL("pl.outpost_id", "e.transport")+`
		from task t join endpoint e on e.id = t.endpoint_id join endpoint_placement pl on pl.endpoint_id = e.id
		where t.mode = 'poll' and t.enabled`)
	if err != nil {
		return nil, fmt.Errorf("storage: capacity task collectors: %w", err)
	}
	defer rows.Close()
	out := map[string]TaskCollection{}
	for rows.Next() {
		var id, transport string
		var onOutpost, byServer bool
		if err := rows.Scan(&id, &transport, &onOutpost, &byServer); err != nil {
			return nil, fmt.Errorf("storage: capacity task collectors: %w", err)
		}
		tc := TaskCollection{Transport: transport, Collector: "none"}
		switch {
		case onOutpost:
			tc.Collector = "outpost"
		case byServer && serverOn:
			tc.Collector = "server"
		}
		out[id] = tc
	}
	return out, rows.Err()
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

// BacklogDepth is one server's backlog depth, newest (Now) and as it was
// Seconds before (Then).
type BacklogDepth struct {
	Key       string
	Component string
	Then, Now float64
	Seconds   float64
}

// BacklogWindow is how far back a backlog's depth is read against its
// newest: five report windows of the default minute, long enough that a
// queue's normal swing between passes is not read as growth.
const BacklogWindow = 5 * time.Minute

// backlogKeys are the depth gauges the backlogs are read from.
func backlogKeys() []string {
	return []string{writerclass.CalcPendingDepth, writerclass.OutboxQueuedDepth}
}

// capacityKeys are the keys the view reads off the server components: the
// queues, the driver tasks' polls, the samples landed, which the evaluation
// rate is scaled against, and the platform's own evaluations, held apart.
func capacityKeys() []string {
	return []string{
		writerclass.QueueArrivalRate, writerclass.QueueServiceTime, writerclass.QueueWorkers,
		writerclass.IngestSampleCount, writerclass.EvalPlatformEvaluatedCount,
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
	out.TaskEverySeconds = map[string]float64{}
	for _, t := range tasks {
		if t.Enabled && t.Mode == "poll" {
			out.PollTasks = append(out.PollTasks, t.ID)
			if every := shortestPollEvery(t.Spec); every > 0 {
				out.TaskEverySeconds[t.ID] = every.Seconds()
			}
		}
	}
	if out.TaskCollection, err = p.taskCollection(ctx); err != nil {
		return nil, err
	}
	if out.Backlogs, err = p.backlogDepths(ctx, ids); err != nil {
		return nil, err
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

// backlogDepths reads each server's backlog gauges, newest and as of
// BacklogWindow before it, in one statement.
func (p *PG) backlogDepths(ctx context.Context, ids []string) ([]BacklogDepth, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	lane, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		select mt.name, s.component_id::text, n.value, coalesce(a.value, n.value),
		       coalesce(extract(epoch from n.ts - a.ts), 0)::float8
		from metric_series s
		join metric_type mt on mt.id = s.metric_type_id
		cross join lateral (`+metricNewestSQL("s.id", lane)+`) n
		left join lateral (`+metricAsOfSQL("s.id", "(n.ts - $3::interval)", lane)+`) a on true
		where s.owner_kind = 'component' and s.component_id = any($1::uuid[])
		  and mt.namespace = 'builtin' and mt.name = any($2::text[])
		  and s.provenance in ('observed', 'calculated')
		order by 1, 2`, ids, backlogKeys(), BacklogWindow)
	if err != nil {
		return nil, fmt.Errorf("storage: capacity backlogs: %w", err)
	}
	defer rows.Close()
	var out []BacklogDepth
	for rows.Next() {
		var b BacklogDepth
		if err := rows.Scan(&b.Key, &b.Component, &b.Now, &b.Then, &b.Seconds); err != nil {
			return nil, fmt.Errorf("storage: capacity backlogs: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
