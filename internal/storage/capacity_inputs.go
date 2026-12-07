package storage

import (
	"context"
	"fmt"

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
	Standards     int
	Drivers       int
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
	out := &CapacityInputs{SystemsByType: map[string]int{}}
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
	return out, nil
}
