package storage

import (
	"context"
	"fmt"
)

// A firing names the observing components whose values fire its rule, and its
// alarm keeps a copy (#3633). The evaluator moves the set when a value
// arrives: a service joins when its value fires the rule and leaves when its
// value stops firing it (stepRule). Nothing arrives when a relationship ends,
// so the sweep drops, from every open firing and alarm, a service that no
// longer has a live observation relationship to what it observes: its values
// are not live (observerLiveSQL), the same test the evaluator reads values by.
// It also drops a service that was deleted, whose relationships went with it.
// An evaluator that read a relationship just before it ended can write the
// service back for a moment: the next sweep drops it again.

// dropObserversWithoutRelationship removes, from every open firing and open
// alarm, each observing component with no live observation relationship to the
// component or system that owns it. One statement however many rows it moves,
// and it moves none when every observer is still observing, which is nearly
// always: the partial indexes hold only the rows that name a service.
func (p *PG) dropObserversWithoutRelationship(ctx context.Context) error {
	const live = `exists (select 1 from observation_relationship r where r.ended_at is null and r.upstream_component_id = u.o and %s)`
	moved := func(owner string) string {
		return `array(select u.o from unnest(x.observed_by) with ordinality as u(o, n) where ` + fmt.Sprintf(live, owner) + ` order by u.n)`
	}
	stale := func(owner string) string {
		return `exists (select 1 from unnest(x.observed_by) as u(o) where not ` + fmt.Sprintf(live, owner) + `)`
	}
	const compOwner = `r.downstream_component_id = x.component_id`
	const sysOwner = `r.downstream_system_id = x.system_id`
	const alarmOwner = `(r.downstream_component_id = x.component_id or r.downstream_system_id = x.system_id)`
	if _, err := p.pool.Exec(ctx, `with c as (
			update component_event_rule_firing x set observed_by = `+moved(compOwner)+`
			where x.observed_by <> '{}' and `+stale(compOwner)+`
		), s as (
			update system_event_rule_firing x set observed_by = `+moved(sysOwner)+`
			where x.observed_by <> '{}' and `+stale(sysOwner)+`
		), a as (
			update alarm x set observed_by = `+moved(alarmOwner)+`
			where x.cleared_at is null and x.observed_by <> '{}' and `+stale(alarmOwner)+`
		) select 1`); err != nil {
		return fmt.Errorf("storage: drop observers that no longer observe: %w", err)
	}
	return nil
}
