package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// Deleting a service deletes everything it reported, on every page that shows it
// (#3820, ADR-3820). The person is told how many components and systems that is
// before they delete. This is the count.

// Someone may delete a service without being able to edit all it reported on. To
// erase what a component or system shows takes the right to edit it, as purging a
// link takes it on both ends, so a delete that would reach past what the caller
// may edit is refused (HistoryOutsideError).

// Edits is what a caller may edit: component:update and system:update.
type Edits struct {
	Components, Systems scope.Set
}

// HistoryLost is how many components and systems hold something a delete
// takes: a value, an event or a log line the deleted component reported. Outside
// is how many of them the caller may not edit.
type HistoryLost struct {
	Components, Systems int
	Outside             HistoryOutsideError
	// EmptySlots is how many systems are left with a slot nothing fills: the
	// component fills it through its link to the system (#3756).
	EmptySlots int
}

// HistoryOutsideError refuses a delete that would take history from components
// and systems the caller may not edit. It counts them and names none: the caller
// may not be able to read them.
type HistoryOutsideError struct {
	Components, Systems int
}

func (e HistoryOutsideError) Error() string { return "storage: " + e.Reason() }

// Reason is the refusal in words, "" when the delete reaches nothing outside.
func (e HistoryOutsideError) Reason() string {
	count := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	var who []string
	if e.Components > 0 {
		who = append(who, count(e.Components, "component"))
	}
	if e.Systems > 0 {
		who = append(who, count(e.Systems, "system"))
	}
	if len(who) == 0 {
		return ""
	}
	them := "them"
	if e.Components+e.Systems == 1 {
		them = "it"
	}
	return strings.Join(who, " and ") + " outside your access would lose history. Ask someone who can edit " + them + "."
}

// historyLostSQL reads what the links of the service $1 name, live or ended,
// that holds a row it reported. It asks for one row of each, so it costs the
// service's links and not their history. Of events and log lines it asks for the
// newest, which one index gives in order: asked for any, Postgres at times read
// every event or line there is.
const historyLostSQL = `with l as materialized (select distinct r.downstream_component_id as c, r.downstream_system_id as s from %s r where r.upstream_component_id = $1::uuid)
	select coalesce(array_agg(distinct l.c::text) filter (where l.c is not null), '{}'), coalesce(array_agg(distinct l.s::text) filter (where l.s is not null), '{}') from l where
		exists (select 1 from metric_series m where m.owner_id = coalesce(l.c, l.s) and m.upstream_component_id = $1::uuid)
		or exists (select 1 from property_observed o where o.owner_id = coalesce(l.c, l.s) and o.observer like $1::text || '/%%')
		or (select e.ts from event e where e.component_id = l.c and e.upstream_component_id = $1::uuid order by e.ts desc limit 1) is not null
		or (select e.ts from event e where e.system_id = l.s and e.upstream_component_id = $1::uuid order by e.ts desc limit 1) is not null
		or (select g.id from log_line g where g.component_id = l.c and g.upstream_component_id = $1::uuid order by coalesce(g.received_at, g.ts) desc limit 1) is not null
		or (select g.id from log_line g where g.system_id = l.s and g.upstream_component_id = $1::uuid order by coalesce(g.received_at, g.ts) desc limit 1) is not null`

// historyLost is what deleting the service would take, and how much of it is
// outside what the caller may edit: one read for each kind the caller may edit
// only some of, however many there are.
func historyLost(ctx context.Context, q querier, service string, edits Edits) (HistoryLost, error) {
	var components, systems []string
	if err := q.QueryRow(ctx, fmt.Sprintf(historyLostSQL, recordRows), service).Scan(&components, &systems); err != nil {
		return HistoryLost{}, fmt.Errorf("storage: count what loses history with %s: %w", service, err)
	}
	mine, err := inScopeTreeMany(ctx, q, componentTable, components, edits.Components)
	if err != nil {
		return HistoryLost{}, err
	}
	mineToo, err := inScopeTreeMany(ctx, q, systemTable, systems, edits.Systems)
	if err != nil {
		return HistoryLost{}, err
	}
	return HistoryLost{Components: len(components), Systems: len(systems),
		Outside: HistoryOutsideError{Components: len(components) - len(mine), Systems: len(systems) - len(mineToo)}}, nil
}

// refuseHistoryOutside refuses to delete a service that would take history from
// what the caller may not edit. It runs in the delete's transaction, once that
// holds the service's records (Locking), so no link and no value of the service
// can come between the check and the delete.
func refuseHistoryOutside(ctx context.Context, tx pgx.Tx, service string, edits Edits) error {
	lost, err := historyLost(ctx, tx, service, edits)
	if err != nil {
		return err
	}
	if lost.Outside != (HistoryOutsideError{}) {
		return lost.Outside
	}
	return nil
}

// PreviewDeleteComponent is what deleting the component would take from others:
// how many components and systems hold history it reported (#3820), and how many
// of those the caller may not edit, which has the delete refused. The counts are
// over all of them, though some may be outside the caller's read, and that is
// meant (ADR-3820, decision 9): a warning that left them out would say less is
// lost than is. It names none. The component resolves in read
// and must be inside action, the delete's own, as the delete checks it.
func (p *PG) PreviewDeleteComponent(ctx context.Context, name string, read, action scope.Set, edits Edits) (HistoryLost, error) {
	c, err := resolveScoped(ctx, p.pool, componentConfig, name, read, action)
	if err != nil {
		return HistoryLost{}, err
	}
	if err := refuseShared(ctx, p.pool, c.ID, nil, action, ErrSharedDelete); err != nil {
		return HistoryLost{}, err
	}
	return deleteTakes(ctx, p.pool, c.ID, edits)
}

// deleteTakes is what a component's delete takes from others: the history it
// reported, and the slots it fills on systems it does not sit in.
func deleteTakes(ctx context.Context, q querier, component string, edits Edits) (HistoryLost, error) {
	lost, err := historyLost(ctx, q, component, edits)
	if err != nil {
		return lost, err
	}
	lost.EmptySlots, err = systemsLeftEmpty(ctx, q, component)
	return lost, err
}

// PreviewDeleteOutpost is PreviewDeleteComponent for an outpost's delete, which
// takes its platform component. An outpost with none takes nothing. The right to
// delete outposts does not cover what the platform component reported about
// others: the delete takes the right to edit each of them too (edits).
func (p *PG) PreviewDeleteOutpost(ctx context.Context, name string, read, action scope.Set, edits Edits) (HistoryLost, error) {
	if err := RejectAddressForm("outpost", name); err != nil {
		return HistoryLost{}, err
	}
	if !read.All || !action.All {
		return HistoryLost{}, ErrOutpostForbidden
	}
	var component *string
	err := p.pool.QueryRow(ctx, `select platform_component_id::text from outpost where name = $1`, name).Scan(&component)
	if errors.Is(err, pgx.ErrNoRows) {
		return HistoryLost{}, ErrOutpostNotFound
	} else if err != nil {
		return HistoryLost{}, fmt.Errorf("storage: preview the delete of outpost %q: %w", name, err)
	}
	if component == nil {
		return HistoryLost{}, nil
	}
	return deleteTakes(ctx, p.pool, *component, edits)
}
