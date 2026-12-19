package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A firing names the managing components whose values fire its rule, and its
// alarm keeps a copy (#3633). The evaluator moves the set when a value
// arrives: a service joins when its value fires the rule and leaves when its
// value stops firing it (stepRule). Nothing arrives when a relationship ends,
// so the sweep drops, from every open firing and alarm, a service that no
// longer has a live manages relationship to what it manages: its values
// are not live (observerLiveSQL), the same test the evaluator reads values by.
// It also drops a service that was deleted, whose relationships went with it.
// An evaluator that read a relationship just before it ended can write the
// service back for a moment: the next sweep drops it again.

// dropObserversWithoutRelationship removes, from every open firing and open
// alarm, each managing component with no live manages relationship to the
// component or system that owns it. One statement however many rows it moves,
// and it moves none when every managing service still has its relationship, which is nearly
// always: the partial indexes hold only the rows that name a service.
func (p *PG) dropObserversWithoutRelationship(ctx context.Context) error {
	live := `exists (select 1 from ` + recordRows + ` r where r.ended_at is null and r.upstream_component_id = u.o and %s)`
	// owner names the relationship's downstream end for the row aliased x.
	moved := func(owner string) string {
		return `array(select u.o from unnest(x.managed_by) with ordinality as u(o, n) where ` + fmt.Sprintf(live, owner) + ` order by u.n)`
	}
	// pick chooses the rows to change and locks them SKIP LOCKED: a row an
	// evaluation holds is left for the next sweep, so the sweep never waits on
	// one and cannot close a lock cycle with a batch that writes its own sets.
	pick := func(table, extra, owner string) string {
		return `x.ctid in (select x.ctid from ` + table + ` x where x.managed_by <> '{}'` + extra + ` and exists (select 1 from unnest(x.managed_by) as u(o) where not ` +
			fmt.Sprintf(live, owner) + `) order by x.ctid for no key update skip locked)`
	}
	const compOwner = `r.downstream_component_id = x.component_id`
	const sysOwner = `r.downstream_system_id = x.system_id`
	const alarmOwner = `(r.downstream_component_id = x.component_id or r.downstream_system_id = x.system_id)`
	if _, err := p.pool.Exec(ctx, `with c as (
			update component_event_rule_firing x set managed_by = `+moved(compOwner)+`
			where `+pick("component_event_rule_firing", "", compOwner)+`
		), s as (
			update system_event_rule_firing x set managed_by = `+moved(sysOwner)+`
			where `+pick("system_event_rule_firing", "", sysOwner)+`
		), a as (
			update alarm x set managed_by = `+moved(alarmOwner)+`
			where `+pick("alarm", " and x.cleared_at is null", alarmOwner)+`
		) select 1`); err != nil {
		return fmt.Errorf("storage: drop observers that no longer observe: %w", err)
	}
	return nil
}

// observerSink collects, as a system rule's values are read, the managing
// component behind each one (#3633). A system rule decides over the values of
// its fill together, so its firing names every service that reported a value
// the fill read, not the ones whose value alone would fire it. Reads that
// build no firing leave no sink on the context and pay nothing for it.
type observerSink struct {
	// member is a component's observers by key and instance.
	member map[string]map[string]map[string]string
	// own is a system's by key: its own values, and a child system's.
	own map[string]map[string]string
}

type observerSinkKey struct{}

// withObserverSink puts a sink on ctx.
func withObserverSink(ctx context.Context) (context.Context, *observerSink) {
	s := &observerSink{member: map[string]map[string]map[string]string{}, own: map[string]map[string]string{}}
	return context.WithValue(ctx, observerSinkKey{}, s), s
}

func observersFrom(ctx context.Context) *observerSink {
	s, _ := ctx.Value(observerSinkKey{}).(*observerSink)
	return s
}

// noteMember records the observer of one value of a component. Safe on nil.
func (s *observerSink) noteMember(comp, key, instance, by string) {
	if s == nil {
		return
	}
	if s.member[comp] == nil {
		s.member[comp] = map[string]map[string]string{}
	}
	if s.member[comp][key] == nil {
		s.member[comp][key] = map[string]string{}
	}
	s.member[comp][key][instance] = by
}

// noteOwn records the observer of one value of a system. Safe on nil.
func (s *observerSink) noteOwn(system, key, by string) {
	if s == nil {
		return
	}
	if s.own[system] == nil {
		s.own[system] = map[string]string{}
	}
	s.own[system][key] = by
}

// of is the managing components behind the values a fill read, sorted and with
// no repeat: each key the rule reads on the members it reads it on (at any
// instance) and each key it reads on the system itself. A value the owner
// reported itself adds nothing.
func (s *observerSink) of(b slotFill, j *rules.StandardEvaluator, systemID string) []string {
	if s == nil {
		return nil
	}
	var out []string
	props, metrics := memberKeysRead(j)
	keys := append(props, metrics...)
	for _, id := range b.valuedIDs() {
		for _, k := range keys {
			for _, by := range s.member[id][k] {
				out = addObserver(out, by)
			}
			// A child system in a slot reads its own values.
			out = addObserver(out, s.own[id][k])
		}
	}
	for _, x := range j.SystemReads() {
		out = addObserver(out, s.own[systemID][x.Key])
	}
	return out
}

// setSystem records a system firing's new observers: with the batch's other
// writes when the transitions are held, else at once, on the firing and on its
// open alarm's copy.
func (p *PG) setSystemFiringObservers(ctx context.Context, tx pgx.Tx, r *SystemEventRule, systemID, identity string, observers []string) error {
	if tb := transitionsFrom(ctx); tb != nil {
		tb.setSys(r.ID, systemID, identity, observers)
		return nil
	}
	return writeSystemObservers(ctx, tx, []observerChange{{r.ID, systemID, identity, observers}})
}

// writeSystemObservers writes new observers on system firings and the open
// alarms they hold, one statement each however many there are; a row whose
// observers are already those is not written.
func writeSystemObservers(ctx context.Context, tx pgx.Tx, changes []observerChange) error {
	if len(changes) == 0 {
		return nil
	}
	rs, ss, is, os := make([]string, len(changes)), make([]string, len(changes)), make([]string, len(changes)), make([]string, len(changes))
	for i, c := range changes {
		rs[i], ss[i], is[i], os[i] = c.rule, c.owner, c.instance, observerArray(c.observers)
	}
	if _, err := tx.Exec(ctx, `update system_event_rule_firing f set managed_by = t.o::uuid[]
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[]) as t(r, s, i, o)
		where f.rule_id = t.r and f.system_id = t.s and f.identity = t.i and f.managed_by is distinct from t.o::uuid[]`, rs, ss, is, os); err != nil {
		return fmt.Errorf("storage: write the observers of %d system rule firings: %w", len(changes), err)
	}
	if _, err := tx.Exec(ctx, `update alarm a set managed_by = t.o::uuid[]
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[]) as t(r, s, i, o)
		where a.system_id = t.s and a.cleared_at is null and a.dedup_key = 'standard-rule:' || t.r::text || ':' || t.i
			and a.managed_by is distinct from t.o::uuid[]`, rs, ss, is, os); err != nil {
		return fmt.Errorf("storage: write the observers of %d system rule alarms: %w", len(changes), err)
	}
	return nil
}
