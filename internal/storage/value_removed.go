package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// What a rule needs to know of the values that were removed (value_lost, #4369): a
// link ended, or a service was deleted, and nothing gives the value now. The rule is
// evaluated on what is left (internal/rules/left.go). A value that is missing for any
// other reason has no row here, and the rule waits for it.

// removedValue is one value that was removed, and when.
type removedValue struct {
	at     time.Time
	typeID string
}

// removedValues is what was removed, by owner (a component or a system), key and
// instance.
type removedValues map[string]map[string]map[string]removedValue

// removedOn is removedValues as one system's rules read them.
type removedOn struct {
	system string
	values removedValues
}

func (r removedValues) on(system string) removedOn { return removedOn{system, r} }

// of is the keys an owner lost the value of that names no instance, which is the one a
// list or the system reads, nil when none.
func (r removedOn) of(owner string) map[string]bool {
	if len(r.values[owner]) == 0 {
		return nil
	}
	out := map[string]bool{}
	for k, at := range r.values[owner] {
		if _, ok := at[""]; ok {
			out[k] = true
		}
	}
	return out
}

// instances is what an owner lost, by key and instance, nil when nothing.
func (r removedOn) instances(owner string) map[string]map[string]bool {
	if len(r.values[owner]) == 0 {
		return nil
	}
	out := map[string]map[string]bool{}
	for k, at := range r.values[owner] {
		out[k] = map[string]bool{}
		for i := range at {
			out[k][i] = true
		}
	}
	return out
}

// newest is when the last of the values a fill reads and does not have was removed,
// zero when none was.
func (r removedOn) newest(b slotFill, j *rules.StandardEvaluator) time.Time {
	var at time.Time
	if len(r.values) == 0 {
		return at
	}
	add := func(owner, key, instance string, has bool) {
		if v, ok := r.values[owner][key][instance]; ok && !has && v.at.After(at) {
			at = v.at
		}
	}
	for _, x := range j.SystemReads() {
		_, has := b.fill.System[x.Key]
		add(r.system, x.Key, "", has)
	}
	for _, x := range j.Reads() {
		for _, i := range j.RemovedOf(b.fill, x) {
			add(b.members[x.Slot].componentID, x.Key, i, false)
		}
	}
	for _, m := range b.listed {
		for _, k := range append(readKeys(j.ListReads(), m.slot), readKeys(j.MemberReads(), "")...) {
			_, has := m.values[k]
			add(m.componentID, k, "", has)
		}
	}
	return at
}

// notSettled is when a value was removed whose rules have not looked again yet: later
// than anything a rule can have taken hold at.
var notSettled = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// removedOf reads which of the types, by name or by id, each owner lost. Most
// installs have few or none, and it starts from those rows.
func removedOf(ctx context.Context, q querier, owners, keys, typeIDs []string) (removedValues, error) {
	if len(owners) == 0 || len(keys)+len(typeIDs) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `select v.owner_id::text, t.name, v.instance, v.type_id::text, isfinite(v.lost_at), case when isfinite(v.lost_at) then v.lost_at else now() end
		from value_lost v cross join lateral (select coalesce((select m.name from metric_type m where m.id = v.metric_type_id),
			(select p.name from property_type p where p.id = v.property_type_id)) as name) t
		where v.owner_id = any($1::uuid[]) and v.lost_at > '-infinity' and (t.name = any($2::text[]) or v.type_id = any($3::uuid[]))`, owners, keys, typeIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: read which values were removed: %w", err)
	}
	defer rows.Close()
	out := removedValues{}
	for rows.Next() {
		var owner, key, instance string
		var v removedValue
		var settled bool
		if err := rows.Scan(&owner, &key, &instance, &v.typeID, &settled, &v.at); err != nil {
			return nil, err
		}
		if !settled {
			v.at = notSettled
		}
		if out[owner] == nil {
			out[owner] = map[string]map[string]removedValue{}
		}
		if out[owner][key] == nil {
			out[owner][key] = map[string]removedValue{}
		}
		out[owner][key][instance] = v
	}
	return out, rows.Err()
}

// removedFrom reads what was removed of all that the rules of some systems read, on
// the systems and on their members.
func (p *PG) removedFrom(ctx context.Context, q querier, systems []string, evaluated map[string][]evaluatedRule, slots map[string]map[string]*ruleSlot) (removedValues, error) {
	owners, keys := map[string]bool{}, map[string]bool{}
	for _, id := range systems {
		owners[id] = true
		for _, r := range evaluated[id] {
			for _, rs := range [][]rules.SlotRead{r.evaluate.Reads(), r.evaluate.ListReads(), r.evaluate.MemberReads(), r.evaluate.SystemReads()} {
				for _, x := range rs {
					keys[x.Key] = true
				}
			}
		}
		for _, s := range slots[id] {
			for _, m := range s.members {
				owners[m.componentID] = true
			}
		}
	}
	return removedOf(ctx, q, sortedKeys(owners), sortedKeys(keys), nil)
}

// addValues adds the values one rule read to those others did.
func addValues(to, from map[string]map[string]map[string]string) {
	for owner, keys := range from {
		if to[owner] == nil {
			to[owner] = map[string]map[string]string{}
		}
		for key, at := range keys {
			if to[owner][key] == nil {
				to[owner][key] = make(map[string]string, len(at))
			}
			maps.Copy(to[owner][key], at)
		}
	}
}

// ownInstances is a system's own values as its members' are held: by instance.
func ownInstances(own map[string]string) map[string]map[string]string {
	out := make(map[string]map[string]string, len(own))
	for k, v := range own {
		out[k] = map[string]string{"": v}
	}
	return out
}

// takeBack strikes what was removed and has a value again, from whatever gives it.
// Else a value that goes missing later, for a reason that is no link's, would still
// be taken for removed. has is the values read, by owner, key and instance.
func takeBack(ctx context.Context, tx pgx.Tx, removed removedValues, has map[string]map[string]map[string]string) error {
	var owners, types, instances []string
	var at []time.Time
	for owner, keys := range removed {
		for key, vs := range keys {
			for i, v := range vs {
				// One not settled yet was lost after what was read here.
				if _, ok := has[owner][key][i]; ok && v.at != notSettled {
					owners, types, instances, at = append(owners, owner), append(types, v.typeID), append(instances, i), append(at, v.at)
				}
			}
		}
	}
	return takeBackTypes(ctx, tx, owners, types, instances, at)
}

// takeBackTypes is takeBack by type id. A row another write changed since, or holds,
// is left as it is: a link that ends now says so itself. A calculated value that is
// over keeps its row, which says so of the old one.
func takeBackTypes(ctx context.Context, tx pgx.Tx, owners, types, instances []string, at []time.Time) error {
	if len(owners) == 0 {
		return nil
	}
	const back = `with back as (select v.owner_id, v.type_id, v.instance from value_lost v
			join unnest($1::uuid[], $2::uuid[], $3::text[], $4::timestamptz[]) k(o, t, i, at) on v.owner_id = k.o and v.type_id = k.t and v.instance = k.i and v.lost_at = k.at
			order by 1, 2, 3 for update of v skip locked)`
	for _, sql := range []string{
		back + ` delete from value_lost v using back b where v.owner_id = b.owner_id and v.type_id = b.type_id and v.instance = b.instance and v.ended_through is null`,
		back + ` update value_lost v set lost_at = '-infinity' from back b where v.owner_id = b.owner_id and v.type_id = b.type_id and v.instance = b.instance and v.ended_through is not null`,
	} {
		if _, err := tx.Exec(ctx, sql, owners, types, instances, at); err != nil {
			return fmt.Errorf("storage: take back a removed value: %w", err)
		}
	}
	return nil
}

// standsOnWhatIsLeft settles what a value's removal means for what a rule holds on a
// fill. Decided to fire on what is left, or held by its clear, it is written down as
// standing without the value, so it clears later as any other does. Decided to clear for want of a value
// removed since it was last known to stand, it ends with the link (ends is true).
func (p *PG) standsOnWhatIsLeft(ctx context.Context, tx pgx.Tx, sys ownerRef, r evaluatedRule, b slotFill, identity string, h heldFill, action rules.Action, needed bool) (ends bool, err error) {
	if b.lostAt.IsZero() || h.alarmID == "" && !h.firing || b.lostAt.Before(h.stoodAt) {
		return false, nil
	}
	if action == rules.Clear {
		return needed, nil
	}
	if !h.firing {
		return false, nil
	}
	var after *time.Time // a value may be stamped a little ahead of the clock
	if b.lostAt != notSettled {
		after = &b.lostAt
	}
	if _, err := tx.Exec(ctx, `update system_event_rule_firing set kept_at = greatest(clock_timestamp(), $4) + interval '1 microsecond'
		where rule_id = $1::uuid and system_id = $2::uuid and identity = $3`, r.ID, sys.ID, identity, after); err != nil {
		return false, fmt.Errorf("storage: note what a rule still stands on: %w", err)
	}
	return false, nil
}

// hadValuesOf is hadValues by the name of the key, of each at no instance.
func hadValuesOf(ctx context.Context, q querier, quiet []rules.MemberKey) (bool, error) {
	if len(quiet) == 0 {
		return false, nil
	}
	ids, keys := make([]string, len(quiet)), make([]string, len(quiet))
	for i, k := range quiet {
		ids[i], keys[i] = k.ID, k.Key
	}
	rows, err := q.Query(ctx, `select k.id, t.id::text from unnest($1::text[], $2::text[]) k(id, key)
		join (select id, name from metric_type_in_effect() union all select id, name from property_type_in_effect()) t on t.name = k.key`, ids, keys)
	if err != nil {
		return false, fmt.Errorf("storage: read the types of values that are missing: %w", err)
	}
	var ask goneAsk
	var id, typ string
	if _, err := pgx.ForEachRow(rows, []any{&id, &typ}, func() error {
		ask.one(id, typ, "")
		return nil
	}); err != nil {
		return false, fmt.Errorf("storage: read the types of values that are missing: %w", err)
	}
	return hadValues(ctx, q, ask)
}

// goneAsk is what hadValues is asked: of an owner and a type, one instance, or any but
// those it has now or lost to a removal.
type goneAsk struct {
	owners, types, instances []string
	whole                    []bool
	but                      []string // each a JSON list
}

func (a *goneAsk) one(owner, typ, instance string) { a.add(owner, typ, instance, false, nil) }

func (a *goneAsk) any(owner, typ string, but []string) { a.add(owner, typ, "", true, but) }

func (a *goneAsk) add(owner, typ, instance string, whole bool, but []string) {
	a.owners, a.types, a.instances, a.whole = append(a.owners, owner), append(a.types, typ), append(a.instances, instance), append(a.whole, whole)
	list, _ := json.Marshal(append([]string{}, but...)) // strings always marshal
	a.but = append(a.but, string(list))
}

// hadValues is whether any value asked of was ever there. None is now, which no removal
// explains, so it went missing. An owner that never had one is missing nothing. Each is
// a probe or two of its own series, and one more for each instance of the type.
func hadValues(ctx context.Context, q querier, ask goneAsk) (had bool, err error) {
	if len(ask.owners) == 0 {
		return false, nil
	}
	walk := func(kind string) string {
		of := `x.` + kind + `_id = k.owner and x.property_type_id = k.type`
		return `exists (with recursive inst(instance) as (
				(select x.instance from property x where ` + of + ` and (k.whole or x.instance = k.instance) order by x.instance limit 1)
				union all
				select (select x.instance from property x where ` + of + ` and x.instance > inst.instance order by x.instance limit 1)
					from inst where inst.instance is not null and k.whole)
			select 1 from inst i where i.instance is not null and not k.but ? i.instance and (select x.id from property x where ` + of + `
				and x.instance = i.instance and x.provenance in ('observed', 'calculated') order by x.ts desc limit 1) is not null)`
	}
	err = q.QueryRow(ctx, `select exists (select 1 from (select owner, type, instance, whole, but::jsonb as but
			from unnest($1::uuid[], $2::uuid[], $3::text[], $4::bool[], $5::text[]) u(owner, type, instance, whole, but)) k
		where exists (select 1 from metric_series s where s.owner_id = k.owner and s.metric_type_id = k.type and (k.whole or s.instance = k.instance)
				and not k.but ? s.instance and s.provenance in ('observed', 'calculated'))
			or `+walk(rules.OwnerComponent)+` or `+walk(rules.OwnerSystem)+`)`, ask.owners, ask.types, ask.instances, ask.whole, ask.but).Scan(&had)
	if err != nil {
		return false, fmt.Errorf("storage: read whether a missing value was ever there: %w", err)
	}
	return had, nil
}

// calcRemoved is what was removed of the inputs a calc rule reads on its members, by
// member and by key id, since that is what an input is told by. A batch read it for
// all its owners at once.
func calcRemoved(ctx context.Context, tx pgx.Tx, members []calcMember, typed []rules.TypedInput) (removedValues, error) {
	if pf := calcPrefetchFrom(ctx); pf != nil {
		return pf.removed.of(members), nil
	}
	ids := make([]string, len(members))
	for i, m := range members {
		ids[i] = m.id
	}
	return removedInputs(ctx, tx, ids, typed)
}

func removedInputs(ctx context.Context, tx pgx.Tx, members []string, typed []rules.TypedInput) (removedValues, error) {
	var types []string
	for _, in := range typed {
		if !in.Folded() {
			types = append(types, in.KeyID)
		}
	}
	byName, err := removedOf(ctx, tx, members, nil, types)
	if err != nil {
		return nil, err
	}
	out := removedValues{}
	for owner, keys := range byName {
		out[owner] = map[string]map[string]removedValue{}
		for _, at := range keys {
			for _, v := range at { // all of one type
				out[owner][v.typeID] = at
				break
			}
		}
	}
	return out, nil
}

// of is what was removed of some members alone.
func (r removedValues) of(members []calcMember) removedValues {
	out := removedValues{}
	for _, m := range members {
		if v, ok := r[m.id]; ok {
			out[m.id] = v
		}
	}
	return out
}

// lost is the instances an input reads that an owner lost: the one it names, or any.
func (r removedValues) lost(owner string, in rules.TypedInput) []string {
	if _, ok := r[owner][in.KeyID][in.Instance]; in.Instance != "" {
		if ok {
			return []string{in.Instance}
		}
		return nil
	}
	return slices.Sorted(maps.Keys(r[owner][in.KeyID]))
}

// calcBefore is what a calc rule's last computation on an owner knew: when it was,
// which inputs had no value because it was removed, and which components gave each
// input its value (fedBy, a system's rule only). known is false when there was
// none, or it did not get that far.
type calcBefore struct {
	at      time.Time
	removed []string
	fedBy   map[string][]string
	known   bool
}

// explains is whether what an owner lost of an input is why the input has no value now.
// It is when the loss is no older than the last computation, or that one had already found
// the input gone. Else the input had a value left after the loss, from another instance
// or another component, and what became of that is another matter.
func (b calcBefore) explains(removed removedValues, owner string, in rules.TypedInput) bool {
	lost := removed.lost(owner, in)
	if len(lost) == 0 || !b.known || slices.Contains(b.removed, in.Name()) {
		return len(lost) > 0
	}
	return slices.ContainsFunc(lost, func(i string) bool { return !removed[owner][in.KeyID][i].at.Before(b.at) })
}

// calcStateBefore is what the rule's last computation on an owner knew. A batch read it for all
// its owners at once.
func calcStateBefore(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner) (calcBefore, error) {
	if r.candidate {
		return calcBefore{}, nil
	}
	if pf := calcPrefetchFrom(ctx); pf != nil {
		return pf.before[owner.id], nil
	}
	got, err := calcStatesBefore(ctx, tx, calcTierOf(owner.kind), r.ID, []string{owner.id})
	return got[owner.id], err
}

// calcStatesBefore is calcStateBefore by owner, with an entry for each the rule has a state on.
func calcStatesBefore(ctx context.Context, tx pgx.Tx, t calcTier, rule string, owners []string) (map[string]calcBefore, error) {
	rows, err := tx.Query(ctx, `select `+t.ownerCol+`::text, computed_at, removed, fed_by from `+t.state+` where rule_id = $1::uuid and `+t.ownerCol+` = any($2::uuid[])`, rule, owners)
	if err != nil {
		return nil, fmt.Errorf("storage: read calc states: %w", err)
	}
	defer rows.Close()
	out := map[string]calcBefore{}
	for rows.Next() {
		var o string
		var b calcBefore
		if err := rows.Scan(&o, &b.at, &b.removed, &b.fedBy); err != nil {
			return nil, fmt.Errorf("storage: read calc states: %w", err)
		}
		b.known = b.removed != nil
		out[o] = b
	}
	return out, rows.Err()
}

// feederLeft is whether a system's input with no value lost it to a component that
// left (#4546): one of those that gave it is no longer read, and none of those read
// now ever had it, whatever a link took from them. One that had it and says nothing
// now still gives it, and the rule waits for it.
func feederLeft(ctx context.Context, q querier, fed []string, members []calcMember, in rules.TypedInput, removed removedValues) (bool, error) {
	read := map[string]bool{}
	for _, m := range members {
		read[m.id] = true
	}
	if !slices.ContainsFunc(fed, func(id string) bool { return !read[id] }) {
		return false, nil
	}
	var ask goneAsk
	for _, m := range members {
		lost := removed.lost(m.id, in)
		switch {
		case in.Instance == "":
			ask.any(m.id, in.KeyID, lost)
		case len(lost) == 0:
			ask.one(m.id, in.KeyID, in.Instance)
		}
	}
	had, err := hadValues(ctx, q, ask)
	return !had, err
}
