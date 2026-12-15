package storage

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/health"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Health, resolved and recorded. This file is the I/O half of the rollup: it
// resolves the inputs the pure verdict function needs (internal/health), then
// records the answer as a TRANSITION.
//
// Two rules carry the whole design.
//
// Transition-only recording. Health lands in property, the same
// transition-only substrate the reachability strip reads: a row is written only
// when the value differs from the last one recorded for that owner. The history
// is therefore transitions and only transitions, which is what makes "when did this break"
// answerable weeks later. Writing a row per recompute would bury the transitions in
// samples and answer a different question.
//
// Recompute at the write, inside the caller's transaction. Every mutation that
// can change health recomputes the affected chain before it commits: raising or
// clearing an alarm, staffing or unstaffing a slot, declaring or withdrawing one,
// creating a system, and changing the standard it conforms to or the location it
// sits in. A component's own health is now purely its active alarms (#626),
// so a product swap or a capability fact no longer belongs to that list. The
// alternative, RECORDING on read, would stamp every transition at the moment
// somebody opened a page, which is precisely the inaccuracy the record exists to
// avoid.
//
// A missing trigger is therefore a hole in the history, and it used to be a hole
// in the answer too: the reads served the last recorded value, so an entity no
// write had touched yet read healthy no matter what its slots said. The reads now
// COMPUTE the verdict they serve from the same rows they show (see SystemHealth
// and LocationHealth) without recording anything, so an incomplete trigger set can
// cost a transition in the history but can never make a report contradict itself.
//
// One owner at a time. Both rules above are compare-then-act: read what the slots
// say, compare it with the last recorded value, write only on a difference. Two
// transactions doing that at once for the same owner each read a state the other
// was about to change, so both could conclude they were recording a transition (two
// consecutive identical rows, which is not a transition) or neither could (a real
// transition, silently missing). Two alarms in one room is an ordinary minute in
// a fleet, so this is not a corner. Every recompute therefore takes a
// transaction-scoped advisory lock on the owner BEFORE it resolves that owner's
// inputs, and holds it to commit: the whole resolve-compare-write sequence is
// serialized per owner, and the loser recomputes over the winner's committed
// state instead of over a snapshot that predates it. See lockHealthOwner.

// healthKey is the property sample key carrying a rolled-up verdict. There is
// one series per owner and no instance dimension: an entity has exactly one
// health. Deliberately so (ADR-0456): every other provenance's instance names
// which of several values a row is, and health has only ever one, so no
// writer or reader should give it an instance.
const healthKey = rules.HealthKey

// healthRule names the producer in the recorded row's lineage. provenance
// 'calculated' requires a non-null source_rule (and a null event_id), so
// this constant is what satisfies property's lineage CHECK.
const healthRule = "health-rollup"

// txQuerier is the surface the recompute needs from its caller's transaction.
// Both pgx.Tx and the pool satisfy it, so the recompute runs inside the write
// that triggered it and, in a read path, straight on the pool.
type txQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// HealthReport answers "what is this entity's health, and why". Verdict is
// derived from the very evidence the report carries (the slots for a system, the
// systems for a location), so the two halves can never contradict each other: a
// report that says healthy beside an impaired outage slot is worse than no report.
// Deriving it is a pure computation over rows the read already loaded, so it
// writes nothing and cannot invent a transition. Transitions stay the recorded
// transitions, which is a different question ("when did this change") and the one the
// record exists to answer.
type HealthReport struct {
	OwnerKind   string
	OwnerID     string
	Verdict     string
	Slots       []HealthSlot   // system reports: the slots that contributed
	Systems     []HealthSystem // location reports: the systems beneath it
	Transitions []HealthTransition
	// CarriedIn is the verdict in force when the range opened (#2425): the
	// last recorded transition before an explicit Since, empty when the range has no
	// Since or nothing was recorded before it. A timeline draws the stretch
	// before the first transition in range from it.
	CarriedIn string
	// FirstRecorded is when the owner's health was first recorded (nil if
	// never): how long it has been watched, whatever the range.
	FirstRecorded *time.Time
	// Reason (system reports) is the verdict in words, computed by
	// health.SystemReason from the same slots as the verdict: the slots behind
	// it, worst first. It never names a member outside a slot (ADR-2459).
	Reason string
	// Members (system reports) is every component bound into the system with
	// its own health, its open alarms, and the slot it fills, so a reader sees
	// every alarm in the system, the ones that move nothing above their
	// component included (#2459).
	Members []HealthMember
	// Cause is why the verdict is what it is (#3102, ADR-2895): "impacted"
	// when every alarm pulling the owner down is a consequence of an upstream
	// outage, "own" otherwise, "" when healthy. RootAlarmID is the earliest
	// root it sits under, impacted or mixed, its component beside it; the
	// API names it only within the reader's component read.
	Cause             string
	RootAlarmID       string
	RootComponentID   string
	RootComponentName string
	// Alarms (system reports) are the system's own open alarms (#3204,
	// ADR-3200): a standard rule's evaluations over its slots together, each
	// naming its slots and the members it evaluated within the reader's
	// component read. They move the health state beside the slots.
	Alarms []Alarm
}

// HealthMember is one member of a system as its health report carries it.
// OutsideSlot is true when it fills no slot in this system: its alarms are
// shown on the system and move nothing above the component (ADR-2459).
type HealthMember struct {
	// Kind is what the member is: a component, or a child system filling a
	// slot that holds systems (#3657).
	Kind        string
	Name        string
	ID          string
	Health      string
	OutsideSlot bool
	// Slot is the name of the slot the member fills here; empty when
	// OutsideSlot.
	Slot   string
	Alarms []Alarm
}

// HealthSlot is one contributing slot, with the causing chain when it is
// impaired. Down and Alarms are what turn a verdict into something an
// operator can act on: which assigned components are not occupying their
// slot, and the alarms that took them down. A satisfied slot carries
// neither, and a slot that is merely short-staffed (nobody down, just nobody
// assigned) carries Down empty too.
//
// Choice, Alternate and Active are the #626 grouping, carried onto the
// report so a consumer can group what the verdict already groups: Choice
// and Alternate are empty for an unconditional slot (it always counts), and
// Active is true for every unconditional slot but only for the slots of a
// choice's currently-winning alternate (internal/health.Choice.Active).
// Without this, the verdict and the slot list can read as contradicting
// each other: a satisfied all-in-one alternate reads healthy while the
// same report lists its unbuilt component-system alternate's slots as
// impaired, with nothing to say those slots are not the reason.
type HealthSlot struct {
	Name       string
	Label      string
	Impact     string
	Quorum     int
	Satisfying int
	Short      int // how many more occupants the slot needs to reach quorum
	Spare      int // how many occupants the slot has beyond quorum
	Impaired   bool
	AssignedTo []string
	Hidden     int      // assignees the caller may not read: counted, never named (#3033)
	Down       []string // assignees in outage: components, or child systems in a slot that holds them
	Alarms     []Alarm  // the active alarms on those down assignees
	Choice     string   // the choice this slot belongs to; empty when unconditional
	Alternate  string   // the alternate within Choice; empty when unconditional
	Active     bool     // true for an unconditional slot, or a slot in its choice's active alternate
}

// HealthSystem is one system under a location, with its recorded verdict. It is
// the location report's drill-down: the system health read explains the rest.
type HealthSystem struct {
	ID      string
	Name    string
	Label   string
	Verdict string
	// Path is the system's dotted address, the unique handle GET /systems/{name}
	// resolves: Name alone repeats across rooms (#1775). Location is the dotted
	// path of the location the system is placed at, empty for an unplaced one.
	Path     string
	Location string
}

// HealthRange is the range a health read takes: the same HistoryRange every
// windowed history read shares.
type HealthRange = HistoryRange

// HealthTransition is one recorded transition: the moment the verdict changed and what
// it changed to.
type HealthTransition struct {
	TS    time.Time
	Value string
	// The cause recorded with it (#3102): own or impacted, "" for healthy
	// or a row recorded before causes were; and the root it names.
	Cause             string
	RootAlarmID       string
	RootComponentID   string
	RootComponentName string
}

// resolvedSlot is a system's slot with everything both the verdict and the report
// need: the declaration and who fills it, each with its own current verdict.
type resolvedSlot struct {
	ID       string
	Name     string
	Label    string
	Quorum   int
	Impact   string
	Assigned []health.Component
	// AssignedIDs is Assigned's own component id, index for index: the pure
	// health.Component the rollup and the report both consume carries only a
	// Name (display), so a caller that needs to look a specific assignee back
	// up unambiguously (explainSlot's active-alarm read) takes the id from
	// here rather than the name Assigned carries, which #627 no longer
	// guarantees is unique.
	AssignedIDs []string
	// AssignedChild says, index for index, which assignees are child systems
	// (#3657): a child is read by the system read, not the component read.
	AssignedChild []bool
	// ChoiceID, ChoiceName, AlternateID, AlternateName and AlternatePos are
	// set when this slot joins one alternate of a choice (#626); nil means
	// unconditional (system_slot.alternate_id is NULL), always folded
	// directly rather than grouped. splitHealthSlots is what turns these
	// back into health.SystemValueWith's shape.
	ChoiceID      *string
	ChoiceName    *string
	AlternateID   *string
	AlternateName *string
	AlternatePos  *int
}

// RecomputeHealth recomputes and records the health chain a component sits in:
// the component itself, every system it staffs, and every location over those
// systems. It runs inside the caller's transaction, so the verdict commits with
// the write that caused it or not at all. componentRef is a reference (name or
// uuid, ADR-0062): resolved once here, before it ever reaches recomputeChain, so
// nothing downstream re-derives the id from a name that might no longer be
// unique (#627).
func (p *PG) RecomputeHealth(ctx context.Context, q txQuerier, componentRef string) error {
	c, err := scopedByName(ctx, q, componentConfig, componentRef)
	if err != nil {
		return err
	}
	return p.recomputeChain(ctx, q, []ownerRef{{ID: c.ID, Name: c.Name}}, nil, nil)
}

// ownerRef pairs a health owner's id with its name. Every internal query in
// this file binds the id, including recordHealth and healthTransitions:
// ownerArcExprN's component/system/location branch binds directly ($N::uuid,
// fixed to do so in the round that closed the collection ingest path), so
// nothing downstream re-derives an id from a name that #627 no longer
// guarantees is unique. Name is not currently read anywhere; it survives on
// the type because every construction site already has the row in hand
// (resolving the id pulls the name along for free) except one that used to
// pay for a lookup solely to populate it (systemConfig.afterDelete, since
// fixed to leave it unset). Kept rather than dropped so a future health-report
// read that wants a label without a second lookup has it; if that
// stays untrue, cut the field.
type ownerRef struct {
	ID   string
	Name string
}

// recomputeChain is the shape every trigger reduces to: some components whose own
// verdict may have moved, plus some systems and some locations named explicitly.
// The explicit lists matter for the writes that REMOVE a link (unassigning a
// component, withdrawing a slot, moving a system out of a location), where walking
// the current rows would no longer find the entity that just changed.
//
// Every owner is locked before its inputs are resolved, and the lock is held to
// commit, so a concurrent recompute of the same owner resolves over this one's
// committed result rather than over the state it is replacing. Owners are visited
// in a fixed order (components, then systems, then locations, each by id), which
// is what keeps two recomputes over overlapping chains from deadlocking on each
// other's locks. The components and the systems are each locked in that order in
// one statement, read once and recorded in one statement (#3447); the locations
// are taken one at a time, bottom-up, as their rollup reads its children. A
// recompute runs after the evaluation locks a batch takes (the rules', then the
// marks'), so health is always the last lock a batch takes.
//
// Each owner is recomputed once per call, however many of its descendants the
// call touches, and from its direct inputs only: a system from its slots, a
// location from its children's recorded verdicts (locationHealth). So the
// cost of a write is its chain's length, not the size of the fleet under it
// (#1562).
//
// The order holds within one call only. A transaction that recomputes twice
// takes the second call's component and system locks after the first call's
// location locks, the reverse of any other transaction's order, and the two
// deadlock (#3489). So a transaction that may recompute more than once (a
// batch evaluation writing one transition at a time, an edit that moves many
// owners) defers its recomputes (deferHealth) and recomputes once, at its end,
// over the union. A call on a ctx carrying a deferral records its owners there
// and returns.
func (p *PG) recomputeChain(ctx context.Context, q txQuerier, components, systems, locations []ownerRef) error {
	if d := deferredHealthFrom(ctx); d != nil && !d.flushed {
		d.components.add(components...)
		d.systems.add(systems...)
		d.locations.add(locations...)
		return nil
	}
	affected := newRefSet(systems)
	// Only a system named here can have had its own alarms move: a system
	// reached through a member component's flip has the same alarms it had.
	named := refIDs(newRefSet(systems).sorted())

	// The components, then the systems, each kind as one batch (#3447): its
	// health locks in id order in one statement, what its verdicts read read
	// once, and its transitions recorded in one statement.
	if comps := refIDs(newRefSet(components).sorted()); len(comps) > 0 {
		if err := lockHealthOwners(ctx, q, "component", comps); err != nil {
			return err
		}
		values, causes, err := componentHealthCauses(ctx, q, comps)
		if err != nil {
			return err
		}
		// Read before the new verdicts are recorded: the staffed systems'
		// marks compare each verdict with the last one recorded.
		staffed, err := p.staffedMarkingOutageFlips(ctx, q, comps, values, causes)
		if err != nil {
			return err
		}
		recs := make([]healthRecord, len(comps))
		for i, id := range comps {
			recs[i] = healthRecord{id: id, value: values[id], cause: causes[id]}
		}
		if err := recordHealthMany(ctx, q, "component", recs); err != nil {
			return err
		}
		for _, id := range comps {
			p.noteChange(q, "component", id)
		}
		affected.add(staffed...)
	}

	systemRefs := affected.sorted()
	if sys := refIDs(systemRefs); len(sys) > 0 {
		// A child in a slot going into or out of outage marks its parent,
		// as a member component does: before any system's health lock. Its
		// outage is by its own alarms, so only a system named here can flip.
		if len(named) > 0 {
			if err := p.markParentsOfOutageFlips(ctx, q, named); err != nil {
				return err
			}
		}
		if err := lockHealthOwners(ctx, q, "system", sys); err != nil {
			return err
		}
		slots, err := p.resolveHealthSlotsMany(ctx, q, sys)
		if err != nil {
			return err
		}
		// A system's health is the worst of its open alarms plus incomplete
		// (#3656, ADR-3331). An upgraded install not yet switched keeps the
		// legacy fold, its slots beside its own alarms (#3204, ADR-3200).
		fromAlarms, err := p.systemHealthFromAlarms(ctx, q)
		if err != nil {
			return err
		}
		own, err := systemAlarmInputsMany(ctx, q, sys, fromAlarms)
		if err != nil {
			return err
		}
		recs := make([]healthRecord, len(sys))
		for i, id := range sys {
			unconditional, choices, _ := splitHealthSlots(slots[id])
			if fromAlarms {
				recs[i] = healthRecord{id: id, value: health.SystemValueFromAlarms(own[id], health.SystemIncomplete(unconditional, choices)),
					cause: health.SystemCauseFromAlarms(own[id])}
				continue
			}
			recs[i] = healthRecord{id: id, value: health.SystemValueWithAlarms(unconditional, choices, own[id]),
				cause: health.SystemCauseWithAlarms(unconditional, choices, own[id])}
		}
		if err := recordHealthMany(ctx, q, "system", recs); err != nil {
			return err
		}
		// Every write that moves a system's health, slots or members
		// recomputes it here, so the recompute is the system's change
		// notice, whether or not its verdict moved (#2731).
		for _, id := range sys {
			p.noteChange(q, "system", id)
		}
	}

	// A location's verdict reads its children's RECORDED values: its own
	// systems, which the loop above has just refreshed inside this
	// transaction, and its child locations, which the loop below refreshes
	// before it reaches their parent. Every lock is taken first, in the lock
	// order, and only then is the chain computed bottom-up: the visit order
	// the rollup needs is not the order the locks must be taken in.
	affectedLocations, parents, err := p.locationsOver(ctx, q, systemRefs, locations)
	if err != nil {
		return err
	}
	for _, l := range affectedLocations {
		if err := lockHealthOwner(ctx, q, "location", l.ID); err != nil {
			return err
		}
	}
	for _, l := range bottomUp(affectedLocations, parents) {
		v, cause, err := p.locationHealthCause(ctx, q, l.ID)
		if err != nil {
			return err
		}
		if err := recordHealth(ctx, q, "location", l.ID, v, cause); err != nil {
			return err
		}
	}
	return nil
}

// staffedMarkingOutageFlips is the systems comps staff, in name order, as
// systemsStaffedByMany reads them, and in the same statement marks due the
// systems staffed by a component whose verdict now (values) is in outage
// where the last one recorded was not, or the reverse. A member going into
// or out of outage moves whether it counts toward its slot, which a system
// rule reading the slot whole reads (#3655), and so does a member in
// outage whose root moved (adopted or promoted), which moves the root of
// the system's alarm on it (#3656): the mark is durable, so the
// skip's fingerprint, which reads no health, does not pass over the system.
// It is written before any system's health lock, the order an evaluation
// spending its mark takes them in, and costs no statement of its own.
func (p *PG) staffedMarkingOutageFlips(ctx context.Context, q txQuerier, comps []string, values map[string]health.Value, causes map[string]health.Cause) ([]ownerRef, error) {
	out := make([]bool, len(comps))
	roots := make([]string, len(comps))
	for i, id := range comps {
		out[i] = values[id] == health.Outage
		roots[i] = causes[id].Root
	}
	rows, err := q.Query(ctx, `
		with x as (
			select c.id, c.out, c.root, coalesce(l.v, '') = $4::text as was, coalesce(l.r, '') as had
			from unnest($1::uuid[], $2::bool[], $5::text[]) as c(id, out, root)
			left join lateral (select p.value #>> '{}' as v, p.root_alarm_id::text as r from property p
				where p.component_id = c.id and p.property_type_id = (select id from property_type_in_effect() property_type where name = $3::text)
				  and p.instance = '' and p.provenance = 'calculated'
				order by p.id desc limit 1) l on true),
		staffed as (
			select ra.system_id, bool_or(x.was <> x.out or (x.out and x.had <> x.root)) as flipped
			from system_slot_assignment ra join x on x.id = ra.component_id
			group by ra.system_id),
		due as (
			insert into system_event_rule_due (system_id)
			select s.id from system s join staffed f on f.system_id = s.id and f.flipped
			where exists (select 1 from system_event_rule_binding b where b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
			   or exists (select 1 from system_event_rule_firing rf where rf.system_id = s.id)
			   or exists (select 1 from alarm a where a.system_id = s.id and a.cleared_at is null and a.system_event_rule_id is not null)
			on conflict (system_id) do nothing
			returning system_id)
		select s.id, s.name, (select count(*) from due) from system s join staffed f on f.system_id = s.id
		order by s.name`, comps, out, healthKey, health.Outage.String(), roots)
	if err != nil {
		return nil, fmt.Errorf("storage: systems staffed by %d components: %w", len(comps), err)
	}
	defer rows.Close()
	var refs []ownerRef
	var marked int64
	for rows.Next() {
		var r ownerRef
		if err := rows.Scan(&r.ID, &r.Name, &marked); err != nil {
			return nil, fmt.Errorf("storage: scan systems staffed by: %w", err)
		}
		refs = append(refs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate systems staffed by: %w", err)
	}
	standardRuleMarks.Add(marked)
	return refs, nil
}

// healthDeferral is what a composite write passes down its ...Tx bodies so the
// health recompute runs once, before commit, instead of once per piece (#915).
// Each body that would recompute inline appends the owners it would have named
// and returns; the composite then calls flush with the union. A nil
// *healthDeferral is every single-write path: recomputeOrDefer recomputes
// inline, exactly as before.
//
// Why it matters beyond cost: recordHealth writes on a transition, and a
// system born impaired then staffed slot by slot inside one transaction would
// record `incomplete` and then `healthy` milliseconds apart, a transition no reader
// could observe because the write is atomic. Recording only the final state
// leaves one transition per owner and chain level. Locations are collected only
// where a caller names them (a write that removes a link); the chain over the
// deferred systems is derived at flush (locationsOver).
//
// moved is the components a piece moved in the variable cascade (a slot
// staffing that made a first membership), whose re-evaluation (ownersMoved)
// also waits for flush: run per piece, it took the event rule rows FOR UPDATE
// before the next piece's insert shared its product's row, the reverse of a
// product binding write, and the two deadlocked (#3333). At flush no insert
// follows, so the rule rows are the last row locks the composite takes.
type healthDeferral struct {
	components, systems, locations refSet
	moved                          []string
	// flushed is set by flush: a recompute asked for after it, on a ctx
	// still carrying the deferral, runs at once rather than being dropped.
	flushed bool
}

func newHealthDeferral() *healthDeferral {
	return &healthDeferral{components: refSet{}, systems: refSet{}, locations: refSet{}}
}

// deferredHealthKey carries a transaction's healthDeferral on its ctx.
type deferredHealthKey struct{}

// deferHealth puts a healthDeferral on ctx: every recomputeChain on the
// returned ctx, however deep in the call, records its owners there instead of
// taking their health locks. The caller flushes it once, before commit, as the
// last health work in its transaction (#3489). The ctx-carried form is for a
// transaction whose recomputes are reached through paths that also run on
// their own (a batch writing each transition through the single path); a
// composite whose bodies take the deferral as a parameter keeps that form.
func deferHealth(ctx context.Context) (context.Context, *healthDeferral) {
	d := newHealthDeferral()
	return context.WithValue(ctx, deferredHealthKey{}, d), d
}

// deferredHealthFrom is the deferral on ctx, nil when a recompute runs at once.
func deferredHealthFrom(ctx context.Context) *healthDeferral {
	d, _ := ctx.Value(deferredHealthKey{}).(*healthDeferral)
	return d
}

// recomputeOrDefer is recomputeChain for a ...Tx body that a composite may
// call: inline when deferred is nil, appended to it otherwise. Lock order is
// unchanged either way, since the composite's flush is the last health work
// in its transaction.
func (p *PG) recomputeOrDefer(ctx context.Context, q txQuerier, deferred *healthDeferral, components, systems []ownerRef) error {
	if deferred == nil {
		return p.recomputeChain(ctx, q, components, systems, nil)
	}
	deferred.components.add(components...)
	deferred.systems.add(systems...)
	return nil
}

// flush runs the one re-evaluation of the components the composite moved,
// then the one recompute for everything it deferred, the re-evaluation's own
// included. Owners are deduplicated by id (refSet), so a system staffed by N
// components is visited once, and so is each location above it.
func (d *healthDeferral) flush(ctx context.Context, p *PG, tx pgx.Tx) error {
	// A re-evaluation that raises or clears an alarm recomputes too: into the
	// deferral, so the one recompute below covers it.
	if err := p.ownersMoved(context.WithValue(ctx, deferredHealthKey{}, d), tx, d.moved, nil); err != nil {
		return err
	}
	// The flush itself recomputes, whatever deferral the ctx carries.
	d.flushed = true
	ctx = context.WithValue(ctx, deferredHealthKey{}, (*healthDeferral)(nil))
	return p.recomputeChain(ctx, tx, d.components.sorted(), d.systems.sorted(), d.locations.sorted())
}

// movedOrDefer is ownersMoved for a ...Tx body a composite may call: inline
// when deferred is nil, appended to it otherwise.
func (p *PG) movedOrDefer(ctx context.Context, tx pgx.Tx, deferred *healthDeferral, comps []string) error {
	if deferred == nil {
		return p.ownersMoved(ctx, tx, comps, nil)
	}
	deferred.moved = append(deferred.moved, comps...)
	return nil
}

// bottomUp orders a location chain so every location comes after each of its
// children in the set, which is the order locationHealth needs: a location
// folds its children's recorded verdicts, so a child has to be recorded before
// its parent reads it. parents maps a location's id to its parent's; the set is
// closed upward (locationsOver returns every ancestor), so a location's depth
// is the number of its ancestors in the set. Deepest first, and by id within a
// depth, so the order is deterministic. Pure.
func bottomUp(locations []ownerRef, parents map[string]string) []ownerRef {
	depth := make(map[string]int, len(locations))
	var depthOf func(id string) int
	depthOf = func(id string) int {
		if d, ok := depth[id]; ok {
			return d
		}
		d := 0
		if parent, ok := parents[id]; ok {
			d = depthOf(parent) + 1
		}
		depth[id] = d
		return d
	}
	out := append([]ownerRef(nil), locations...)
	for _, l := range out {
		depthOf(l.ID)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if depth[out[i].ID] != depth[out[j].ID] {
			return depth[out[i].ID] > depth[out[j].ID]
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// lockHealthOwner takes the owner's health lock for the rest of the caller's
// transaction. It is what makes "resolve the inputs, compare with the last
// recorded value, write on a difference" atomic per owner: a second transaction
// recomputing the same owner waits here, and its statements then read the
// winner's committed rows rather than a snapshot that predates them.
//
// The lock is an advisory one keyed on a hash of the owner, not a row lock,
// because the thing being serialized is a computation over many tables rather
// than one row. Owners are locked in a single global order (components, then
// systems, then locations, each by ID), which is what keeps two recomputes over
// overlapping chains from deadlocking. Stated identically in recomputeChain and
// implemented identically in refSet.sorted() and locationsOver's `order by id`:
// one fact in three places rather than three claims (#670). An id is the only
// key that can carry it, because it is the only one guaranteed unique, and a
// tied comparison is not an order. A hash collision costs two unrelated owners a
// wait and nothing else.
//
// It is transaction-scoped, so it releases on commit or rollback with no
// unlocking to forget. The recompute always runs inside the caller's transaction
// (that is the point of taking txQuerier), so there is always a transaction to
// scope it to.
func lockHealthOwner(ctx context.Context, q txQuerier, ownerKind, ownerID string) error {
	if err := lockAdvisory(ctx, q, healthLockKey(ownerKind, ownerID)); err != nil {
		return fmt.Errorf("storage: lock health %s/%s: %w", ownerKind, ownerID, err)
	}
	return nil
}

// healthLockKey is the string one owner's health lock hashes: `health/<kind>/<id>`.
//
// It is a function rather than an expression inline above because the CURRENCY
// is the invariant, and it is one a test can hold (#717). The key was keyed on
// the NAME until the identity epic (#627) moved it, and a name-keyed lock stopped
// being safe at exactly the moment that epic scoped a location's name uniqueness
// to its placement: two rooms under different buildings may both be `415a`, so
// one key would serialize two unrelated owners, and a mixed currency (a name on
// one path, an id on another) would hash two keys for one owner and silently stop
// serializing the compare-then-act sequence that needs it.
func healthLockKey(ownerKind, ownerID string) string {
	return healthKey + "/" + ownerKind + "/" + ownerID
}

// lockAdvisory serializes a named critical section for the rest of the caller's
// transaction. It is the answer to compare-then-act: any sequence that reads
// state, decides from it, and writes, is wrong under READ COMMITTED unless the
// whole sequence is serialized, because a second transaction takes its snapshot
// before the first commits and both decide from a state neither will end in.
//
// Transaction-scoped, so it releases on commit or rollback with no unlocking to
// forget. The key is hashed to the bigint the advisory-lock functions take; a
// collision costs two unrelated keys a wait and nothing else.
func lockAdvisory(ctx context.Context, q txQuerier, key string) error {
	if _, err := q.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return fmt.Errorf("storage: advisory lock %q: %w", key, err)
	}
	return nil
}

// resolveSystemRefs resolves each system reference (name or uuid, ADR-0062) to
// its id and canonical name once, so recomputeChain never re-derives an id
// from a name that might no longer be unique (#627).
func (p *PG) resolveSystemRefs(ctx context.Context, q txQuerier, refs []string) ([]ownerRef, error) {
	out := make([]ownerRef, 0, len(refs))
	for _, ref := range refs {
		sys, err := scopedByName(ctx, q, systemConfig, ref)
		if err != nil {
			return nil, err
		}
		out = append(out, ownerRef{ID: sys.ID, Name: sys.Name})
	}
	return out, nil
}

// resolveLocationRefs mirrors resolveSystemRefs for locations.
func (p *PG) resolveLocationRefs(ctx context.Context, q txQuerier, refs []string) ([]ownerRef, error) {
	out := make([]ownerRef, 0, len(refs))
	for _, ref := range refs {
		loc, err := scopedByName(ctx, q, locationConfig, ref)
		if err != nil {
			return nil, err
		}
		out = append(out, ownerRef{ID: loc.ID, Name: loc.Name})
	}
	return out, nil
}

// recomputeSystems is the trigger shape for a declaration change, which moves a
// system's slots without touching any component.
func (p *PG) recomputeSystems(ctx context.Context, q txQuerier, systems ...string) error {
	refs, err := p.resolveSystemRefs(ctx, q, systems)
	if err != nil {
		return err
	}
	return p.recomputeChain(ctx, q, nil, refs, nil)
}

// recomputeMovedSystem is the trigger shape for a system that changed location:
// the location it arrived at is reachable from its row, but the one it LEFT is
// not, so that one is named. The old location may have improved (its worst system
// just walked out), which is a transition as real as any failure.
func (p *PG) recomputeMovedSystem(ctx context.Context, q txQuerier, system string, leftLocations ...string) error {
	sys, err := scopedByName(ctx, q, systemConfig, system)
	if err != nil {
		return err
	}
	left, err := p.resolveLocationRefs(ctx, q, leftLocations)
	if err != nil {
		return err
	}
	return p.recomputeChain(ctx, q, nil, []ownerRef{{ID: sys.ID, Name: sys.Name}}, left)
}

// recomputeMovedLocation is the trigger shape for a location that changed
// parent (#642). A location's verdict is the worst over its whole subtree, so
// a move carries that whole contribution from one ancestor chain to another and
// BOTH chains move: the one it joined is reachable from its row, the one it
// LEFT is not, so that parent is named, exactly as recomputeMovedSystem names
// the location a system walked out of.
//
// One row per side is the whole input, not a walk. locationsOver takes its
// named locations as the SEED of a recursive ancestry CTE, so naming the moved
// location covers its new parent and every ancestor above it, and naming the
// old parent covers the old chain the same way. Walking either chain in Go
// first would reimplement, in a second place, the walk the query already
// performs. Resolving the old chain AFTER the write is equally safe: the only
// parent edge this write touches is the moved row's own, so the old parent's
// own ancestry reads the same before and after.
//
// The moved location itself is included and costs nothing. Its own verdict
// cannot move (the children it folds travelled with it), and recordHealth writes
// nothing when the value has not changed, so it contributes the new chain's
// seed without adding a transition of its own.
func (p *PG) recomputeMovedLocation(ctx context.Context, q txQuerier, moved ownerRef, leftParentID *string) error {
	named := []ownerRef{moved}
	if leftParentID != nil {
		// The id is already in hand from the pre-write image; no lookup, and
		// no name needed (locations resolve their own names inside
		// locationsOver).
		named = append(named, ownerRef{ID: *leftParentID})
	}
	return p.recomputeChain(ctx, q, nil, nil, named)
}

// recordHealth is the transition-only write, and the reason this slice adds no
// history table of its own. It writes NOTHING when the computed verdict already
// matches the last one recorded for this owner.
//
// The comparison is INSIDE the insert rather than a read the caller acts on. One
// statement cannot record a value it did not just compare against, so no future
// trigger, and no reordering of this one, can reintroduce a gap between deciding
// and writing. That is only half the guarantee: the lock below is what stops a
// concurrent transaction from deciding the same thing at the same time. Taking it
// here as well as in the recompute is deliberate. A trigger that reaches straight
// for recordHealth still cannot record a duplicate, and re-taking a lock the
// caller already holds costs nothing.
//
// ts is the moment of the write (clock_timestamp), not the transaction's start
// (now()). Two rows written in one transaction would otherwise share a timestamp,
// and a slow transaction would stamp its transition before transitions that were recorded
// while it ran, which is exactly backwards for a record whose whole job is saying
// WHEN something changed. With that, ts and the identity id agree on the order,
// and the reads below take the id. TODO(#801): the uuidv7 id is still a clock;
// a stepped wall clock (the #780 root cause) can invert it across transactions,
// and the durable fix is a DB-assigned sequence like the audit trail's.
//
// The first value for an owner is always recorded, even Healthy. An owner whose
// history starts at its first health-relevant write has a defined beginning; the
// alternative (recording only once something goes wrong) leaves a reader unable
// to tell "healthy since we started watching" from "never evaluated".
// ownerID is an id for a component/system/location owner (recomputeChain
// always has one, via ownerRef; SystemHealth and LocationHealth resolve their
// own before calling healthTransitions below), a name for an outpost (unchanged;
// outpost names stay globally unique). See ownerArcExprN.
func recordHealth(ctx context.Context, q txQuerier, ownerKind, ownerID string, v health.Value, cause health.Cause) error {
	return recordHealthMany(ctx, q, ownerKind, []healthRecord{{id: ownerID, value: v, cause: cause}})
}

// ownerArcExpr is the SQL for the value a health owner column stores, given the
// reference the recompute passes around. It is the shared, owner-kind-generic
// primitive: current_values.go, property_samples.go, and settlement.go build
// their own SQL from it too, so ownerID here follows the same contract theirs
// does. For a component, system, or location it binds an id directly ($N::uuid,
// no lookup): #627 scopes name uniqueness to placement, so a name-based
// subquery here would raise SQLSTATE 21000 the moment two rows share a name.
// Every caller across all four files resolves the reference to an id once,
// before it ever reaches this expression (recomputeChain's ownerRef in this
// file; ownerArcValue in the others), so ownerID is always already an id for
// these three kinds, never a bare name. An outpost stays name-resolved: outpost names
// remain globally unique (they ride NATS subjects), so there is nothing to
// convert.
func ownerArcExpr(ownerKind string) string { return ownerArcExprN(ownerKind, 2) }

// ownerArcExprN is the same expression at an arbitrary parameter position, since
// the reads and the write do not agree on where the owner sits.
func ownerArcExprN(ownerKind string, n int) string {
	switch ownerKind {
	case "component", "system", "location":
		return fmt.Sprintf("$%d::uuid", n)
	case "outpost":
		return fmt.Sprintf("(select user_id from outpost where name = $%d::text)", n)
	}
	return fmt.Sprintf("$%d::text", n)
}

// activeAlarmEffects lists the declared health effects of a component's active
// alarms' severity levels (#2558),
// the only input its own verdict takes. Takes the component's id directly (every
// caller already has it, recomputeChain's ownerRef included): binding it
// avoids re-deriving an id from a name that #627 no longer guarantees is
// unique.
func (p *PG) activeAlarmEffects(ctx context.Context, q txQuerier, componentID string) ([]string, error) {
	var effects []string
	if err := q.QueryRow(ctx, `
		select coalesce(array_agg(l.health_effect), '{}')
		from alarm a join severity_level l on l.name = a.severity
		where a.component_id = $1::uuid and a.cleared_at is null`,
		componentID).Scan(&effects); err != nil {
		return nil, fmt.Errorf("storage: active alarm effects %q: %w", componentID, err)
	}
	return effects, nil
}

// ComponentHealth is one component's own current verdict, by its id, the
// one its active alarms make: the same live computation the recompute
// records, so a reader of one component need not read the fleet for it. A
// component nothing has ever observed reads "unknown" rather than healthy
// (#1454): the same answer the fleet view's dots give, so the component's own
// page and the outline never disagree about a device nothing has collected
// from. "unknown" is a reading of this read alone; it never enters the rollup.
func (p *PG) ComponentHealth(ctx context.Context, componentID string) (string, error) {
	v, err := p.componentHealth(ctx, p.pool, componentID)
	if err != nil {
		return "", err
	}
	if v == health.Healthy {
		var observed bool
		if err := p.pool.QueryRow(ctx, `select `+componentObservedSQL(`$1::uuid`), componentID).Scan(&observed); err != nil {
			return "", fmt.Errorf("storage: component observed %q: %w", componentID, err)
		}
		if !observed {
			return "unknown", nil
		}
	}
	return v.String(), nil
}

// componentHealth resolves one component's own current verdict from its
// active alarms: not the recorded row (a read must not trust a trigger it did
// not just run), but the same live computation the recompute makes. It is the
// only input a slot it occupies takes now: an alarm impairs a component
// wholesale, not by name capability, so there is nothing else to resolve.
// Takes the component's id (see activeAlarmEffects).
func (p *PG) componentHealth(ctx context.Context, q txQuerier, componentID string) (health.Value, error) {
	effects, err := p.activeAlarmEffects(ctx, q, componentID)
	if err != nil {
		return health.Healthy, err
	}
	return health.ComponentValue(effects), nil
}

// componentHealthCause is a component's own live verdict and its cause
// (#3102), from its active alarms in one statement: each alarm's level's
// effect, and its root while it is a consequence (named, not promoted), with
// the root's start.
func (p *PG) componentHealthCause(ctx context.Context, q txQuerier, componentID string) (health.Value, health.Cause, error) {
	values, causes, err := componentHealthCauses(ctx, q, []string{componentID})
	if err != nil {
		return health.Healthy, health.Cause{}, err
	}
	return values[componentID], causes[componentID], nil
}

// locationHealthCause is locationHealth with its cause (#3102): the same
// direct children's recorded rows, read with their recorded cause and root.
func (p *PG) locationHealthCause(ctx context.Context, q txQuerier, locationID string) (health.Value, health.Cause, error) {
	rows, err := q.Query(ctx, `
		with health as (
			select id from property_type_in_effect() property_type where name = $2
		), kids as (
			select (select sd.id from property sd
			         where sd.property_type_id = (select id from health) and sd.system_id = s.id
			           and sd.instance = '' and sd.provenance = 'calculated'
			         order by sd.id desc limit 1) as row_id
			from system s where s.location_id = $1::uuid
			union all
			select (select ld.id from property ld
			         where ld.property_type_id = (select id from health) and ld.location_id = c.id
			           and ld.instance = '' and ld.provenance = 'calculated'
			         order by ld.id desc limit 1)
			from location c where c.parent_id = $1::uuid
		)
		select pr.value #>> '{}', coalesce(pr.cause, ''), coalesce(pr.root_alarm_id::text, ''), r.raised_at
		from kids join property pr on pr.id = kids.row_id
		left join alarm r on r.id = pr.root_alarm_id`, locationID, healthKey)
	if err != nil {
		return health.Healthy, health.Cause{}, fmt.Errorf("storage: location cause %q: %w", locationID, err)
	}
	defer rows.Close()
	var values []health.Value
	var kids []health.Valued
	for rows.Next() {
		var value, cause, root string
		var since *time.Time
		if err := rows.Scan(&value, &cause, &root, &since); err != nil {
			return health.Healthy, health.Cause{}, fmt.Errorf("storage: scan location cause %q: %w", locationID, err)
		}
		k := health.Valued{Value: health.ParseValue(value), Cause: health.Cause{Impacted: cause == "impacted"}}
		if root != "" && since != nil {
			k.Cause.Root, k.Cause.RootSince = root, *since
		}
		values = append(values, k.Value)
		kids = append(kids, k)
	}
	if err := rows.Err(); err != nil {
		return health.Healthy, health.Cause{}, fmt.Errorf("storage: iterate location cause %q: %w", locationID, err)
	}
	return health.RollUp(values), health.RollUpCause(kids), nil
}

// rootComponentOf names a root alarm's component (#3102), "" for none.
func rootComponentOf(ctx context.Context, q querier, rootID string) (id, name string, err error) {
	if rootID == "" {
		return "", "", nil
	}
	err = q.QueryRow(ctx, `select c.id::text, c.name from alarm a join component c on c.id = a.component_id where a.id = $1::uuid`, rootID).Scan(&id, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("storage: root alarm %s: %w", rootID, err)
	}
	return id, name, nil
}

// setCause fills a report's live cause (#3102): "" when healthy.
func (rep *HealthReport) setCause(ctx context.Context, q querier, v string, c health.Cause) error {
	if v == health.Healthy.String() || v == "unknown" {
		return nil
	}
	rep.Cause, rep.RootAlarmID = c.Word(), c.Root
	var err error
	rep.RootComponentID, rep.RootComponentName, err = rootComponentOf(ctx, q, c.Root)
	return err
}

// setRecorded fills a report's health, cause and root from the owner's last
// recorded row (#3656): healthy when nothing was recorded.
func (rep *HealthReport) setRecorded(ctx context.Context, q txQuerier, ownerKind, ownerID string) error {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return err
	}
	var value, cause, root string
	err = q.QueryRow(ctx, `select value #>> '{}', coalesce(cause, ''), coalesce(root_alarm_id::text, '') from property
		where `+col+` = $1::uuid and property_type_id = (select id from property_type_in_effect() property_type where name = $2)
		  and instance = '' and provenance = 'calculated'
		order by id desc limit 1`, ownerID, healthKey).Scan(&value, &cause, &root)
	if errors.Is(err, pgx.ErrNoRows) {
		rep.Verdict = health.Healthy.String()
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: recorded health of %s %s: %w", ownerKind, ownerID, err)
	}
	rep.Verdict = value
	if value == health.Healthy.String() {
		return nil
	}
	rep.Cause, rep.RootAlarmID = cause, root
	rep.RootComponentID, rep.RootComponentName, err = rootComponentOf(ctx, q, root)
	return err
}

// systemsStaffedBy lists the systems this component fills a slot in, the systems
// whose verdict its condition can move, each as an ownerRef: the query already
// joins by id (ra.component_id = ra.system_id -> s.id), so returning the id
// alongside the name costs nothing and is what lets recomputeChain's caller
// avoid a second, ambiguity-prone name lookup for every system it just found.
func (p *PG) systemsStaffedBy(ctx context.Context, q txQuerier, componentID string) ([]ownerRef, error) {
	return systemsStaffedByMany(ctx, q, []string{componentID})
}

// conformingSystems lists the systems a standard's declaration reaches, each as
// an ownerRef. Declaring a slot on a standard moves every conforming system at
// once, which is the arc a per-system recompute would miss. id is selected
// alongside name (both are right there in the same row, keyed on
// standard_id, an unambiguous FK): the caller hands these straight to
// recomputeChain, which needs the id to lock and record each system without
// re-deriving one from a name #627 no longer guarantees is unique.
func (p *PG) conformingSystems(ctx context.Context, q txQuerier, standardID string) ([]ownerRef, error) {
	rows, err := q.Query(ctx, `select id, name from system where standard_id = (select id from standard where id::text = $1 or id = (select e.id from standard_in_effect() e where e.name = $1)) order by name`, standardID)
	if err != nil {
		return nil, fmt.Errorf("storage: conforming systems %q: %w", standardID, err)
	}
	defer rows.Close()
	return scanOwnerRefs(rows, "conforming systems")
}

// systemsForSlotOwner resolves the systems one slot declaration reaches, each
// as an ownerRef: the single system for an ad-hoc declaration (resolved once,
// ambiguity-safe), every conforming system for a standard's, since those
// inherit it live.
func (p *PG) systemsForSlotOwner(ctx context.Context, q txQuerier, ownerKind, ownerID string) ([]ownerRef, error) {
	if ownerKind == "standard" {
		return p.conformingSystems(ctx, q, ownerID)
	}
	sys, err := scopedByName(ctx, q, systemConfig, ownerID)
	if err != nil {
		return nil, err
	}
	return []ownerRef{{ID: sys.ID, Name: sys.Name}}, nil
}

// locationsOver returns the locations holding these systems, the locations named
// explicitly, and every ancestor above either: the full set whose rollup the
// change can move. The explicit arm carries the location a system has just LEFT,
// which its row no longer points at. Both inputs and the result are ownerRefs,
// resolved by id (systems.location_id, location.parent_id are both ids
// already), never by re-joining on a name. parents maps each returned
// location's id to its parent's, for every location that has one: the set is
// closed upward, so every parent is in it too, and bottomUp orders the rollup
// from it.
//
// Ordered by ID, which is the recompute's lock order (see recomputeChain) and
// the same key refSet.sorted() gives the component and system tiers. It used to
// order by name, which was the same order back when a location name was unique
// fleet-wide and is not an order at all now that #627 scoped uniqueness to
// placement: two rooms under different buildings can both be 415a, and a tied
// comparison leaves their relative order to the plan. That is not academic. The
// two arms of the union below feed the sort in different orders, so the two
// production trigger shapes (recomputeMovedLocation naming both rooms,
// recomputeMovedSystem reaching one through a system and naming the other)
// really did visit the same pair in opposite orders, which is the deadlock
// precondition the per-owner advisory locks depend on being impossible.
func (p *PG) locationsOver(ctx context.Context, q txQuerier, systems, named []ownerRef) ([]ownerRef, map[string]string, error) {
	if len(systems) == 0 && len(named) == 0 {
		return nil, nil, nil
	}
	rows, err := q.Query(ctx, `
		with recursive placed as (
			select l.id, l.name, l.parent_id
			from system s join location l on l.id = s.location_id
			where s.id = any($1::uuid[])
			union
			select l.id, l.name, l.parent_id
			from location l where l.id = any($2::uuid[])
		),
		ancestry as (
			select id, name, parent_id from placed
			union
			select p.id, p.name, p.parent_id
			from location p join ancestry a on a.parent_id = p.id
		)
		select distinct id, name, parent_id from ancestry order by id`, refIDs(systems), refIDs(named))
	if err != nil {
		return nil, nil, fmt.Errorf("storage: locations over systems: %w", err)
	}
	defer rows.Close()
	var out []ownerRef
	parents := map[string]string{}
	for rows.Next() {
		var r ownerRef
		var parent *string
		if err := rows.Scan(&r.ID, &r.Name, &parent); err != nil {
			return nil, nil, fmt.Errorf("storage: scan locations over systems: %w", err)
		}
		out = append(out, r)
		if parent != nil {
			parents[r.ID] = *parent
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("storage: iterate locations over systems: %w", err)
	}
	return out, parents, nil
}

// locationHealth rolls up a location from the RECORDED health of its direct
// children: the systems placed in it and the locations under it. That is the
// same answer as folding every system in its subtree, because the rollup is
// worst-wins (health.RollUp) and a child location's recorded verdict is
// already the fold of its own subtree. It is what makes a recompute cost what
// it touches: the read is one latest row per child, by the owner indexes,
// however large the subtree and however long each child's history.
//
// It depends on the children being current, which the recompute guarantees:
// every write that moves a system's recorded verdict recomputes every
// location above it in the same transaction (locationsOver), children before
// parents (bottomUp), and a concurrent recompute that touched one of those
// children held this location's lock until it committed. A child with no
// recorded row has never been unhealthy and is skipped, which is
// health.RollUp's own reading of nothing. Takes the location's id directly
// (see activeAlarmEffects).
func (p *PG) locationHealth(ctx context.Context, q txQuerier, locationID string) (health.Value, error) {
	rows, err := q.Query(ctx, `
		with health as (
			select id from property_type_in_effect() property_type where name = $2
		)
		select (select sd.value #>> '{}' from property sd
		         where sd.property_type_id = (select id from health) and sd.system_id = s.id
		           and sd.instance = '' and sd.provenance = 'calculated'
		         order by sd.id desc limit 1)
		from system s where s.location_id = $1::uuid
		union all
		select (select ld.value #>> '{}' from property ld
		         where ld.property_type_id = (select id from health) and ld.location_id = c.id
		           and ld.instance = '' and ld.provenance = 'calculated'
		         order by ld.id desc limit 1)
		from location c where c.parent_id = $1::uuid`, locationID, healthKey)
	if err != nil {
		return health.Healthy, fmt.Errorf("storage: location verdict %q: %w", locationID, err)
	}
	defer rows.Close()

	var children []health.Value
	for rows.Next() {
		var value *string
		if err := rows.Scan(&value); err != nil {
			return health.Healthy, fmt.Errorf("storage: scan location verdict %q: %w", locationID, err)
		}
		if value != nil {
			children = append(children, health.ParseValue(*value))
		}
	}
	if err := rows.Err(); err != nil {
		return health.Healthy, fmt.Errorf("storage: iterate location verdict %q: %w", locationID, err)
	}
	return health.RollUp(children), nil
}

// SystemHealthEntry is one system's recorded health verdict, the single fact a list
// row's badge renders. Deliberately not a HealthReport: the report resolves every
// slot, its occupants, their alarms and thirty days of transitions, which is the
// right read for one system's panel and the wrong one to pay N times to colour a
// column (#653).
type SystemHealthEntry struct {
	SystemID string
	Verdict  string
}

// SystemHealths is the BULK health read: every system in the caller's read
// scope with its current verdict, in one statement whatever the fleet size.
//
// It exists because the console had no bulk read and paid a full health
// resolution per row to paint one column (#653). Its scope behaviour is
// ListSystems' behaviour, deliberately and by construction: the in-scope id set
// is scopedListSQL over the same table with the same binds scopedList passes, so
// a caller sees a verdict for exactly the systems it sees rows for, and an empty
// scope is an empty answer rather than a refusal.
//
// The shape is locationHealth's, one `distinct on` pass over the series rather
// than a correlated latest-row subquery per system, so a fleet of fifteen
// thousand systems reads the property series once and not once per row.
//
// A system with nothing recorded is reported HEALTHY rather than omitted, and
// that default is not a guess: recordHealth only writes on a TRANSITION, so a
// system that has never been recomputed has no row, and SystemValueWith over no
// impaired active slot is Healthy. TestSystemHealthsAgreeWithTheReport holds
// this read to SystemHealth's own value, defaulted rows included, so the two
// cannot drift.
func (p *PG) SystemHealths(ctx context.Context, read scope.Set) ([]SystemHealthEntry, error) {
	if read.Empty() {
		return nil, nil
	}
	args, ok := scopedListArgs(systemConfig.table, read)
	if !ok {
		return nil, nil // every scope root is malformed: nothing is in scope
	}
	args = append(args, healthKey)
	key := "$" + strconv.Itoa(len(args))
	rows, err := p.pool.Query(ctx, `
		with sys as (`+scopedListSQL(systemConfig.table, "id", read)+`),
		latest as (
			select distinct on (v.system_id) v.system_id, v.value #>> '{}' as verdict
			from property v
			where v.property_type_id = (select id from property_type_in_effect() property_type where name = `+key+`)
			  and v.provenance = 'calculated'
			  and v.system_id in (select id from sys)
			order by v.system_id, v.id desc
		)
		select s.id, coalesce(l.verdict, '`+health.Healthy.String()+`')
		from sys s left join latest l on l.system_id = s.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: system verdicts: %w", err)
	}
	defer rows.Close()
	out := []SystemHealthEntry{}
	for rows.Next() {
		var v SystemHealthEntry
		if err := rows.Scan(&v.SystemID, &v.Verdict); err != nil {
			return nil, fmt.Errorf("storage: scan system verdict: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// resolveHealthSlots resolves a system's slots from both arcs (inherited from its
// standard, declared on the system) with each assigned component's own current
// verdict. It is the resolution EffectiveSlots does, carried far enough for the
// verdict: the quorum, the impact, and who occupies the slot today. Takes the
// system's id directly (see activeAlarmSeverities).
func (p *PG) resolveHealthSlots(ctx context.Context, q txQuerier, systemID string) ([]resolvedSlot, error) {
	out, err := p.resolveHealthSlotsMany(ctx, q, []string{systemID})
	if err != nil {
		return nil, err
	}
	return out[systemID], nil
}

// resolveHealthSlotsMany is resolveHealthSlots for many systems (#3447): the
// slots of all of them in one statement, and every assigned component's own
// verdict in one more.
func (p *PG) resolveHealthSlotsMany(ctx context.Context, q txQuerier, systemIDs []string) (map[string][]resolvedSlot, error) {
	out := make(map[string][]resolvedSlot, len(systemIDs))
	if len(systemIDs) == 0 {
		return out, nil
	}
	// A correlated subquery for assigned, not a GROUP BY: array_agg(distinct
	// ... order by ra.position) is rejected by Postgres outright (the ORDER
	// BY expression must appear in the DISTINCT argument list), and this
	// query joins nothing else that would fan assignment rows out, so the
	// subquery form EffectiveSlots needs for its extra joins works here too,
	// ordered by the occupant's position (#626) rather than alphabetically.
	rows, err := q.Query(ctx, `
		with sys as (
			select id, name, standard_id from system where id = any($1::uuid[])
		),
		slots as (
			-- a slot of the system: declared on it or inherited from its
			-- standard (slotOfSystemSQL, the same fact a system calc rule's
			-- members read)
			select sys.id as sys_id, r.id, r.name, coalesce(r.label, '') as label,
			       -- the system's override of its impact and quorum (#3656)
			       coalesce(o.quorum, r.quorum) as quorum, coalesce(o.impact, r.impact) as impact, r.alternate_id
			from sys join system_slot r on `+slotOfSystemSQL("r", "sys")+`
			left join system_slot_override o on o.system_id = sys.id and o.slot_id = r.id
		)
		select slots.sys_id::text, slots.id, slots.name, slots.label, slots.quorum, slots.impact,
		       -- names for display, ids to look an assignee's own verdict up
		       -- unambiguously (#627): both come off the same
		       -- ra.component_id = ac.id join.
		       -- A child system fills a slot that holds systems (#3657).
		       coalesce((select array_agg(coalesce(ac.name, cs.name) order by ra.position)
		                   from system_slot_assignment ra left join component ac on ac.id = ra.component_id
		                   left join system cs on cs.id = ra.child_system_id
		                  where ra.slot_id = slots.id and ra.system_id = slots.sys_id), '{}'),
		       coalesce((select array_agg(coalesce(ra.component_id, ra.child_system_id)::text order by ra.position)
		                   from system_slot_assignment ra
		                  where ra.slot_id = slots.id and ra.system_id = slots.sys_id), '{}'),
		       coalesce((select array_agg(ra.child_system_id is not null order by ra.position)
		                   from system_slot_assignment ra
		                  where ra.slot_id = slots.id and ra.system_id = slots.sys_id), '{}'),
		       slots.alternate_id, ca.name, ca.position, rc.id, rc.name
		from slots
		left join choice_alternate ca on ca.id = slots.alternate_id
		left join slot_choice rc on rc.id = ca.choice_id
		order by slots.sys_id, slots.name`, systemIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve health slots of %d systems: %w", len(systemIDs), err)
	}

	type rawSlot struct {
		resolvedSlot
		system      string
		assignedTo  []string
		assignedIDs []string
		isChild     []bool
	}
	var raw []rawSlot
	var assigned, children []string
	for rows.Next() {
		var r rawSlot
		if err := rows.Scan(&r.system, &r.ID, &r.Name, &r.Label, &r.Quorum, &r.Impact,
			&r.assignedTo, &r.assignedIDs, &r.isChild, &r.AlternateID, &r.AlternateName, &r.AlternatePos, &r.ChoiceID, &r.ChoiceName); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan health slot: %w", err)
		}
		raw = append(raw, r)
		for i, id := range r.assignedIDs {
			if r.isChild[i] {
				children = append(children, id)
			} else {
				assigned = append(assigned, id)
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("storage: iterate health slots: %w", err)
	}
	rows.Close()

	// Each assignee's own verdict, read once for every system: keyed by id,
	// not name, since two components could share a name once #627 lands.
	values, causes, err := componentHealthCauses(ctx, q, distinctIDs(assigned))
	if err != nil {
		return nil, err
	}
	// A child counts by its open alarms, never by its recorded health
	// (#3657): health does not move health.
	if len(children) > 0 {
		own, err := systemAlarmInputsMany(ctx, q, distinctIDs(children), true)
		if err != nil {
			return nil, err
		}
		for _, id := range children {
			values[id], causes[id] = health.SystemValueFromAlarms(own[id], false), health.SystemCauseFromAlarms(own[id])
		}
	}
	for _, r := range raw {
		slot := r.resolvedSlot
		slot.Assigned = make([]health.Component, 0, len(r.assignedTo))
		slot.AssignedIDs = append([]string(nil), r.assignedIDs...)
		slot.AssignedChild = r.isChild
		for i, name := range r.assignedTo {
			id := r.assignedIDs[i]
			slot.Assigned = append(slot.Assigned, health.Component{Name: name, Value: values[id], Cause: causes[id]})
		}
		out[r.system] = append(out[r.system], slot)
	}
	return out, nil
}

// splitHealthSlots partitions a system's resolved slots into the two shapes
// health.SystemValueWith takes (#626): the slots that always count
// (system_slot.alternate_id is NULL) and the slots grouped by the choice and
// alternate they belong to, each alternate's slots ordered by
// choice_alternate.position (internal/health.Choice.Active's tie-break).
// Flattening every slot through a single fold, the way the pre-#626
// healthSlots did, is not merely incomplete once a choice exists: an
// all-in-one room's satisfied video-bar alternate would still take the
// system to outage over its component-system alternate's five unstaffed
// slots, because nothing would tell the fold those five are optional.
//
// Building this from a map rather than relying on the query's ORDER BY
// keeping same-choice rows contiguous is deliberate: the query orders by
// slots.name (for the unrelated per-slot report this same read serves), not
// by choice or position, so grouping has to happen here regardless of scan
// order. Choices are then sorted by name and each choice's alternates by
// position for a deterministic, map-iteration-free result.
//
// byID is choices again, keyed by choice_id rather than indexed by name:
// health.Choice carries only a Name (the pure package has no notion of a
// storage id), but two DISTINCT choices can share one, a system inheriting
// a standard-owned "conferencing" while also declaring its own ad-hoc
// "conferencing" (slot_choice_name_key is scoped to one owner arc, not
// globally). A caller building a name-keyed lookup from choices alone would
// silently collapse the two; byID is what lets explainSlot (SystemHealth)
// resolve a slot's active status by the same id resolvedSlot already
// carries instead.
func splitHealthSlots(rs []resolvedSlot) (unconditional []health.Slot, choices []health.Choice, byID map[string]health.Choice) {
	type altGroup struct {
		name  string
		pos   int
		slots []health.Slot
	}
	choiceNames := map[string]string{}              // choice id -> name
	choiceAlts := map[string]map[string]*altGroup{} // choice id -> alternate id -> group

	for _, r := range rs {
		slot := health.Slot{Name: r.Name, Quorum: r.Quorum, Impact: r.Impact, Assigned: r.Assigned}
		if r.ChoiceID == nil {
			unconditional = append(unconditional, slot)
			continue
		}
		cid, aid := *r.ChoiceID, *r.AlternateID
		choiceNames[cid] = *r.ChoiceName
		if choiceAlts[cid] == nil {
			choiceAlts[cid] = map[string]*altGroup{}
		}
		g := choiceAlts[cid][aid]
		if g == nil {
			pos := 0
			if r.AlternatePos != nil {
				pos = *r.AlternatePos
			}
			g = &altGroup{name: *r.AlternateName, pos: pos}
			choiceAlts[cid][aid] = g
		}
		g.slots = append(g.slots, slot)
	}

	cids := make([]string, 0, len(choiceNames))
	for cid := range choiceNames {
		cids = append(cids, cid)
	}
	sort.Slice(cids, func(i, j int) bool { return choiceNames[cids[i]] < choiceNames[cids[j]] })

	for _, cid := range cids {
		groups := choiceAlts[cid]
		alts := make([]altGroup, 0, len(groups))
		for _, g := range groups {
			alts = append(alts, *g)
		}
		sort.Slice(alts, func(i, j int) bool { return alts[i].pos < alts[j].pos })
		out := health.Choice{Name: choiceNames[cid]}
		for _, g := range alts {
			out.Alternates = append(out.Alternates, health.Alternate{Name: g.name, Slots: g.slots})
		}
		choices = append(choices, out)
		if byID == nil {
			byID = make(map[string]health.Choice, len(cids))
		}
		byID[cid] = out
	}
	return unconditional, choices, byID
}

// SystemHealth reports a system's current verdict, the slots that produced it,
// and its recorded transitions inside window, counted back from the DATABASE's
// clock rather than the server's (#719, tsSince); a zero window returns the
// whole history. The system must be in the read scope; out of scope is the
// non-disclosing ErrSystemNotFound.
//
// The verdict is the rollup of the slots served beside it, not the last recorded
// value. The two agree whenever the trigger set is complete, and where they would
// disagree the resolved slots are the honest answer: a system that conforms to a
// standard whose slots nobody has staffed is broken from the moment it exists.
// "The slots served beside it" is the flat list, not the fold's inputs
// directly: a choice's non-active alternate still serves its slots here
// (each with Active false, HealthSlot), so the verdict can be healthy while
// the list beside it shows impaired rows, and Active is what tells the two
// apart rather than that being a disagreement.
//
// read admits the system; compRead decides which components the report may
// name. Every component name, id and alarm it carries, in the members and in
// each slot's assigned_to, down and alarms, is one compRead admits (#458,
// #3021). The verdict, the reason and each slot's counts are the system's own,
// over every assignee whether the caller may read it or not, so they are the
// same for everyone who may read the system: the rule a location's report
// follows for the systems beneath it (#2487).
func (p *PG) SystemHealth(ctx context.Context, systemName string, rng HealthRange, read, compRead scope.Set) (*HealthReport, error) {
	if err := checkScopeWiring(compRead, "component"); err != nil {
		return nil, err
	}
	// Resolved once, here, rather than through ownerInScope (which does the
	// same lookup but discards the id): every read below, including
	// healthTransitions, binds sys.ID, never re-derived from systemName once
	// it might no longer be unique (#627). rep.OwnerID keeps echoing the
	// caller's own reference, unchanged. scopedByNameInScope, not
	// scopedByName-then-inScopeTree: ruling 2 requires ambiguity judged
	// inside read, not fleet-wide, since a name unique within this caller's
	// own scope must resolve even when an unrelated out-of-scope row shares
	// it.
	sys, err := scopedByNameInScope(ctx, p.pool, systemConfig, systemName, "system", read)
	if err != nil {
		return nil, err
	}
	rep := &HealthReport{OwnerKind: "system", OwnerID: systemName, Slots: []HealthSlot{}}
	slots, err := p.resolveHealthSlots(ctx, p.pool, sys.ID)
	if err != nil {
		return nil, err
	}
	unconditional, choices, choicesByID := splitHealthSlots(slots)
	fromAlarms, err := p.systemHealthFromAlarms(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	own, err := systemAlarmInputs(ctx, p.pool, sys.ID, fromAlarms)
	if err != nil {
		return nil, err
	}
	if fromAlarms {
		// The recorded health, its cause and root (#3656): every write that
		// moves a system's alarms or slots records it, so the page reads what
		// the history holds. The reason names the alarm holding it.
		if err := rep.setRecorded(ctx, p.pool, "system", sys.ID); err != nil {
			return nil, err
		}
		rep.Reason = health.SystemReasonFromAlarms(own, unconditional, choices)
	} else {
		rep.Verdict = health.SystemValueWithAlarms(unconditional, choices, own).String()
		if err := rep.setCause(ctx, p.pool, rep.Verdict, health.SystemCauseWithAlarms(unconditional, choices, own)); err != nil {
			return nil, err
		}
		rep.Reason = health.SystemReasonWithAlarms(unconditional, choices, own)
	}
	// The system's own open alarms (#3204), each naming its slots and, within
	// compRead, the members it evaluated: what the Why strip reads.
	if rep.Alarms, err = p.openSystemAlarms(ctx, p.pool, sys.ID, compRead, read); err != nil {
		return nil, err
	}
	if rep.Members, err = p.healthMembers(ctx, p.pool, sys.ID, compRead); err != nil {
		return nil, err
	}
	children, err := p.healthChildMembers(ctx, p.pool, sys.ID, read)
	if err != nil {
		return nil, err
	}
	rep.Members = append(rep.Members, children...)
	// The same choices splitHealthSlots just grouped for the verdict name
	// which alternate is active in each, so explainSlot can mark every slot
	// with whether it is the reason the verdict reads what it does or a
	// roads-not-taken alternate's slot: the report would otherwise repeat
	// the pre-#626 contradiction the fold itself was built to fix, just one
	// level lower, listing an unbuilt alternate's slots as impaired beside a
	// verdict that already knows to ignore them. Keyed by choice id
	// (choicesByID), not name: a system can reach two distinct choices that
	// happen to share a name (its standard's and its own ad-hoc one), and a
	// name-keyed lookup would silently collapse them.
	activeAlt := map[string]string{} // choice id -> its active alternate's name
	for cid, c := range choicesByID {
		if active, ok := c.Active(); ok {
			activeAlt[cid] = active.Name
		}
	}
	// The slots name only the assignees the reader may read, a component by
	// compRead (#3021) and a child system by read (#3657), as the members do
	// (#458): one statement per kind, never a check per name. The counts and the verdict above stay over every assignee.
	readable, err := readableAssignees(ctx, p.pool, slots, compRead, read)
	if err != nil {
		return nil, err
	}
	for i := range slots {
		row, err := p.explainSlot(ctx, p.pool, slots[i], activeAlt, readable, compRead, read)
		if err != nil {
			return nil, err
		}
		rep.Slots = append(rep.Slots, row)
	}
	var carried string
	if rep.Transitions, carried, err = healthTransitions(ctx, p.pool, "system", sys.ID, rng); err != nil {
		return nil, err
	}
	if rep.CarriedIn, err = healthCarriedIn(ctx, p.pool, "system", sys.ID, rng); err != nil {
		return nil, err
	}
	if rep.CarriedIn == "" {
		rep.CarriedIn = carried
	}
	if rep.FirstRecorded, err = healthFirstRecorded(ctx, p.pool, "system", sys.ID); err != nil {
		return nil, err
	}
	return rep, nil
}

// systemMember is one member row of a system and the slot it fills there.
type systemMember struct {
	id, name string
	slot     string // the name of the slot it fills here; empty when none
}

// systemMembersOf lists the members of a system the caller may read, ordered by
// name, each with the slot it fills in this system (a component fills at most
// one per system, #626). The component scope is injected into the query through
// the same read filter every derived component read uses, never filtered in Go
// afterwards: a member the caller cannot read is never fetched (#458).
func systemMembersOf(ctx context.Context, q txQuerier, systemID string, read scope.Set) ([]systemMember, error) {
	if read.Empty() {
		return nil, nil
	}
	cols := `select c.id, c.name,
		       coalesce((select r.name from system_slot_assignment ra join system_slot r on r.id = ra.slot_id
		                 where ra.system_id = m.system_id and ra.component_id = m.component_id
		                 order by r.name limit 1), '')
		from system_member m join component c on c.id = m.component_id
		where m.system_id = $1::uuid`
	order := ` order by c.name, c.id`
	sql, args := cols+order, []any{systemID}
	if !read.All {
		f := newReadFilter(componentTable, read, 2)
		if f.With == "" {
			return nil, nil // every scope root is malformed: nothing is in scope
		}
		sql = f.With + ` ` + cols + ` and ` + f.Pred("c.id") + order
		args = append(args, f.Args...)
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: system members %q: %w", systemID, err)
	}
	defer rows.Close()
	var out []systemMember
	for rows.Next() {
		var m systemMember
		if err := rows.Scan(&m.id, &m.name, &m.slot); err != nil {
			return nil, fmt.Errorf("storage: scan system member: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// healthMembers is every member of a system the caller may read, for its health report: its own
// health (unknown for a component nothing has observed, as the members read and
// the fleet view's dots say), the slot it fills, and its open alarms, slotted or
// not (#2459). A read: it records nothing.
func (p *PG) healthMembers(ctx context.Context, q txQuerier, systemID string, read scope.Set) ([]HealthMember, error) {
	members, err := systemMembersOf(ctx, q, systemID, read)
	if err != nil {
		return nil, err
	}
	out := make([]HealthMember, 0, len(members))
	if len(members) == 0 {
		return out, nil
	}
	ids := make([]string, len(members))
	for i, m := range members {
		ids[i] = m.id
	}
	// Two set-based reads keyed by the in-scope member ids, not two per member.
	type rankObs struct {
		effects  []string
		observed bool
	}
	byID := make(map[string]rankObs, len(members))
	rows, err := q.Query(ctx, `
		select i.id::text,
		       coalesce((select array_agg(l.health_effect) from alarm a join severity_level l on l.name = a.severity
		                 where a.component_id = i.id and a.cleared_at is null), '{}'),
		       `+componentObservedSQL("i.id")+`
		from unnest($1::uuid[]) as i(id)`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: member health %q: %w", systemID, err)
	}
	for rows.Next() {
		var id string
		var ro rankObs
		if err := rows.Scan(&id, &ro.effects, &ro.observed); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan member health: %w", err)
		}
		byID[id] = ro
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: member health %q: %w", systemID, err)
	}
	alarmsByID, err := p.activeAlarmsFor(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		ro := byID[m.id]
		v := health.ComponentValue(ro.effects)
		h := v.String()
		if v == health.Healthy && !ro.observed {
			h = "unknown"
		}
		alarms := alarmsByID[m.id]
		if alarms == nil {
			alarms = []Alarm{}
		}
		out = append(out, HealthMember{Kind: "component", Name: m.name, ID: m.id, Health: h, OutsideSlot: m.slot == "", Slot: m.slot, Alarms: alarms})
	}
	return out, nil
}

// LocationHealth reports a location's current verdict, the systems beneath it
// with theirs, and its recorded transitions. The systems are the drill-down: a
// degraded location names which system is at fault, and the system health read
// names the slot, which occupant is down, and the alarm.
//
// read is the caller's location read scope, which admits the location; sysRead
// is its system read scope, which decides the drill-down (#2487). A system
// beneath the location that the caller cannot list or open is never fetched,
// so the drill-down names exactly what the system list and get would serve,
// whatever grant shape admitted the location (a self location grant reaches no
// system placed in it).
//
// The verdict is the location's own health, folded live over every system
// beneath it whether the caller may open it or not (ADR-2487), the health its
// recorded transitions trace: a location the caller may read reports its own
// health truthfully, as a system's report does over members the caller cannot
// open (#458). So the verdict is never better than a system the drill-down
// shows, and may be worse when the system at fault is one the caller cannot
// open.
func (p *PG) LocationHealth(ctx context.Context, locationName string, rng HealthRange, read, sysRead scope.Set) (*HealthReport, error) {
	if err := checkScopeWiring(sysRead, "system"); err != nil {
		return nil, err
	}
	// Resolved once via scopedByNameInScope, not scopedByName-then-
	// inScopeTree (see SystemHealth's comment; ruling 2, #627); rep.OwnerID
	// keeps echoing the caller's own reference, unchanged.
	loc, err := scopedByNameInScope(ctx, p.pool, locationConfig, locationName, "location", read)
	if err != nil {
		return nil, err
	}
	rep := &HealthReport{OwnerKind: "location", OwnerID: locationName, Systems: []HealthSystem{}}
	verdict, systems, err := p.subtreeSystemHealth(ctx, p.pool, loc.ID, sysRead)
	if err != nil {
		return nil, err
	}
	rep.Verdict, rep.Systems = verdict.String(), systems
	if _, cause, err := p.locationHealthCause(ctx, p.pool, loc.ID); err != nil {
		return nil, err
	} else if err := rep.setCause(ctx, p.pool, rep.Verdict, cause); err != nil {
		return nil, err
	}
	var carried string
	if rep.Transitions, carried, err = healthTransitions(ctx, p.pool, "location", loc.ID, rng); err != nil {
		return nil, err
	}
	if rep.CarriedIn, err = healthCarriedIn(ctx, p.pool, "location", loc.ID, rng); err != nil {
		return nil, err
	}
	if rep.CarriedIn == "" {
		rep.CarriedIn = carried
	}
	if rep.FirstRecorded, err = healthFirstRecorded(ctx, p.pool, "location", loc.ID); err != nil {
		return nil, err
	}
	return rep, nil
}

// ComponentHealthReport reports one component's own current verdict (the live
// read ComponentHealth makes, "unknown" for a device nothing has observed) and
// its recorded transitions inside rng. Resolved once through
// scopedByNameInScope, as SystemHealth does: an out-of-scope or absent name is
// the same non-disclosing ErrComponentNotFound.
func (p *PG) ComponentHealthReport(ctx context.Context, componentName string, rng HealthRange, read scope.Set) (*HealthReport, error) {
	c, err := scopedByNameInScope(ctx, p.pool, componentConfig, componentName, "component", read)
	if err != nil {
		return nil, err
	}
	rep := &HealthReport{OwnerKind: "component", OwnerID: componentName, Slots: []HealthSlot{}, Systems: []HealthSystem{}}
	if rep.Verdict, err = p.ComponentHealth(ctx, c.ID); err != nil {
		return nil, err
	}
	if _, cause, err := p.componentHealthCause(ctx, p.pool, c.ID); err != nil {
		return nil, err
	} else if err := rep.setCause(ctx, p.pool, rep.Verdict, cause); err != nil {
		return nil, err
	}
	var carried string
	if rep.Transitions, carried, err = healthTransitions(ctx, p.pool, "component", c.ID, rng); err != nil {
		return nil, err
	}
	if rep.CarriedIn, err = healthCarriedIn(ctx, p.pool, "component", c.ID, rng); err != nil {
		return nil, err
	}
	if rep.CarriedIn == "" {
		rep.CarriedIn = carried
	}
	if rep.FirstRecorded, err = healthFirstRecorded(ctx, p.pool, "component", c.ID); err != nil {
		return nil, err
	}
	return rep, nil
}

// readableAssignees is the ids, among every slot's assignees, that the reader
// may read: a component by compRead, a child system by sysRead (#3657). One
// statement for each kind the slots hold (inScopeIDs).
func readableAssignees(ctx context.Context, q querier, slots []resolvedSlot, compRead, sysRead scope.Set) (map[string]bool, error) {
	var comps, children []string
	for _, r := range slots {
		for i, id := range r.AssignedIDs {
			if r.AssignedChild[i] {
				children = append(children, id)
			} else {
				comps = append(comps, id)
			}
		}
	}
	out, err := inScopeIDs(ctx, q, componentTable, comps, compRead)
	if err != nil {
		return nil, err
	}
	kids, err := inScopeIDs(ctx, q, systemTable, children, sysRead)
	if err != nil {
		return nil, err
	}
	for id := range kids {
		out[id] = true
	}
	return out, nil
}

// explainSlot turns a resolved slot into the report row, adding the causing chain
// when the slot is impaired: which assigned components or child systems are not
// occupying their slot (down), and which active alarms took them down. A satisfied slot needs
// no explanation, so it costs no alarm read. activeAlt is the choice-id to
// active-alternate-name lookup SystemHealth built from the same
// splitHealthSlots grouping the verdict itself folds, so a slot's Active flag
// can never disagree with what actually decided the verdict. Keyed by id, not
// name: two distinct choices (a system's own and its standard's) can share a
// name, and a name-keyed lookup would answer for the wrong one.
//
// readable is the assignee ids the caller may read: AssignedTo, Down and Alarms
// name only those, and an unreadable assignee's alarms are never read (#3021).
// Satisfying, Short, Spare and Impaired count every assignee, so the row agrees
// with the verdict whoever reads it: a reader told of fewer names than the
// counts imply learns that an assignee is outside its scope, never which.
func (p *PG) explainSlot(ctx context.Context, q txQuerier, r resolvedSlot, activeAlt map[string]string, readable map[string]bool, compRead, sysRead scope.Set) (HealthSlot, error) {
	slot := health.Slot{Name: r.Name, Quorum: r.Quorum, Impact: r.Impact, Assigned: r.Assigned}
	var choiceName, altName string
	active := true // unconditional: always counts
	if r.ChoiceID != nil {
		choiceName, altName = *r.ChoiceName, *r.AlternateName
		active = activeAlt[*r.ChoiceID] == altName
	}
	row := HealthSlot{
		Name:       r.Name,
		Label:      r.Label,
		Impact:     r.Impact,
		Quorum:     r.Quorum,
		Satisfying: slot.Satisfying(),
		Short:      slot.Short(),
		Spare:      slot.Spare(),
		Impaired:   slot.Impaired(),
		AssignedTo: make([]string, 0, len(r.Assigned)),
		Down:       []string{},
		Alarms:     []Alarm{},
		Choice:     choiceName,
		Alternate:  altName,
		Active:     active,
	}
	for i, c := range r.Assigned {
		if readable[r.AssignedIDs[i]] {
			row.AssignedTo = append(row.AssignedTo, c.Name)
		}
	}
	row.Hidden = len(r.Assigned) - len(row.AssignedTo)
	if !row.Impaired {
		return row, nil
	}

	for i, c := range r.Assigned {
		if c.Occupies() || !readable[r.AssignedIDs[i]] {
			continue
		}
		row.Down = append(row.Down, c.Name)
		// r.AssignedIDs[i] is the same assignee: resolvedSlot keeps the two
		// slices built together (resolveHealthSlots), so an id-by-name
		// re-lookup here, ambiguous once #627 lands, is never needed.
		var alarms []Alarm
		var err error
		if r.AssignedChild[i] {
			alarms, err = p.openSystemAlarms(ctx, q, r.AssignedIDs[i], compRead, sysRead)
		} else {
			alarms, err = p.activeAlarms(ctx, q, r.AssignedIDs[i])
		}
		if err != nil {
			return row, err
		}
		row.Alarms = append(row.Alarms, alarms...)
	}
	// The slot may be short-staffed rather than broken: nobody was assigned at
	// all, so nobody is "down" and there is no alarm to name.
	return row, nil
}

// subtreeSystemHealth reads, in one statement, the verdict of every system
// placed anywhere under a location and the systems among them that read
// admits, ordered by name, each with its recorded verdict. It returns the fold
// of every verdict, worst wins (the location's own health, read live), and the
// admitted systems (the drill-down). One statement, so the fold and the
// drill-down are one snapshot: the location never reads better than a system
// it lists.
//
// The fold is over every system on purpose (ADR-2487), and only the verdicts
// leave the database for it. The system read scope is injected into the query
// through the same read filter every derived system read uses, never filtered
// in Go afterwards: a system the caller cannot read is never fetched (#2487, as
// systemMembersOf holds for #458). Takes the location's id directly (see
// activeAlarmSeverities).
func (p *PG) subtreeSystemHealth(ctx context.Context, q txQuerier, locationID string, read scope.Set) (health.Value, []HealthSystem, error) {
	with, shown, args := "", "true", []any{locationID, healthKey}
	switch {
	case read.All:
	case read.Empty():
		shown = "false"
	default:
		f := newReadFilter(systemTable, read, 3)
		if f.cte == "" {
			shown = "false" // every scope root is malformed: nothing is in scope
			break
		}
		with = `, ` + f.cte
		shown = f.Pred("s.id")
		args = append(args, f.Args...)
	}
	rows, err := q.Query(ctx, `
		with recursive subtree as (
			select id from location where id = $1::uuid
			union
			select c.id from location c join subtree s on c.parent_id = s.id
		)`+with+`,
		subtree_system as (
			select s.id, s.name, s.label, s.location_id, coalesce((
				select sd.value #>> '{}' from property sd
				where sd.system_id = s.id and sd.property_type_id = (select id from property_type_in_effect() property_type where name = $2) and sd.instance = ''
				  and sd.provenance = 'calculated'
				order by sd.id desc
				limit 1
			), 'healthy') as verdict, `+shown+` as shown
			from system s
			where s.location_id in (select id from subtree)
		)
		select f.verdicts, s.id, s.name, s.label, s.location_id, s.verdict
		from (select coalesce(array_agg(verdict), '{}') as verdicts from subtree_system) f
		left join subtree_system s on s.shown
		order by s.name`, args...)
	if err != nil {
		return health.Healthy, nil, fmt.Errorf("storage: subtree system health %q: %w", locationID, err)
	}
	defer rows.Close()

	out := []HealthSystem{}
	var locIDs []*string
	var verdicts []string
	for rows.Next() {
		var id, name, label, verdict, loc *string
		if err := rows.Scan(&verdicts, &id, &name, &label, &loc, &verdict); err != nil {
			return health.Healthy, nil, fmt.Errorf("storage: scan subtree system health %q: %w", locationID, err)
		}
		if id == nil {
			continue // the one fold row, with no system shown beside it
		}
		s := HealthSystem{ID: *id, Name: *name, Verdict: *verdict}
		if label != nil {
			s.Label = *label
		}
		out = append(out, s)
		locIDs = append(locIDs, loc)
	}
	if err := rows.Err(); err != nil {
		return health.Healthy, nil, err
	}
	rows.Close()
	values := make([]health.Value, 0, len(verdicts))
	for _, v := range verdicts {
		values = append(values, health.ParseValue(v))
	}
	fold := health.RollUp(values)
	if len(out) == 0 {
		return fold, out, nil
	}
	sysIDs := make([]string, 0, len(out))
	var placeIDs []string
	for i, s := range out {
		sysIDs = append(sysIDs, s.ID)
		if locIDs[i] != nil {
			placeIDs = append(placeIDs, *locIDs[i])
		}
	}
	sysPaths, err := PathsOf(ctx, q, systemTable, sysIDs)
	if err != nil {
		return health.Healthy, nil, err
	}
	locPaths, err := PathsOf(ctx, q, locationTable, placeIDs)
	if err != nil {
		return health.Healthy, nil, err
	}
	for i := range out {
		out[i].Path = strings.Join(sysPaths[out[i].ID], ".")
		if locIDs[i] != nil {
			out[i].Location = strings.Join(locPaths[*locIDs[i]], ".")
		}
	}
	return fold, out, nil
}

// healthTransitions reads an owner's recorded transitions inside window, oldest-first:
// the same ordered flip sequence the reachability strip reads, on the owner arc
// rather than the component-and-instance one. ownerID follows recordHealth's
// contract (see ownerArcExprN): an id for component/system/location, a name for
// outpost. The window's boundary is the database's own (tsSince, #719).
func healthTransitions(ctx context.Context, q txQuerier, ownerKind, ownerID string, rng HealthRange) ([]HealthTransition, string, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, "", err
	}
	owner := fmt.Sprintf(`%s = %s and property_type_id = (select id from property_type_in_effect() property_type where name = $2) and instance = ''
		  and provenance = 'calculated'`, col, ownerArcExprN(ownerKind, 1))
	var sql string
	var args []any
	if rng.Since.IsZero() && rng.Window > 0 {
		// The default window (#2735): one statement decides its start on the
		// database's clock and reads both the transitions inside it and the newest
		// transition before it, the health carried in, so the two can never disagree
		// about where the window opened. The carried-in row is flagged.
		args = []any{ownerID, healthKey, rng.Window.Seconds()}
		until := ""
		if !rng.Until.IsZero() {
			args = append(args, rng.Until)
			until = fmt.Sprintf(" and ts <= $%d", len(args))
		}
		sql = fmt.Sprintf(`with b as (select now() - make_interval(secs => $3) as since)
			(select ts, value #>> '{}', false as carried, id, coalesce(cause, '') as cause, coalesce(root_alarm_id::text, '') as root from property, b where %[1]s and ts >= b.since%[2]s)
			union all
			(select ts, value #>> '{}', true, id, coalesce(cause, ''), coalesce(root_alarm_id::text, '') from property, b where %[1]s and ts < b.since order by ts desc, id desc limit 1)
			order by carried desc, ts asc, id asc`, owner, until)
	} else {
		var bound string
		bound, args = rng.predicate("ts", ownerID, healthKey)
		sql = fmt.Sprintf(`select ts, value #>> '{}', false, id, coalesce(cause, ''), coalesce(root_alarm_id::text, '') from property where %s and %s order by ts asc, id asc`, owner, bound)
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, "", fmt.Errorf("storage: health transitions %s/%s: %w", ownerKind, ownerID, err)
	}
	defer rows.Close()

	out := []HealthTransition{}
	carried := ""
	for rows.Next() {
		var t HealthTransition
		var isCarried bool
		var id int64
		if err := rows.Scan(&t.TS, &t.Value, &isCarried, &id, &t.Cause, &t.RootAlarmID); err != nil {
			return nil, "", fmt.Errorf("storage: scan health transition %s/%s: %w", ownerKind, ownerID, err)
		}
		if isCarried {
			carried = t.Value
			continue
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	rows.Close()
	// Each named root's component, once per root (#3102).
	names := map[string][2]string{}
	for i := range out {
		r := out[i].RootAlarmID
		if r == "" {
			continue
		}
		n, ok := names[r]
		if !ok {
			id, name, err := rootComponentOf(ctx, q, r)
			if err != nil {
				return nil, "", err
			}
			n = [2]string{id, name}
			names[r] = n
		}
		out[i].RootComponentID, out[i].RootComponentName = n[0], n[1]
	}
	return out, carried, nil
}

// healthFirstRecorded is the timestamp of the owner's first recorded transition, nil
// when none exists: one aggregate on the same index the transitions read.
func healthFirstRecorded(ctx context.Context, q txQuerier, ownerKind, ownerID string) (*time.Time, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, err
	}
	sql := fmt.Sprintf(`select min(ts) from property
		where %s = %s and property_type_id = (select id from property_type_in_effect() property_type where name = $2) and instance = ''
		  and provenance = 'calculated'`, col, ownerArcExprN(ownerKind, 1))
	var first *time.Time
	if err := q.QueryRow(ctx, sql, ownerID, healthKey).Scan(&first); err != nil {
		return nil, fmt.Errorf("storage: first health %s/%s: %w", ownerKind, ownerID, err)
	}
	return first, nil
}

// healthCarriedIn is the health in force at an explicit rng.Since (#2425): the
// newest recorded transition strictly before it, or "" when the range has no
// explicit Since or nothing was recorded before it. The default window's
// carried-in health comes with its transitions, from the one statement that
// decides that window's start on the database's clock (healthTransitions,
// #2735). One indexed row, however long ago.
func healthCarriedIn(ctx context.Context, q txQuerier, ownerKind, ownerID string, rng HealthRange) (string, error) {
	if rng.Since.IsZero() {
		return "", nil
	}
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return "", err
	}
	sql := fmt.Sprintf(`select value #>> '{}' from property
		where %s = %s and property_type_id = (select id from property_type_in_effect() property_type where name = $2) and instance = ''
		  and provenance = 'calculated' and ts < $3
		order by ts desc, id desc limit 1`, col, ownerArcExprN(ownerKind, 1))
	var v string
	err = q.QueryRow(ctx, sql, ownerID, healthKey, rng.Since).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: health carried in %s/%s: %w", ownerKind, ownerID, err)
	}
	return v, nil
}

// refSet is the small dedupe-and-order helper the recompute leans on: the
// affected sets are unions from several queries, and the visit order must be
// deterministic. Keyed by id, not name (nameSet's #627 replacement): two
// distinct owners can share a name, but never an id, so keying on the name
// would silently collapse them into one visit.
type refSet map[string]string // id -> name

func newRefSet(refs []ownerRef) refSet {
	s := make(refSet, len(refs))
	s.add(refs...)
	return s
}

func (s refSet) add(refs ...ownerRef) {
	for _, r := range refs {
		if r.ID != "" {
			s[r.ID] = r.Name
		}
	}
}

func (s refSet) sorted() []ownerRef {
	ids := make([]string, 0, len(s))
	for id := range s {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]ownerRef, len(ids))
	for i, id := range ids {
		out[i] = ownerRef{ID: id, Name: s[id]}
	}
	return out
}

// refIDs projects a []ownerRef to its ids, for binding into a `= any($1::uuid[])`
// parameter.
func refIDs(refs []ownerRef) []string {
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = r.ID
	}
	return out
}

// scanNames drains a single-text-column result into a slice.
func scanNames(rows pgx.Rows, what string) ([]string, error) {
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("storage: scan %s: %w", what, err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate %s: %w", what, err)
	}
	return out, nil
}

// scanOwnerRefs drains an (id, name) two-column result into ownerRefs.
func scanOwnerRefs(rows pgx.Rows, what string) ([]ownerRef, error) {
	var out []ownerRef
	for rows.Next() {
		var r ownerRef
		if err := rows.Scan(&r.ID, &r.Name); err != nil {
			return nil, fmt.Errorf("storage: scan %s: %w", what, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate %s: %w", what, err)
	}
	return out, nil
}
