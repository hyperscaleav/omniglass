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

// liveLinkTo is the service u.o's live link to the end the column names,
// read through the end first (#3972). The live links of that one end are read
// by their own index inside a fence (offset 0) that no qual can enter, and the
// test of the service is made on what comes out. Without the fence, Postgres
// is free to join the member to every live link of every component, and on
// tables it has no statistics for it did: millions of pages for one sweep.
// The fence also makes the read depend on the end in hand, so it can only be
// a probe per end.
func liveLinkTo(column, end string) string {
	return `exists (select 1 from (select r.upstream_component_id as up from ` + recordRows + ` r where r.` + column + ` = ` + end + ` and r.ended_at is null offset 0) l where l.up = u.o)`
}

// systemOwnerSQL is the sweep's owner test for a system's firing or alarm,
// the row aliased x, of the manager u.o: it has a live relationship to the
// system, or to a member the system's rules read (a component in it or in one
// of its slots, or a child system in a slot). A system rule names the service
// behind each value it read (managerSink), and a member's value names the
// service that manages the member, which has no row to the system: it stays
// while it still manages the member, as the evaluator would name it again.
// Each arm starts from the system's few members and reaches the relationship
// by its downstream end (liveLinkTo), so a check never reads every row a
// service of many records has, whatever Postgres knows about the tables.
var systemOwnerSQL = `(` + liveLinkTo("downstream_system_id", "x.system_id") + `
	or exists (select 1 from membership_relationship m
		where m.downstream_system_id = x.system_id and m.upstream_component_id is not null and ` + liveLinkTo("downstream_component_id", "m.upstream_component_id") + `)
	or exists (select 1 from slot_fill ra join membership_relationship ram on ram.id = ra.membership_relationship_id
		where ra.system_id = x.system_id and ` + liveLinkTo("downstream_component_id", "ram.upstream_component_id") + `)
	or exists (select 1 from slot_fill ra join membership_relationship ram on ram.id = ra.membership_relationship_id
		where ra.system_id = x.system_id and ` + liveLinkTo("downstream_system_id", "ram.upstream_system_id") + `))`

// dropManagersWithoutRelationship removes, from every open firing and open
// alarm, each managing component with no live relationship to the component
// or system that owns it, or, for a system, to a member its rules read. One
// statement however many rows it moves, and it moves none when every managing
// service still has its relationship, which is nearly always: the partial
// indexes hold only the rows that name a service.
//
// Postgres prices the statement by every open firing and alarm it may check,
// far above what it costs, and with its default on it compiles (JIT) it first
// on every sweep: about 2 s on a small database, for a check that runs in a
// millisecond. So the statement runs with that off (noJIT).
func (p *PG) dropManagersWithoutRelationship(ctx context.Context) error {
	// comp is the owner test for a component's firing: a live row to it.
	comp := liveLinkTo("downstream_component_id", "x.component_id")
	// alarm's owner is a component or a system, never both.
	alarm := `(` + comp + ` or (x.system_id is not null and ` + systemOwnerSQL + `))`
	// moved is the managers of the row aliased x that live keeps, in order.
	moved := func(live string) string {
		return `array(select u.o from unnest(x.upstream_component_ids) with ordinality as u(o, n) where ` + live + ` order by u.n)`
	}
	// pick chooses the rows to change and locks them SKIP LOCKED: a row an
	// evaluation holds is left for the next sweep, so the sweep never waits on
	// one and cannot close a lock cycle with a batch that writes its own sets.
	pick := func(table, extra, live string) string {
		return `x.ctid in (select x.ctid from ` + table + ` x where x.upstream_component_ids <> '{}'` + extra + ` and exists (select 1 from unnest(x.upstream_component_ids) as u(o) where not ` +
			live + `) order by x.ctid for no key update skip locked)`
	}
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := noJIT(ctx, tx); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `with c as (
			update component_event_rule_firing x set upstream_component_ids = `+moved(comp)+`
			where `+pick("component_event_rule_firing", "", comp)+`
		), s as (
			update system_event_rule_firing x set upstream_component_ids = `+moved(systemOwnerSQL)+`
			where `+pick("system_event_rule_firing", "", systemOwnerSQL)+`
		), a as (
			update alarm x set upstream_component_ids = `+moved(alarm)+`
			where `+pick("alarm", " and x.cleared_at is null", alarm)+`
		) select 1`)
		return err
	})
	if err != nil {
		return fmt.Errorf("storage: drop managers that no longer manage: %w", err)
	}
	return nil
}

// managerSink collects, as a system rule's values are read, the managing
// component behind each one (#3633). A system rule decides over the values of
// its fill together, so its firing names every service that reported a value
// the fill read, not the ones whose value alone would fire it. Reads that
// build no firing leave no sink on the context and pay nothing for it.
type managerSink struct {
	// member is a component's managers by key and instance.
	member map[string]map[string]map[string]string
	// own is a system's by key: its own values, and a child system's.
	own map[string]map[string]string
}

type managerSinkKey struct{}

// withManagerSink puts a sink on ctx.
func withManagerSink(ctx context.Context) (context.Context, *managerSink) {
	s := &managerSink{member: map[string]map[string]map[string]string{}, own: map[string]map[string]string{}}
	return context.WithValue(ctx, managerSinkKey{}, s), s
}

func managersFrom(ctx context.Context) *managerSink {
	s, _ := ctx.Value(managerSinkKey{}).(*managerSink)
	return s
}

// noteMember records the manager of one value of a component. Safe on nil.
func (s *managerSink) noteMember(comp, key, instance, by string) {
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

// noteOwn records the manager of one value of a system. Safe on nil.
func (s *managerSink) noteOwn(system, key, by string) {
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
func (s *managerSink) of(b slotFill, j *rules.StandardEvaluator, systemID string) []string {
	if s == nil {
		return nil
	}
	var out []string
	props, metrics := memberKeysRead(j)
	keys := append(props, metrics...)
	for _, id := range b.valuedIDs() {
		for _, k := range keys {
			for _, by := range s.member[id][k] {
				out = addManager(out, by)
			}
			// A child system in a slot reads its own values.
			out = addManager(out, s.own[id][k])
		}
	}
	for _, x := range j.SystemReads() {
		out = addManager(out, s.own[systemID][x.Key])
	}
	return out
}

// setSystem records a system firing's new managers: with the batch's other
// writes when the transitions are held, else at once, on the firing and on its
// open alarm's copy.
func (p *PG) setSystemFiringManagers(ctx context.Context, tx pgx.Tx, r *SystemEventRule, systemID, identity string, managers []string) error {
	if tb := transitionsFrom(ctx); tb != nil {
		tb.setSys(r.ID, systemID, identity, managers)
		return nil
	}
	return writeSystemManagers(ctx, tx, []managerChange{{r.ID, systemID, identity, managers}})
}

// writeSystemManagers writes new managers on system firings and the open
// alarms they hold, one statement each however many there are; a row whose
// managers are already those is not written.
func writeSystemManagers(ctx context.Context, tx pgx.Tx, changes []managerChange) error {
	if len(changes) == 0 {
		return nil
	}
	rs, ss, is, os := make([]string, len(changes)), make([]string, len(changes)), make([]string, len(changes)), make([]string, len(changes))
	for i, c := range changes {
		rs[i], ss[i], is[i], os[i] = c.rule, c.owner, c.instance, managerArray(c.managers)
	}
	if _, err := tx.Exec(ctx, `update system_event_rule_firing f set upstream_component_ids = t.o::uuid[]
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[]) as t(r, s, i, o)
		where f.rule_id = t.r and f.system_id = t.s and f.identity = t.i and f.upstream_component_ids is distinct from t.o::uuid[]`, rs, ss, is, os); err != nil {
		return fmt.Errorf("storage: write the managers of %d system rule firings: %w", len(changes), err)
	}
	if _, err := tx.Exec(ctx, `update alarm a set upstream_component_ids = t.o::uuid[]
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[]) as t(r, s, i, o)
		where a.system_id = t.s and a.cleared_at is null and a.dedup_key = 'standard-rule:' || t.r::text || ':' || t.i
			and a.upstream_component_ids is distinct from t.o::uuid[]`, rs, ss, is, os); err != nil {
		return fmt.Errorf("storage: write the managers of %d system rule alarms: %w", len(changes), err)
	}
	return nil
}
