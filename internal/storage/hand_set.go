package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A value set by hand (#4549, ADR-4549): the newest declared row of a property
// on the owner's own instance "", unless it is the null a clear writes. Every
// rule reads it ahead of what was reported or calculated, as people do
// (ADR-3343), and setting or clearing it runs the rules that read it again.
// A declared row on a named instance (an endpoint's pinned key) is not one.

// handPropertySQL is the rows a rule's read picks an owner's value from: what
// was reported or calculated, and what was set by hand.
const handPropertySQL = `(p.provenance in ('observed', 'calculated') or p.provenance = 'declared' and p.instance = '')`

// handSetSQL is the value set by hand that stands on an owner, no row when none
// does: its owner_id and propertyColumns. col is the owner's column, the rest
// are SQL expressions. It is one probe of property_declared_idx or
// property_system_declared_idx.
func handSetSQL(col, owner, typeID string) string {
	return `select h.* from (select p.` + col + ` as owner_id, ` + propertyColumns + ` from property p
			where p.` + col + ` = ` + owner + ` and p.property_type_id = ` + typeID + ` and p.instance = '' and p.provenance = 'declared'
			order by p.id desc limit 1) h where h.value <> 'null'::jsonb`
}

// handFirstSQL is newestStandingSQL for what a rule reads: the value set by
// hand when one stands, else the newest row that still counts. newest holds
// rows of handPropertySQL.
func handFirstSQL(kind, newest string) string {
	return `select n.* from (` + newest + `) d cross join lateral (
		(select h.* from (` + handSetSQL(kind+"_id", "d.owner_id", "d.property_type_id") + `) h where d.instance = '')
		union all
		(select d.* where d.provenance <> 'declared' and ` + standsSQL("d", kind, "d.owner_id") + `)
		union all
		(` + standingRowSQL(kind, "", "") + `)
		limit 1) n`
}

// handSeriesSQL is wakeComponents' read of the values set by hand on the
// components $1: a series nothing reports is still one a rule reads, so a link
// change evaluates it again. read is whether a rule reads the series at s.
func handSeriesSQL(read string) string {
	return `select c.id::text, 'property', t.name, s.instance, h.source, h.ts, 0, coalesce(h.value #>> '{}', '')
		from unnest($1::uuid[]) c(id) cross join property_type_in_effect() t cross join (select ''::text as instance) s
		cross join lateral (` + handSetSQL("component_id", "c.id", "t.id") + `) h
		where ` + read
}

// handValue is one value set by hand, as text, and when it was set.
type handValue struct {
	value string
	at    time.Time
}

// handValues reads the values set by hand on components of the keys given, by
// component and key, one probe a component and key (handSetSQL), however often
// each was set. A nil components reads every component's.
func handValues(ctx context.Context, q txQuerier, components, keys []string) (map[string]map[string]handValue, error) {
	rows, err := q.Query(ctx, `select c.id::text, t.name, h.value #>> '{}', h.ts
		from (select distinct u.id from unnest(coalesce($1::uuid[], array(select id from component))) u(id)) c
		cross join property_type_in_effect() t
		cross join lateral (`+handSetSQL("component_id", "c.id", "t.id")+`) h
		where t.name = any($2::text[])
		order by 1, 2`, components, keys)
	if err != nil {
		return nil, fmt.Errorf("storage: values set by hand: %w", err)
	}
	out := map[string]map[string]handValue{}
	var comp, key string
	var v handValue
	if _, err := pgx.ForEachRow(rows, []any{&comp, &key, &v.value, &v.at}, func() error {
		if out[comp] == nil {
			out[comp] = map[string]handValue{}
		}
		out[comp][key] = v
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: values set by hand: %w", err)
	}
	return out, nil
}

// plannedKey marks the write of a plan, whose components are new and many.
type plannedKey struct{}

// handChange is the change a set or a clear of a property makes, and false for
// an owner no rule reads (a location, an outpost).
func handChange(ownerKind, ownerID, property, instance string) (dataChange, bool) {
	c := dataChange{kind: changedByHand, property: property}
	switch ownerKind {
	case rules.OwnerComponent:
		c.components = []string{ownerID}
	case rules.OwnerSystem:
		c.systems = []string{ownerID}
	default:
		return c, false
	}
	return c, instance == ""
}

// holdHandRules takes the rows of the event rules a hand-set value's change
// evaluates, before the calc marks, in the order every evaluation takes them.
func holdHandRules(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	if len(c.components) == 0 {
		return nil
	}
	_, err := loadEventRules(ctx, tx, []string{c.property})
	return err
}

// rerunHandCalcs marks the calc rules that read the key, as a landing does.
func rerunHandCalcs(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	marks := newCalcMarks()
	for _, id := range c.components {
		marks.add(rules.OwnerComponent, id, rules.LaneProperty, c.property)
	}
	for _, id := range c.systems {
		marks.add(rules.OwnerSystem, id, rules.LaneProperty, c.property)
	}
	return p.markCalcPending(ctx, tx, marks, "")
}

// rerunHandSystems marks due the systems whose rules read the key on the owner:
// the systems a component or system is in, and a system itself.
func rerunHandSystems(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	rows, err := tx.Query(ctx, `with s(id) as (
			select downstream_system_id from membership_relationship
				where upstream_component_id = any($1::uuid[]) or upstream_system_id = any($2::uuid[])
			union select f.system_id from manages_relationship l join slot_fill f on f.manages_relationship_id = l.id
				where l.upstream_component_id = any($1::uuid[]) and l.ended_at is null
			union select unnest($2::uuid[]))
		select sy.id::text from s join system sy on sy.id = s.id
		where exists (select 1 from system_event_rule_read rr join system_event_rule_binding b on b.rule_id = rr.rule_id
			where rr.key = $3 and (b.platform or b.system_id = sy.id or b.standard_id = sy.standard_id))
		order by 1`, c.components, c.systems, c.property)
	if err != nil {
		return fmt.Errorf("storage: systems that read %s: %w", c.property, err)
	}
	systems, err := scanNames(rows, "systems that read a value")
	if err != nil {
		return err
	}
	return p.markSystemsChanged(ctx, tx, systems...)
}

// rerunHandEvents evaluates the component event rules that read the key, in the
// write's transaction, on what is there now: the value set by hand, else what
// is reported. A rule left with nothing lets go of what it holds.
func rerunHandEvents(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	if len(c.components) == 0 {
		return nil
	}
	byKey, err := loadEventRules(ctx, tx, []string{c.property})
	if err != nil {
		return err
	}
	m := newRuleMatcher(p, byKey)
	ctx, done := beginEval(ctx, EvalComponentEvent)
	defer done()
	for _, comp := range c.components {
		o, err := m.ownerFacts(ctx, tx, comp)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		var bound []EventRule
		var locks []string
		for _, rule := range byKey[c.property] {
			if rule.SampleLane != rules.LaneProperty {
				continue
			}
			if r, on := m.bound(rule, o, ""); on {
				bound = append(bound, r)
				locks = append(locks, ruleSeriesLockKey(r.ID, comp, ""))
			}
		}
		if len(bound) == 0 {
			continue
		}
		// A plan creates many components in one write, and a lock held for each
		// rule of each would fill Postgres' lock table: they look after it
		// (createPlannedComponentTx).
		if planned, _ := ctx.Value(plannedKey{}).(bool); planned {
			if _, err := tx.Exec(ctx, `insert into record_value_move (lane, component_id) select 'rules', $1::uuid
				where not exists (select 1 from record_value_move m where m.lane = 'rules' and coalesce(m.component_id, m.system_id) = $1::uuid)`, comp); err != nil {
				return fmt.Errorf("storage: write down a planned component's rules: %w", err)
			}
			continue
		}
		// All the series locks first: judging one takes health locks, which
		// come after them (locking.go).
		if err := lockSeriesKeys(ctx, tx, locks); err != nil {
			return err
		}
		for _, r := range bound {
			evalRuleCountedOn(ctx, r.ID, c.property)
			if _, err := p.judgeSeriesTx(ctx, tx, "", r, o, "", true, clearCause{}); err != nil {
				return err
			}
		}
	}
	return nil
}

// noteHandSet strikes the note that the value was removed: there is one again.
func noteHandSet(ctx context.Context, tx pgx.Tx, ownerID, propertyTypeID string) error {
	if _, err := tx.Exec(ctx, `delete from value_lost where owner_id = $1::uuid and type_id = $2::uuid and instance = '' and ended_through is null`,
		ownerID, propertyTypeID); err != nil {
		return fmt.Errorf("storage: strike a removed value: %w", err)
	}
	return nil
}

// noteHandCleared notes a removed value (value_lost, #4369) when a clear leaves
// the property with nothing reported or calculated, so a system or calc rule is
// evaluated on what is left rather than waiting for a value that is not coming.
func noteHandCleared(ctx context.Context, tx pgx.Tx, kind, ownerID, propertyTypeID string) error {
	live := ""
	args := []any{ownerID, propertyTypeID}
	if kind == rules.OwnerComponent {
		live = liveRowSQL("$3::text[]", "$4::text[]")
		args = append(args, transportNames(), nativeKeys())
	}
	if err := lockLostValues(ctx, tx, ownerID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `insert into value_lost (`+kind+`_id, property_type_id, instance, said_at)
		select d.owner_id, d.property_type_id, d.instance, clock_timestamp()
		from (select $1::uuid as owner_id, $2::uuid as property_type_id, ''::text as instance) d
		where not exists (`+standingRowSQL(kind, "", live)+`)
		on conflict (owner_id, type_id, instance) do update set said_at = excluded.said_at, lost_at = 'infinity'`, args...); err != nil {
		return fmt.Errorf("storage: note a value cleared: %w", err)
	}
	return nil
}

// settleHandCleared sets when the cleared value was removed, once the clear has
// committed, as settleLost does for a link's end. A failure is said and costs
// little: an unsettled removal still counts as one.
func (p *PG) settleHandCleared(ctx context.Context, ownerID, propertyTypeID string) {
	if err := p.sampleWrite(ctx, "settle a cleared value", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `update value_lost set lost_at = greatest(clock_timestamp(), said_at)
			where owner_id = $1::uuid and type_id = $2::uuid and instance = '' and lost_at = 'infinity'`, ownerID, propertyTypeID)
		return err
	}); err != nil {
		slog.Warn("a cleared value could not be settled", "facility", "rules", "error", err.Error())
	}
}

// handSet is the value set by hand a rule reads on a component, and whether one
// stands: from what the batch read, else asked under the rule's series lock.
func (e *ruleEvaluator) handSet(ctx context.Context, tx pgx.Tx, ruleID, componentID, key string) (handValue, bool, error) {
	byComp := e.hand
	if byComp == nil {
		if err := lockAdvisory(ctx, tx, ruleSeriesLockKey(ruleID, componentID, "")); err != nil {
			return handValue{}, false, err
		}
		var err error
		if byComp, err = handValues(ctx, tx, []string{componentID}, []string{key}); err != nil {
			return handValue{}, false, err
		}
	}
	v, set := byComp[componentID][key]
	return v, set, nil
}

// withHandSet puts the value set by hand in place of what was reported for each
// component that has one (newestSamplesOn), in component order.
func withHandSet(ctx context.Context, tx pgx.Tx, reported []seriesSample, key, componentID string) ([]seriesSample, error) {
	var on []string
	if componentID != "" {
		on = []string{componentID}
	}
	hand, err := handValues(ctx, tx, on, []string{key})
	if err != nil || len(hand) == 0 {
		return reported, err
	}
	out := slices.DeleteFunc(reported, func(s seriesSample) bool {
		_, set := hand[s.component][key]
		return set && s.instance == ""
	})
	for _, comp := range slices.Sorted(maps.Keys(hand)) {
		out = append(out, seriesSample{component: comp, value: hand[comp][key].value})
	}
	slices.SortStableFunc(out, func(a, b seriesSample) int {
		return cmp.Or(cmp.Compare(a.component, b.component), cmp.Compare(a.instance, b.instance))
	})
	return out, nil
}
