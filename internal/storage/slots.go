package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/updatemask"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// SystemSlot is a slot a system needs filled, declared either on a standard (and
// inherited by every conforming system) or directly on one system.
type SystemSlot struct {
	ID        string
	OwnerKind string // standard | system
	OwnerID   string // the standard id or the system name
	Name      string
	Label     string
	Quorum    int
	// AcceptedTypes is the component_type names the slot's typed-slot guard
	// accepts (a component's product's component_type_id must fall within one
	// of these subtrees, self-inclusive); empty means any type. PinnedProducts
	// optionally narrows further to specific products within an accepted type;
	// empty means any product of an accepted type. This pair is what
	// AssignSlot checks (#626); once assigned, an occupant satisfies the slot
	// unless its own verdict is outage (internal/health); a merely degraded
	// occupant still counts.
	AcceptedTypes  []string
	PinnedProducts []string
	// Capacity is the most components the slot will accept, an optional upper
	// bound above Quorum's floor; nil means unbounded. A pointer so "omitted"
	// (leave whatever is already declared alone) is distinguishable from "an
	// explicit small number": SetSystemSlot otherwise wholesale-replaces a
	// declaration on every write, which would silently reset capacity to
	// unbounded on any edit that does not resend it.
	Capacity *int
	// PositionLabels names each position within the slot, by index (position 1
	// is PositionLabels[0]); empty means unlabeled. Unlike Capacity this
	// wholesale-replaces on every write, the same rule AcceptedTypes and
	// PinnedProducts already follow: a label set is a list, not a single bound,
	// and there is no "leave unchanged" reading for one.
	PositionLabels []string
	// AlternateID is the choice_alternate this slot joins (#626); nil means
	// unconditional. It is the id the write stores and the audit
	// before/after images (systemSlotCols) record a change to.
	AlternateID *string
	// Alternate is the same membership as an address, "choice-name/alternate-name",
	// empty when the slot is unconditional: the exact form the write body
	// takes, so a read round-trips into a write without translation. Every
	// read fills it (#640); a field a caller can write and no caller can
	// read is not a contract, and it cannot be confirmed by the generated
	// client or the CLI.
	Alternate string
	// ExpectedInput is the input a display or projector slot is expected to
	// show (#3206): a declaration a standard rule reads as
	// slot.<name>.expected_input, empty when none is declared. On a system's
	// read of a standard's slot, the system's override when it has one.
	ExpectedInput string
	// Holds is what fills the slot (#3657): components, or systems, each a
	// child of the system the slot is in.
	Holds string
	// AcceptedStandards is the standards a child filling a slot that holds
	// systems must be built to; empty accepts any child, one built to no
	// standard among them.
	AcceptedStandards []string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// The field names a slot declaration patches, spelled the way the wire body
// spells them, because an update_mask path IS a wire field name (#666). They
// are constants rather than literals at each site so a write-set check and the
// mask the API resolves can never drift into naming different fields, which
// would silently stop writing one.
const (
	SlotFieldLabel          = "label"
	SlotFieldQuorum         = "quorum"
	SlotFieldCapacity       = "capacity"
	SlotFieldPositionLabels = "position_labels"
	SlotFieldAcceptedTypes  = "accepted_types"
	SlotFieldPinnedProducts = "pinned_products"
	SlotFieldAlternate      = "alternate"
	SlotFieldExpectedInput  = "expected_input"
	SlotFieldHolds          = "holds"
	// SlotFieldAcceptedStandards is the standards a slot that holds systems
	// accepts (#3657).
	SlotFieldAcceptedStandards = "accepted_standards"
)

// SlotPatchFields is every field a slot declaration lets a write set, in the
// order a refusal lists them.
var SlotPatchFields = []string{
	SlotFieldLabel, SlotFieldQuorum, SlotFieldCapacity, SlotFieldPositionLabels,
	SlotFieldAcceptedTypes, SlotFieldPinnedProducts, SlotFieldAlternate, SlotFieldExpectedInput,
	SlotFieldHolds, SlotFieldAcceptedStandards,
}

// SystemSlotSpec is the declaration input. Which of its fields a write writes
// is Write's business: a field outside the write set keeps whatever the slot
// already has, or, when the write creates the slot, takes its default.
type SystemSlotSpec struct {
	Name  string
	Label string
	// Quorum is how many members the slot needs; nil leaves it, and a new
	// slot needs one. 0 makes the slot optional (#3696): the system does not
	// need it, so neither an empty slot nor a fault in it means anything to
	// the system.
	Quorum         *int
	AcceptedTypes  []string
	PinnedProducts []string
	Capacity       *int
	PositionLabels []string
	// AlternateID joins this slot to one alternate of a choice (#626): nil
	// means "the caller did not mention this field", so an update leaves
	// whatever is already declared alone, the same reading Capacity already
	// gets one field up. A pointer to "" is the explicit detach path
	// (unconditional); a
	// pointer to a choice_alternate.id joins that alternate. This is nil, a
	// pointer to empty, or a pointer to a value on purpose: a plain string
	// (the pre-#626-fix-round shape) cannot tell "omitted" apart from
	// "explicitly detach" once both would write NULL, and every write that
	// wholesale-replaced this field silently promoted a slot from
	// conditional to mandatory on any edit that did not resend it, the exact
	// failure amendment 7.1 blocked on the DELETE path re-entering through
	// the UPDATE path. Set from a choice_alternate.id the caller already
	// resolved (a template create returns the ids its choices created, the API
	// layer resolves a "choice/alternate" wire reference through
	// PG.ResolveAlternate before building this spec), never from a raw name
	// the write itself would have to look up: the composite FK
	// (system_slot_alternate_fk) is what refuses an id that belongs to a
	// different owner, mapped to ErrSlotRefNotFound the same way an unknown
	// accepted type or pinned product is.
	AlternateID *string
	// ExpectedInput is the slot's expected input declaration (#3206); empty
	// leaves it unset, and a masked empty value clears it.
	ExpectedInput string
	// Holds is what fills the slot (#3657): components or systems; empty
	// leaves it, and a new slot holds components.
	Holds string
	// AcceptedStandards is the standards a child filling a slot that holds
	// systems must be built to, by name; written whole.
	AcceptedStandards []string
	// Write is the resolved update_mask (#666): the fields this write
	// writes. NIL means the caller sent no mask, which AIP-134 reads as the
	// implied mask of the fields the spec populated, and which is what every
	// caller that predates the mask gets. A NON-NIL empty set is a caller
	// naming no fields, and writes nothing.
	Write updatemask.Fields
	// MustExist refuses a write of a slot the owner does not declare
	// (ErrSlotNotFound) instead of declaring it (#4208).
	MustExist bool
}

// Populated is the spec's implied mask: the fields it carries a non-empty
// value for, AIP-134's reading of an absent update_mask. Exported because the
// API resolves the wire mask against the same spec it is about to write, so
// "populated" is defined once for both layers rather than once per layer, where
// the two definitions would drift.
//
// Quorum, Capacity and AlternateID count as populated whenever the POINTER is set,
// including a pointer to the empty string: the empty string is already this
// house's explicit-clear sentinel for an optional reference (emptyPtrToNil,
// internal/api/products.go), and reading it as unpopulated would take the
// detach path away.
func (s SystemSlotSpec) Populated() updatemask.Fields {
	p := updatemask.Fields{}
	set := func(name string, on bool) {
		if on {
			p[name] = true
		}
	}
	set(SlotFieldLabel, s.Label != "")
	set(SlotFieldQuorum, s.Quorum != nil)
	set(SlotFieldCapacity, s.Capacity != nil)
	set(SlotFieldPositionLabels, len(s.PositionLabels) > 0)
	set(SlotFieldAcceptedTypes, len(s.AcceptedTypes) > 0)
	set(SlotFieldPinnedProducts, len(s.PinnedProducts) > 0)
	set(SlotFieldAlternate, s.AlternateID != nil)
	set(SlotFieldExpectedInput, s.ExpectedInput != "")
	set(SlotFieldHolds, s.Holds != "")
	set(SlotFieldAcceptedStandards, len(s.AcceptedStandards) > 0)
	return p
}

// writeFields is the write set this spec actually writes: the explicit mask
// when the caller resolved one, otherwise the implied mask over what the spec
// populated.
func (s SystemSlotSpec) writeFields() updatemask.Fields {
	if s.Write != nil {
		return s.Write
	}
	return updatemask.Implied(s.Populated())
}

// EffectiveSlot is one slot resolved for a system: the declaration plus who fills
// it here. FromStandard distinguishes a slot inherited from the system's standard
// from one declared directly on the system, so the surface can show which is which.
// Understaffed is Quorum minus the number of assignments, floored at zero.
type EffectiveSlot struct {
	SystemSlot
	FromStandard bool
	// ExpectedInputDefault is the declaration's own expected input (#3206),
	// whatever the system overrides it to; ExpectedInput is the one in force.
	ExpectedInputDefault string
	// ExpectedInputOverridden is whether the system overrides the slot's
	// expected input.
	ExpectedInputOverridden bool
	// QuorumDefault is the declaration's own quorum (#3656), whatever the
	// system overrides it to; Quorum is the one in force, and
	// QuorumOverridden whether the system overrides it.
	QuorumDefault    int
	QuorumOverridden bool
	// AcceptedTypeIDs, PinnedProductIDs and AcceptedStandardIDs are the ids of
	// AcceptedTypes, PinnedProducts and AcceptedStandards, index for index:
	// what the assignment guard compares, since two catalog rows can share a
	// name (#4009).
	AcceptedTypeIDs     []string
	PinnedProductIDs    []string
	AcceptedStandardIDs []string
	// RouteInstances is AssignedTo's route instance, index for index: the
	// control processor output feeding each occupant (#3206), empty where
	// none is set.
	RouteInstances []string
	// AssignedTo is the components filling this slot in this system that the
	// caller may read (its component:read set), by name (#3032). An occupant
	// outside that set is counted in AssignedCount and named in Unopened.
	AssignedTo []string
	// Unopened is the occupants the caller cannot open, by name and label
	// alone (ADR-4472), in position order; a service is in Services instead.
	Unopened []NameOnly
	// Positions is AssignedTo's own 1-based position, index for index: a
	// slot's occupants persist gaps (an unassign never compacts, #626), so
	// AssignedTo[i]'s real position is Positions[i], never i+1. A caller that
	// needs to address a specific occupant's slot (SwapPositions) must read
	// this rather than assume the array is dense.
	Positions []int
	// AssignedCount is how many components fill the slot, every one whether
	// the caller may read it or not, so the staffing reads the same for
	// everyone who may read the system. A service that never reported the
	// system's record does not count yet (#3756).
	AssignedCount int
	// Services is each service that fills the slot through its link to the
	// system (#3756), in position order. A reader of a system sees what serves
	// it, so one the caller may not read is here too, with no id.
	Services []SlotService
}

// SlotService is a service in a slot of a system it is no member of. ID is empty
// for one the caller may not read, who is told its name and label alone (ADR-3869),
// and only once it has reported the system. Presence is what it says of the system's
// record: live, missing, never reported, or unknown while the service is not
// heard. Health, on a health report, is its own.
type SlotService struct{ ID, Name, Label, Presence, Health string }

// Assigned reports how many components fill the slot, named or not.
func (e EffectiveSlot) Assigned() int { return e.AssignedCount }

// Understaffed reports how many more components the slot wants before its quorum
// is met. Zero means the slot is adequately staffed. It counts every occupant,
// named or not.
func (e EffectiveSlot) Understaffed() int {
	if short := e.Quorum - e.AssignedCount; short > 0 {
		return short
	}
	return 0
}

// Slot sentinels. A typed-slot refusal is its own error so the API can name
// WHICH type or product is wanted: an operator cannot act on a bare refusal.
var (
	ErrSlotNotFound      = errors.New("storage: system slot not found")
	ErrSlotExists        = errors.New("storage: a slot with this name is already declared here")
	ErrSlotRefNotFound   = errors.New("storage: slot references a missing owner, type, or product")
	ErrAssignmentMissing = errors.New("storage: slot assignment not found")
	ErrSlotQuorum        = errors.New("storage: a slot's quorum is 0 or more")
	// ErrComponentAlreadyStaffed is the constraint-violation fallback for the
	// one-slot-per-component rule (#626): AssignSlot's own pre-check normally
	// catches this first and returns the richer ComponentStaffedShortfall, so
	// this sentinel only fires under a genuine race the pre-check's snapshot
	// missed.
	ErrComponentAlreadyStaffed = errors.New("storage: component already fills a different slot in this system")
	// ErrSlotPositionTaken is the constraint-violation fallback for a position
	// race: two concurrent assignments (or a swap) computed the same slot.
	ErrSlotPositionTaken = errors.New("storage: that position is already taken")
	// ErrCapacityBelowQuorum is the declaration-alone refusal (422): a capacity
	// under the slot's own quorum can never be satisfied by any staffing.
	ErrCapacityBelowQuorum = errors.New("storage: capacity must be at least the slot's quorum")
)

// SlotNameCollision is the refusal when a write would leave one system with two
// slots of one name, one inherited from its standard and one declared on it
// (#503, ADR-0503), and the refusal a staffing write gives when it finds such a
// pair already there (a collision written before the rule). Every staffing
// route addresses a slot by its name within a system, so the name must mean one
// slot there; picking a winner between the two is the bug, not a resolution.
type SlotNameCollision struct {
	Slot     string
	Standard string
	System   string
	// SystemID is the system's id, so a caller can check it may read the
	// system before a refusal names it: a standard-arc declaration finds the
	// colliding system fleet-wide, beyond any scope the declarer holds.
	SystemID string
}

func (e *SlotNameCollision) Error() string {
	return fmt.Sprintf("storage: slot %q would mean two slots in system %q: standard %q declares it and so does the system itself",
		e.Slot, e.System, e.Standard)
}

// slotNameLockKey serializes every write that changes which slots a system
// has: a declaration or a withdrawal on either arc, a standard change, the slot
// seed, and a standard's delete (#503, #506). A collision check reads one arc
// and the write lands on the other (or on the system's standard pointer), so it
// is compare-then-act across tables and needs one lock all of them take; and a
// standard change carrying staffing must not interleave with a withdrawal or a
// delete of the slots it carries between. It is taken FIRST in each of those
// transactions, before any other lock (plain reads before it take none), so it
// adds no edge to any lock order. These are rare acts, and an edit that leaves
// a system's standard where it is takes no part (UpdateSystem), so serializing
// them install-wide costs nothing anyone waits on.
const slotNameLockKey = "system_slot/name"

func lockSlotNames(ctx context.Context, q txQuerier) error {
	return lockAdvisory(ctx, q, slotNameLockKey)
}

// systemArcCollision is the refusal for declaring name on a system whose
// standard already declares it. systemArg is the owner slotOwnerArg resolved:
// a system's id, or an unresolved reference, which matches nothing here and is
// left to the owner arc CHECK to refuse.
func systemArcCollision(ctx context.Context, q querier, systemArg, name string) error {
	if _, err := uuid.Parse(systemArg); err != nil {
		return nil
	}
	var systemName, standardName string
	err := q.QueryRow(ctx, `
		select s.name, st.name from system s
		join standard st on st.id = s.standard_id
		join system_slot r on r.owner_kind = 'standard' and r.standard_id = s.standard_id and r.name = $2
		where s.id = $1::uuid`, systemArg, name).Scan(&systemName, &standardName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: slot name check %s/%s: %w", systemArg, name, err)
	}
	return &SlotNameCollision{Slot: name, Standard: standardName, System: systemName, SystemID: systemArg}
}

// standardArcCollision is the refusal for declaring name on a standard one of
// whose conforming systems already declares it itself, naming the first such
// system by name.
func standardArcCollision(ctx context.Context, q querier, standardID, standardName, name string) error {
	var systemID, systemName string
	err := q.QueryRow(ctx, `
		select s.id, s.name from system s
		join system_slot r on r.owner_kind = 'system' and r.system_id = s.id and r.name = $2
		where s.standard_id = $1::uuid
		order by s.name, s.id limit 1`, standardID, name).Scan(&systemID, &systemName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: slot name check %s/%s: %w", standardName, name, err)
	}
	return &SlotNameCollision{Slot: name, Standard: standardName, System: systemName, SystemID: systemID}
}

// standardMoveCollision is the refusal for moving a system onto a standard
// that declares a name the system declares itself, naming the first such slot.
func standardMoveCollision(ctx context.Context, q querier, systemID, systemName, standardID string) error {
	var slot, standardName string
	err := q.QueryRow(ctx, `
		select r.name, st.name from system_slot r
		join standard st on st.id = r.standard_id
		where r.owner_kind = 'standard' and r.standard_id = $2::uuid
		  and exists (select 1 from system_slot a
		               where a.owner_kind = 'system' and a.system_id = $1::uuid and a.name = r.name)
		order by r.name limit 1`, systemID, standardID).Scan(&slot, &standardName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: slot name check on move %s: %w", systemID, err)
	}
	return &SlotNameCollision{Slot: slot, Standard: standardName, System: systemName, SystemID: systemID}
}

// TypeShortfall is the assignment refusal when the component's product's
// component_type is not within the subtree of any type the slot accepts. It
// names both parties in operator vocabulary: what the component actually is,
// and what the slot wants, so the refusal is something an operator can act on.
type TypeShortfall struct {
	Component     string
	ComponentType string
	Slot          string
	WantTypes     []string
	// The same, by the labels a person sees.
	ComponentLabel, ComponentTypeLabel string
	WantTypeLabels                     []string
}

func (e *TypeShortfall) Error() string {
	return "storage: " + e.Refusal()
}

// Refusal is what a person is told, by the names the console shows: "Lecture
// Capture (Recording Service) can't fill Platform, which takes a UCC Service".
func (e *TypeShortfall) Refusal() string {
	wants := make([]string, len(e.WantTypeLabels))
	for i, w := range e.WantTypeLabels {
		wants[i] = withArticle(w)
	}
	return fmt.Sprintf("%s can't fill %s, which takes %s", labelAndKind(e.ComponentLabel, e.ComponentTypeLabel), e.Slot, strings.Join(wants, " or "))
}

// labelAndKind is a component's label with what it is beside it, unless the
// label already says that ("UCC Service 1").
func labelAndKind(label, kind string) string {
	if strings.Contains(strings.ToLower(label), strings.ToLower(kind)) {
		return label
	}
	return label + " (" + kind + ")"
}

// withArticle puts "a" or "an" before a label. An acronym in U is said "you",
// so it takes "a", as in a UCC Service.
func withArticle(label string) string {
	if label == "" || !strings.ContainsRune("AEIOUaeiou", rune(label[0])) {
		return "a " + label
	}
	if len(label) > 1 && label[0] == 'U' && label[1] >= 'A' && label[1] <= 'Z' {
		return "a " + label
	}
	return "an " + label
}

// ProductPinShortfall is the assignment refusal when the slot pins the slot to
// specific products and the component's product is not one of them: the
// component is the right type, just not one of the named products.
type ProductPinShortfall struct {
	Component        string
	ComponentProduct string
	Slot             string
	WantProducts     []string
	// The same, by the labels a person sees.
	ComponentLabel, ProductLabel string
	WantProductLabels            []string
}

func (e *ProductPinShortfall) Error() string {
	return "storage: " + e.Refusal()
}

// Refusal is what a person is told, by the names the console shows.
func (e *ProductPinShortfall) Refusal() string {
	return fmt.Sprintf("%s can't fill %s, which takes only %s", labelAndKind(e.ComponentLabel, e.ProductLabel), e.Slot, strings.Join(e.WantProductLabels, " or "))
}

// ComponentStaffedShortfall is the assignment refusal when the component
// already fills a DIFFERENT slot in the same system: #626 permits a
// component at most one slot per system, so this names which slot it
// already holds rather than leaving the operator to guess. Assigning it to
// the SAME slot it already holds is unaffected (idempotent, as before).
type ComponentStaffedShortfall struct {
	Component string
	HeldSlot  string
	System    string
}

func (e *ComponentStaffedShortfall) Error() string {
	return fmt.Sprintf("storage: component %q already fills %q in %q; a component fills at most one slot per system",
		e.Component, e.HeldSlot, e.System)
}

// CapacityShortfall is the declaration refusal when lowering a slot's
// capacity would put it below the number of components some conforming
// system already has assigned to it. A standard-owned slot is staffed
// independently in every conforming system (assignments carry both slot_id
// and system_id), so the pre-check refuses if ANY conforming system would
// exceed the new cap, naming whichever one exceeds it by the widest margin.
// Exceeding lists every system over the new cap, worst first, so a caller
// can name only one it may read: a standard-arc declaration finds them
// fleet-wide, beyond any scope the declarer holds (#1216). System and Have
// are the named one; an empty System means none is nameable to this caller.
type CapacityShortfall struct {
	Slot      string
	System    string
	Have      int
	Want      int
	Exceeding []CapacityExcess
}

// CapacityExcess is one conforming system holding more components in a slot
// than a proposed capacity allows.
type CapacityExcess struct {
	SystemID string
	System   string
	Have     int
}

func (e *CapacityShortfall) Error() string {
	return fmt.Sprintf("storage: slot %q in system %q is filled by %d components; capacity cannot be lowered to %d",
		e.Slot, e.System, e.Have, e.Want)
}

// QuorumOverrideShortfall is the declaration refusal when a new capacity
// would sit below a quorum some system overrides the slot to (#3656). Each
// entry of Exceeding carries the override's quorum as Have; like
// CapacityShortfall, the list is fleet-wide and the API names only a system
// the caller may read (#1216). An empty System means none is nameable.
type QuorumOverrideShortfall struct {
	Slot      string
	System    string
	Quorum    int
	Want      int
	Exceeding []CapacityExcess
}

func (e *QuorumOverrideShortfall) Error() string {
	return fmt.Sprintf("storage: slot %q in system %q has its quorum overridden to %d; capacity cannot be lowered to %d",
		e.Slot, e.System, e.Quorum, e.Want)
}

// CapacityFullShortfall is the assignment refusal when a slot already holds
// as many components as its declared capacity allows. It is checked
// explicitly, before a position is even computed, rather than left to
// emerge from a position collision: a collision only reliably happens when
// positions are contiguous from 1 to capacity, and even then it names a
// position, not the cap, leaving an operator to go move an occupant that
// was never the problem. A gap below capacity (an unassign, or a capacity
// lowered below the row count that created it) lets the position search
// find a free slot within the gap and silently exceed the cap instead of
// colliding at all, so the explicit count is the only reliable enforcement.
type CapacityFullShortfall struct {
	Slot     string
	System   string
	Have     int
	Capacity int
}

func (e *CapacityFullShortfall) Error() string {
	return fmt.Sprintf("storage: slot %q in system %q already holds %d of its %d-component capacity",
		e.Slot, e.System, e.Have, e.Capacity)
}

// EffectiveSlots resolves the slots a system needs filled: those its standard
// declares (inherited) plus those declared directly on it (ad-hoc), each with
// its typed-slot requirement and current assignments. A one-off system has
// only the ad-hoc arm. The system must be within the read scope; out of scope
// is the non-disclosing ErrSystemNotFound.
//
// compRead decides which occupants a slot names (#3032, the rule a system's
// health follows, #3021): AssignedTo and Positions carry only the components
// compRead admits, injected into the query through the component read filter,
// so an occupant the caller cannot read is never fetched. AssignedCount, and
// so Assigned and Understaffed, count every occupant.
func (p *PG) EffectiveSlots(ctx context.Context, systemName string, read, compRead scope.Set) ([]EffectiveSlot, error) {
	if err := checkScopeWiring(compRead, "component"); err != nil {
		return nil, err
	}
	// Resolved once via scopedByNameInScope, not scopedByName-then-
	// inScopeTree (ruling 2, #627: ambiguity judged inside read, not
	// fleet-wide): the query below binds sys.ID instead of re-deriving it
	// from systemName, which #627 no longer guarantees is unique.
	sys, err := scopedByNameInScope(ctx, p.pool, systemConfig, systemName, "system", read)
	if err != nil {
		return nil, err
	}
	// Correlated subqueries, not a GROUP BY over three LEFT JOINs: this query
	// joins types, products AND assignments in one shot, so a GROUP BY makes
	// assignment rows fan out once per (type, product) pair, and DISTINCT
	// (the previous shape) hid that cartesian product at the cost of losing
	// order. array_agg(distinct ... order by ra.position) is rejected by
	// Postgres outright (the ORDER BY expression must appear in the DISTINCT
	// argument list), so the assigned array is resolved as its own subquery,
	// scoped to this system, ordered by the occupant's position (#626).
	// A slot that holds systems names its children within the caller's
	// system:read, as one for components names them within component:read
	// (#3657).
	comp := newReadFilter(componentTable, compRead, 2)
	sysf := newNamedReadFilter(systemTable, read, 2+len(comp.Args), "sysvis")
	var ctes []string
	for _, c := range []string{comp.cte, sysf.cte} {
		if c != "" {
			ctes = append(ctes, c)
		}
	}
	with := `with `
	if len(ctes) > 0 {
		with = `with recursive ` + strings.Join(ctes, ", ") + `, `
	}
	shown := `((ra.component_id is not null and ` + comp.Pred("ra.component_id") + `) or (ra.child_system_id is not null and ` + sysf.Pred("ra.child_system_id") + `))`
	rows, err := p.pool.Query(ctx, with+`
		sys as (
			select id, name, standard_id from system where id = $1::uuid
		),
		slots as (
			-- inherited: declared on the standard this system conforms to
			select r.*, true as from_standard
			from sys join system_slot r on r.owner_kind = 'standard' and r.standard_id = sys.standard_id
			union all
			-- ad-hoc: declared directly on this system
			select r.*, false as from_standard
			from sys join system_slot r on r.owner_kind = 'system' and r.system_id = sys.id
		)
		select slots.id, slots.name, coalesce(slots.label, ''), coalesce(o.quorum, slots.quorum), slots.capacity, slots.position_labels,
		       `+alternateRefExpr("slots")+` as alternate,
		       slots.from_standard, slots.created_at, slots.updated_at,
		       -- the expected input (#3206) and quorum (#3656): the system's
		       -- override, else the declaration's
		       coalesce(o.expected_input, slots.expected_input, ''), coalesce(slots.expected_input, ''), o.expected_input is not null,
		       slots.quorum, o.quorum is not null,
		       coalesce((select array_agg(coalesce(ra.route_instance, '') order by ra.position)
		                   from `+fillRows+` ra
		                  where ra.slot_id = slots.id and ra.system_id = sys.id and `+shown+`), '{}') as routes,
		       coalesce((select array_agg(ct.name order by ct.name)
		                   from system_slot_type rt join component_type ct on ct.id = rt.component_type_id
		                  where rt.slot_id = slots.id), '{}') as types,
		       coalesce((select array_agg(pr.name order by pr.name)
		                   from system_slot_product rp join product pr on pr.id = rp.product_id
		                  where rp.slot_id = slots.id), '{}') as products,
		       -- the ids the guard compares, in the names' order (#4009)
		       coalesce((select array_agg(ct.id::text order by ct.name, ct.id)
		                   from system_slot_type rt join component_type ct on ct.id = rt.component_type_id
		                  where rt.slot_id = slots.id), '{}') as type_ids,
		       coalesce((select array_agg(pr.id::text order by pr.name, pr.id)
		                   from system_slot_product rp join product pr on pr.id = rp.product_id
		                  where rp.slot_id = slots.id), '{}') as product_ids,
		       coalesce((select array_agg(st.id::text order by st.name, st.id)
		                   from system_slot_standard ss join standard st on st.id = ss.standard_id
		                  where ss.slot_id = slots.id), '{}') as standard_ids,
		       coalesce((select array_agg(coalesce(ac.name, cs.name) order by ra.position)
		                   from `+fillRows+` ra left join component ac on ac.id = ra.component_id
		                   left join system cs on cs.id = ra.child_system_id
		                  where ra.slot_id = slots.id and ra.system_id = sys.id and `+shown+`), '{}') as assigned,
		       coalesce((select array_agg(ra.position order by ra.position)
		                   from `+fillRows+` ra
		                  where ra.slot_id = slots.id and ra.system_id = sys.id and `+shown+`), '{}') as positions,
		       (select count(*) from `+fillRows+` ra
		         where ra.slot_id = slots.id and ra.system_id = sys.id and ra.presence <> '`+presenceNeverReported+`') as assigned_count,
		       slots.holds, `+slotStandardsSQL("slots.id")+`,
		       -- the occupants the reader cannot open, by name and label
		       -- (ADR-4472); a service is named among the services
		       coalesce((select jsonb_agg(jsonb_build_object('Name', coalesce(ac.name, cs.name), 'Label', coalesce(ac.label, cs.label, '')) order by ra.position)
		                   from `+fillRows+` ra left join component ac on ac.id = ra.component_id
		                   left join system cs on cs.id = ra.child_system_id
		                  where ra.slot_id = slots.id and ra.system_id = sys.id and not ra.is_service and not `+shown+`), '[]') as unopened,
		       coalesce((select jsonb_agg(jsonb_build_object('ID', case when `+comp.Pred("ra.component_id")+` then ac.id::text else '' end, 'Name', ac.name, 'Label', coalesce(ac.label, ''), 'Presence', case when `+comp.Pred("ra.component_id")+` then `+slotServicePresenceSQL+` else '' end) order by ra.position)
		                   from `+fillRows+` ra join component ac on ac.id = ra.component_id
		                  where ra.slot_id = slots.id and ra.system_id = sys.id and ra.is_service
		                    and (ra.presence <> '`+presenceNeverReported+`' or `+comp.Pred("ra.component_id")+`)), '[]') as services
		from sys, slots
		left join system_slot_override o on o.slot_id = slots.id and o.system_id = (select id from sys)
		order by slots.name`, append(append([]any{sys.ID}, comp.Args...), sysf.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: effective slots %s: %w", systemName, err)
	}
	defer rows.Close()

	var out []EffectiveSlot
	for rows.Next() {
		var e EffectiveSlot
		if err := rows.Scan(&e.ID, &e.Name, &e.Label, &e.Quorum, &e.Capacity, &e.PositionLabels,
			&e.Alternate, &e.FromStandard, &e.CreatedAt, &e.UpdatedAt,
			&e.ExpectedInput, &e.ExpectedInputDefault, &e.ExpectedInputOverridden,
			&e.QuorumDefault, &e.QuorumOverridden, &e.RouteInstances,
			&e.AcceptedTypes, &e.PinnedProducts, &e.AcceptedTypeIDs, &e.PinnedProductIDs, &e.AcceptedStandardIDs, &e.AssignedTo, &e.Positions, &e.AssignedCount, &e.Holds, &e.AcceptedStandards, &e.Unopened, &e.Services); err != nil {
			return nil, fmt.Errorf("storage: scan effective slot: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AssignSlot binds a component to a slot in a system, refusing the assignment
// when the component is not a typed match: its product's component_type must
// fall within the subtree of a type the slot accepts (any type, if the slot
// accepts none), and if the slot pins specific products, the component's
// product must be one of them. The guard is the point of the typed-slot
// model: it names both parties (what the component is, what the slot wants)
// so the operator can act on the refusal rather than guess.
//
// Idempotent: assigning the same component to the same slot twice is a no-op.
//
// Both ends are scope-checked, the way AddMember checks them (#510): read and
// action are the caller's system:read and system:update sets, componentRead and
// componentAction its component:read and component:update sets. Staffing a slot
// is membership, so it writes onto the component as well as the system.
func (p *PG) AssignSlot(ctx context.Context, actorID, systemName, slotName, componentName string, read, action, componentRead, componentAction scope.Set) error {
	return p.AssignSlotWith(ctx, actorID, systemName, slotName, componentName, AssignOptions{}, read, action, componentRead, componentAction)
}

// AssignOptions are what an assignment may carry beyond the slot (#3206).
// RouteInstance, when set, is the control processor output feeding the
// component in this slot; a pointer to "" clears it, nil leaves it alone.
type AssignOptions struct {
	RouteInstance *string
	// Connections are what making the connections the standard declares takes
	// on their ends (#3809). The zero value holds nothing, so a fill that
	// would make one is refused.
	Connections ConnectionScopes
}

// AssignSlotWith is AssignSlot with the assignment's own declarations
// (#3206), in the one transaction: idempotent on the slot, and an existing
// assignment's route instance is set (or cleared) in place.
func (p *PG) AssignSlotWith(ctx context.Context, actorID, systemName, slotName, componentName string, opts AssignOptions, read, action, componentRead, componentAction scope.Set) error {
	// Staffing binds, and so moves the component's cascade (ownersMoved),
	// taking rule rows and calc marks that can cross a batch's locks: retried
	// whole on a deadlock abort, as AddMember is (#3329).
	ctx = placeRightsGiven(ctx, read, action, componentRead, componentAction)
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.assignSlotOnce(ctx, actorID, systemName, slotName, componentName, opts, read, action, componentRead, componentAction)
	})
	return p.orSystemGone(ctx, err, systemName, read, action)
}

// orSystemGone is err, unless the system a failed write was on has since been
// deleted: then the write is answered as for any system that is already gone,
// not as a fault of the server (#4557). It asks after the write rolled back and
// takes no lock, so it adds nothing to the lock order.
func (p *PG) orSystemGone(ctx context.Context, err error, systemName string, read, action scope.Set) error {
	if err == nil {
		return nil
	}
	if _, gone := resolveScoped(ctx, p.pool, systemConfig, systemName, read, action); errors.Is(gone, ErrSystemNotFound) {
		return gone
	}
	return err
}

func (p *PG) assignSlotOnce(ctx context.Context, actorID, systemName, slotName, componentName string, opts AssignOptions, read, action, componentRead, componentAction scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin assign slot: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	made, err := p.assignSlotTx(ctx, tx, actorID, systemName, slotName, componentName, opts, read, action, componentRead, componentAction, nil)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit assign slot: %w", err)
	}
	for i := range made {
		p.rejudgePortRules(ctx, &made[i])
	}
	return nil
}

// assignSlotTx is AssignSlot inside a transaction the caller owns, so a composite write (adding
// a simulated system) can create it alongside the rest and commit once. A composite passes a
// non-nil deferred to recompute health once at its own end (#915); nil recomputes here.
//
// It returns the connections the fill made or changed.
func (p *PG) assignSlotTx(ctx context.Context, tx pgx.Tx, actorID, systemName, slotName, componentName string, opts AssignOptions, read, action, componentRead, componentAction scope.Set, deferred *healthDeferral) ([]Relationship, error) {
	route := opts.RouteInstance

	// system and component are each resolved once here, inside this
	// transaction, and their ids bound everywhere below: under scoped name
	// uniqueness (#627) a second name-lookup for either could land on a
	// different row sharing the same name, or fail outright with SQLSTATE
	// 21000 ("more than one row returned by a subquery used as an
	// expression").
	// resolveScoped, not scopedByNameInScope(write): the read-then-action split
	// (#736), so a system this caller can see but not staff is refused as
	// forbidden rather than reported absent. Ambiguity is judged inside the READ
	// scope rather than fleet-wide (ruling 2, #627).
	sys, err := resolveScoped(ctx, tx, systemConfig, systemName, read, action)
	if err != nil {
		return nil, err // ErrSystemNotFound out of read scope, ErrSystemForbidden out of action scope
	}
	// The component may be a service, which goes in through its link: the lock
	// those fills share comes before the system's (Locking).
	if err := shareServiceFills(ctx, tx); err != nil {
		return nil, err
	}
	if err := lockSystemForStaffing(ctx, tx, sys.ID); err != nil {
		return nil, err
	}

	// Two slots of one system filled at once each have to see the other, or
	// neither makes the connection between them (#3809).
	wired, err := hasWiring(ctx, tx, sys.ID)
	if err != nil {
		return nil, err
	}
	if wired {
		if err := lockWiring(ctx, tx, sys.ID); err != nil {
			return nil, err
		}
	}

	slotID, slotDisplay, acceptedTypes, pinnedProducts, err := p.resolveSlot(ctx, tx, sys.ID, slotName)
	if err != nil {
		return nil, err
	}
	// Position allocation reads and acts on the same (system, slot) staffing
	// snapshot it is about to change, so it takes this slot's advisory lock
	// for the rest of the transaction (#626): two concurrent assigns must
	// not compute the same next-free position, and UnassignSlot and
	// SwapPositions take the same key, so allocation and reordering
	// serialize against each other too.
	if err := lockAdvisory(ctx, tx, slotPositionLockKey(sys.ID, slotID)); err != nil {
		return nil, err
	}
	// Resolve the component on its own tier before judging what it is (#510):
	// in componentRead, then componentAction, the caller's component:read and
	// component:update sets, the read-then-action split resolveMembershipEnds
	// makes for AddMember. An absent or unreadable component is
	// ErrComponentNotFound (so a typo is never a confusing type refusal), a
	// readable one the caller may not write is ErrComponentForbidden. It used
	// to resolve by existence alone, which let a user scoped to one system
	// staff a component it could not read. Ambiguity is judged inside
	// componentRead, so the candidates a refusal lists are rows this caller may
	// read.
	component, err := resolvePlacementWriteRef(ctx, tx, componentConfig, componentName, componentRead, componentAction)
	if err != nil {
		return nil, err
	}
	// A slot that holds systems takes a child system, never a component
	// (#3657).
	if holds, _, err := lockSlotHolds(ctx, tx, slotID); err != nil {
		return nil, err
	} else if holds != SlotHoldsComponents {
		return nil, &SlotHoldsShortfall{Slot: slotName, Holds: holds, Member: componentName, Kind: "component"}
	}
	if err := p.slotShortfall(ctx, tx, component.ID, componentName, slotDisplay, acceptedTypes, pinnedProducts); err != nil {
		return nil, err
	}
	service, err := isService(ctx, tx, component.ID)
	if err != nil {
		return nil, err
	}
	if service {
		// Its records are held (Locking, step 4), so its link stays as it is and
		// no other write puts it in a second slot here.
		if err := lockAdvisory(ctx, tx, recordServiceLock(component.ID)); err != nil {
			return nil, err
		}
	}

	// A component fills at most one slot per system (#626). This pre-check runs
	// ahead of the unique index so the refusal can name BOTH parties: the
	// component and the slot it already holds, which a constraint name alone
	// cannot do. Excluded is the target slot itself, so re-assigning to the
	// slot a component already holds stays idempotent.
	var heldSlot string
	err = tx.QueryRow(ctx, `
		select coalesce(r.label, '') from `+fillRows+` ra
		join system_slot r on r.id = ra.slot_id
		where ra.system_id = $1::uuid
		  and ra.component_id = $2::uuid
		  and ra.slot_id <> $3`, sys.ID, component.ID, slotID).Scan(&heldSlot)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// not staffed elsewhere in this system
	case err != nil:
		return nil, fmt.Errorf("storage: check existing staffing %s/%s: %w", systemName, componentName, err)
	default:
		return nil, &ComponentStaffedShortfall{Component: componentName, HeldSlot: heldSlot, System: systemName}
	}

	// Capacity is enforced here explicitly, counting assignment rows for
	// this (system, slot): with a component fully staffed at most once per
	// system (the constraint above) and its position column unique per
	// (system, slot, position) and NOT NULL, a row, an occupied position,
	// and a distinct component all count the same thing here, so this is
	// the same count SetSystemSlot's lowering pre-check already makes.
	// Skipped when the component already holds this exact slot, so a full
	// slot's existing occupants stay idempotent.
	var alreadyHere bool
	if err := tx.QueryRow(ctx, `select exists (
		select 1 from `+fillRows+` ra
		 where ra.system_id = $1::uuid
		   and ra.slot_id = $2 and ra.component_id = $3::uuid)`,
		sys.ID, slotID, component.ID).Scan(&alreadyHere); err != nil {
		return nil, fmt.Errorf("storage: check existing assignment %s/%s: %w", systemName, slotID, err)
	}
	if !alreadyHere {
		var capacity *int
		var have int
		if err := tx.QueryRow(ctx, `
			select r.capacity, (
				select count(*) from slot_fill ra
				 where ra.system_id = $1::uuid and ra.slot_id = $2
			) from system_slot r where r.id = $2`, sys.ID, slotID).Scan(&capacity, &have); err != nil {
			return nil, fmt.Errorf("storage: slot capacity check %s/%s: %w", systemName, slotID, err)
		}
		if capacity != nil && have >= *capacity {
			return nil, &CapacityFullShortfall{Slot: slotDisplay, System: systemName, Have: have, Capacity: *capacity}
		}
	}

	// Next free position: the lowest unused positive integer within
	// (system, slot), capped at capacity when the slot declares one. Not
	// max(position)+1: TestUnassignLeavesGapThenRefills requires a vacated
	// slot to be reused rather than growing without bound while the
	// occupant count stays under capacity.
	//
	// The search space is bounded by count+1 (pigeonhole: with n existing
	// occupants there are at most n gaps below the maximum, so a free slot
	// always exists at or before position n+1), further capped at capacity
	// when the slot declares one. This is what keeps generate_series small
	// (proportional to the slot's own occupancy, never a materialized
	// billion-row series for an unbounded slot) while still finding a gap
	// rather than skipping past it. At a slot already full to its capacity,
	// count+1 exceeds capacity, so the bound collapses to capacity itself;
	// every slot in [1, capacity] is occupied, nothing is found free, and
	// this resolves to position 1 (occupied), which then collides on the
	// deferrable uniqueness constraint below and is refused as
	// ErrSlotPositionTaken rather than silently exceeding the declared cap.
	var position int
	if err := tx.QueryRow(ctx, `
		with cnt as (
			select count(*) as n from slot_fill
			 where system_id = $1::uuid and slot_id = $2
		)
		select coalesce(min(g.n), 1)
		  from cnt, generate_series(1, least(coalesce((select capacity from system_slot where id = $2), cnt.n + 1), cnt.n + 1)) g(n)
		 where not exists (
		     select 1 from slot_fill ra
		      where ra.system_id = $1::uuid
		        and ra.slot_id = $2 and ra.position = g.n)`,
		sys.ID, slotID).Scan(&position); err != nil {
		return nil, fmt.Errorf("storage: next free position %s/%s: %w", systemName, slotID, err)
	}
	// The connections this fill brings are read and their rights checked before
	// anything is written (#3809).
	var wires []wire
	if wired && !alreadyHere && !service {
		if wires, err = readWires(ctx, tx, sys.ID, &filling{slot: slotName, position: position, component: component.ID}, true); err != nil {
			return nil, err
		}
		if err := holdToWires(ctx, tx, wires, nil, opts.Connections); err != nil {
			return nil, err
		}
	}

	// A service fills the slot through its link and joins nothing (#3756). One
	// already in the slot stays as it is, a member or not.
	var membershipID, linkID string
	if service && !alreadyHere {
		if linkID, err = linkOf(ctx, tx, serviceSystem{component.ID, sys.ID}); err != nil {
			return nil, err
		}
		if linkID == "" {
			label, _, _, err := componentLabels(ctx, tx, component.ID)
			if err != nil {
				return nil, err
			}
			return nil, &ServiceNotLinked{Service: label, Slot: slotDisplay}
		}
	}
	// Any other component's fill hangs on its membership of the system (#3636), so
	// the membership is made here rather than asked of the operator as a
	// separate step. The label lock goes first (see AddMember): the insert's
	// foreign key shares the system's row, which a label cascade holding the
	// lock waits for (#1214).
	if !service {
		if err := lockMemberPlace(ctx, tx, component.ID); err != nil {
			return nil, err
		}
		watch, err := watchPlaces(ctx, tx, componentTable, component.ID)
		if err != nil {
			return nil, err
		}
		if membershipID, err = addMemberTx(ctx, tx, sys.ID, component.ID); err != nil {
			return nil, err
		}
		if err := watch.gained(ctx, tx); err != nil {
			return nil, err
		}
		// That implicit bind is a label write path exactly as an explicit AddMember
		// is: if this is the component's first system it is now its primary, and a
		// label can read the primary system's type (#685). Before the health
		// recompute below, which is the fixed lock order (label, then membership,
		// then health).
		if err := p.cascadeComponentLabel(ctx, tx, component.ID); err != nil {
			return nil, err
		}
		// The first membership is the component's primary, so its variable
		// cascade may have moved, as AddMember's does (#3255). Before the marks
		// below: the rule rows, then the marks (ownersMoved's order). A composite
		// (a plan) runs it once at its end instead (healthDeferral, #3333).
		if err := p.movedOrDefer(ctx, tx, deferred, []string{component.ID}); err != nil {
			return nil, err
		}
	}
	beforeAssign, err := assignmentImage(ctx, tx, sys.ID, slotID, component.ID, systemName, slotName, componentName)
	if err != nil {
		return nil, err
	}
	// Filling the slot it already fills is a no-op. Any other clash (the
	// component taking another slot here at the same moment, or the position)
	// is the unique keys' refusal, named by mapSlotWriteErr.
	if !alreadyHere {
		if _, err := tx.Exec(ctx, `
			insert into slot_fill (system_id, slot_id, membership_relationship_id, manages_relationship_id, position)
			values ($1::uuid, $2, nullif($3, '')::uuid, nullif($5, '')::uuid, $4)`,
			sys.ID, slotID, membershipID, position, linkID); err != nil {
			return nil, mapSlotWriteErr(err)
		}
	}
	if route != nil {
		if _, err := tx.Exec(ctx, `update slot_fill f set route_instance = nullif($4, '') where f.id in (select ra.id from `+fillRows+` ra
			where ra.system_id = $1::uuid and ra.slot_id = $2 and ra.component_id = $3::uuid)`, sys.ID, slotID, component.ID, *route); err != nil {
			return nil, fmt.Errorf("storage: set route instance %s/%s/%s: %w", systemName, slotName, componentName, err)
		}
	}
	afterAssign, err := assignmentImage(ctx, tx, sys.ID, slotID, component.ID, systemName, slotName, componentName)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "slot_fill", slotID, beforeAssign, afterAssign); err != nil {
		return nil, err
	}
	// The system's members moved: its calc rules recompute on the next tick.
	// Its standard rules read its members and slots (#3207).
	if err := p.markSystemsChanged(ctx, tx, sys.ID); err != nil {
		return nil, err
	}
	if service {
		// No calc rule reads a service that only serves the system, and its own
		// health is not this system's to move.
		return nil, p.recomputeOrDefer(ctx, tx, deferred, nil, []ownerRef{{ID: sys.ID, Name: sys.Name}})
	}
	if err := markSystemCalcRules(ctx, tx, sys.ID); err != nil {
		return nil, err
	}
	made, err := p.applyWires(ctx, tx, actorID, sys.ID, wires, nil)
	if err != nil {
		return nil, err
	}
	// Staffing changes health: the slot may have just reached quorum. The system is
	// named explicitly rather than left to the component's assignments, so assign
	// and unassign take the same path.
	if err := p.recomputeOrDefer(ctx, tx, deferred, []ownerRef{{ID: component.ID, Name: component.Name}}, []ownerRef{{ID: sys.ID, Name: sys.Name}}); err != nil {
		return nil, err
	}
	return made, nil
}

// UnassignSlot removes a component from a slot, returning ErrAssignmentMissing
// when a component the caller may read was not filling it. The occupant
// resolves through resolveRelatedComponent, as RemoveMember's member does: one
// outside componentRead, the caller's component:read set, is the
// ErrComponentNotFound a missing name gets (#3040), and a readable one must be
// inside componentAction, the caller's component:update set (#510), or the
// write is ErrComponentForbidden.
func (p *PG) UnassignSlot(ctx context.Context, actorID, systemName, slotName, componentName string, read, action, componentRead, componentAction scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin unassign slot: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Resolved once (see AssignSlot's comment): every statement below binds an
	// id rather than re-deriving one from a name, and the resolve makes the
	// read-then-action split (#736) with ambiguity judged inside the read scope
	// rather than fleet-wide (ruling 2, #627).
	sys, err := resolveScoped(ctx, tx, systemConfig, systemName, read, action)
	if err != nil {
		return err
	}
	if err := lockSystemForStaffing(ctx, tx, sys.ID); err != nil {
		return err
	}
	slotID, _, _, _, err := p.resolveSlot(ctx, tx, sys.ID, slotName)
	if err != nil {
		return err
	}
	// Resolved within THIS slot's current occupants the caller may read, not
	// fleet-wide (#627 review round 3, closing #645 without a wire change; and
	// #3040): a same-named component elsewhere that never occupied the slot
	// was never a candidate, and an occupant outside component:read answers as
	// a name matching nothing does (resolveRelatedComponent). A readable
	// component that does not occupy this slot is ErrAssignmentMissing.
	component, err := resolveRelatedComponent(ctx, tx, componentName, componentRead, componentAction, ErrAssignmentMissing, func(id string) (bool, error) {
		var ok bool
		err := tx.QueryRow(ctx, `select exists(
			select 1 from `+fillRows+` ra
			where ra.system_id = $1::uuid and ra.slot_id = $2 and ra.component_id = $3::uuid)`,
			sys.ID, slotID, id).Scan(&ok)
		return ok, err
	})
	if err != nil {
		return err
	}
	// Same key AssignSlot and SwapPositions take: an unassign vacating a
	// position must serialize against a concurrent assign that could
	// otherwise compute the same now-free slot as its "next free" before
	// this transaction's delete commits.
	if err := lockAdvisory(ctx, tx, slotPositionLockKey(sys.ID, slotID)); err != nil {
		return err
	}
	before, err := assignmentImage(ctx, tx, sys.ID, slotID, component.ID, sys.Name, slotName, component.Name)
	if err != nil {
		return err
	}
	var assignmentID string
	var byLink bool
	if err := tx.QueryRow(ctx, `
		delete from slot_fill f where f.id in (select ra.id from `+fillRows+` ra
			where ra.system_id = $1::uuid and ra.slot_id = $2 and ra.component_id = $3::uuid)
		returning f.id, f.manages_relationship_id is not null`, sys.ID, slotID, component.ID).Scan(&assignmentID, &byLink); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAssignmentMissing
		}
		return fmt.Errorf("storage: unassign slot: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "slot_fill", assignmentID, before, nil); err != nil {
		return err
	}
	// A service's link stays: only its place in the slot goes.
	if byLink {
		if err := p.serviceLeft(ctx, tx, actorID, component.ID, ownerRef{ID: sys.ID, Name: sys.Name}); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("storage: commit unassign slot: %w", err)
		}
		return nil
	}
	// The member's open system alarms close at once, as replaced (#3207):
	// whoever fills the slot next is evaluated afresh. Each clear's recompute
	// waits for the one below, so the component's health lock is not taken
	// after the system's and its locations' (#3489).
	hctx, deferred := deferHealth(ctx)
	if err := p.clearReplacedTx(hctx, tx, actorID, sys.ID, component.ID); err != nil {
		return err
	}
	// The system's members moved: its calc rules recompute on the next tick.
	// Its standard rules read its members and slots (#3207).
	if err := p.markSystemsChanged(ctx, tx, sys.ID); err != nil {
		return err
	}
	if err := markSystemCalcRules(ctx, tx, sys.ID); err != nil {
		return err
	}
	// The assignment row is already gone, so walking the component's assignments
	// would no longer reach this system. Naming it is what makes the drop visible.
	deferred.components.add(ownerRef{ID: component.ID, Name: component.Name})
	deferred.systems.add(ownerRef{ID: sys.ID, Name: sys.Name})
	if err := deferred.flush(ctx, p, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit unassign slot: %w", err)
	}
	return nil
}

// assignmentImage is the audit image of one component's place in one slot of a
// system (ADR-1442): the names the operator spoke, whether the component holds
// the slot, and its position when it does. An unassigned component reads as
// assigned=false with no position, so an assign's old image says what was moved.
// Callers hold the slot's position lock, so the read cannot race a writer.
func assignmentImage(ctx context.Context, q txQuerier, systemID, slotID, componentID, systemName, slotName, componentName string) (map[string]any, error) {
	img := map[string]any{"system": systemName, "slot": slotName, "component": componentName, "assigned": false}
	var position int
	var route *string
	err := q.QueryRow(ctx, `
		select ra.position, ra.route_instance from `+fillRows+` ra
		 where ra.system_id = $1::uuid and ra.slot_id = $2 and ra.component_id = $3::uuid`,
		systemID, slotID, componentID).Scan(&position, &route)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return img, nil
	case err != nil:
		return nil, fmt.Errorf("storage: read assignment image %s/%s/%s: %w", systemName, slotName, componentName, err)
	}
	img["assigned"] = true
	img["position"] = position
	if route != nil {
		img["route_instance"] = *route
	}
	return img, nil
}

// slotOccupantsImage is the audit image of who holds positions a and b of a
// slot (ADR-1442), in position order: what a swap exchanges.
func slotOccupantsImage(ctx context.Context, q txQuerier, systemID, slotID, systemName, slotName string, a, b int) (map[string]any, error) {
	rows, err := q.Query(ctx, `
		select ra.position, coalesce(c.name, cs.name)
		  from `+fillRows+` ra
		  left join component c on c.id = ra.component_id
		  left join system cs on cs.id = ra.child_system_id
		 where ra.system_id = $1::uuid and ra.slot_id = $2 and ra.position in ($3, $4)
		 order by ra.position`, systemID, slotID, a, b)
	if err != nil {
		return nil, fmt.Errorf("storage: read slot occupants %s/%s: %w", systemName, slotName, err)
	}
	defer rows.Close()
	occupants := []map[string]any{}
	for rows.Next() {
		var position int
		var component string
		if err := rows.Scan(&position, &component); err != nil {
			return nil, fmt.Errorf("storage: scan slot occupant %s/%s: %w", systemName, slotName, err)
		}
		occupants = append(occupants, map[string]any{"position": position, "component": component})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: read slot occupants %s/%s: %w", systemName, slotName, err)
	}
	return map[string]any{"system": systemName, "slot": slotName, "occupants": occupants}, nil
}

// fillRows is every slot fill with its filler as two columns, the component
// or the child system the fill's relationship names (#3636), so a read keeps
// the shape it had when the fill row held them itself. A component fills through
// its membership, or, a service, through its link to the system (#3756), and is
// then no member: is_service says so, and presence what the service says of this
// system's record. One that never reported the record is not counted as in the slot yet. Postgres folds the subquery into the outer
// query, so the indexes on the tables still serve a read that names the system.
const fillRows = `(select f.id, f.system_id, f.slot_id, f.position, f.route_instance, f.created_at, f.membership_relationship_id, f.manages_relationship_id,
	coalesce(fm.upstream_component_id, fl.upstream_component_id) as component_id, fm.upstream_system_id as child_system_id,
	f.manages_relationship_id is not null as is_service, ` + fillPresenceSQL + ` as presence
	from slot_fill f left join membership_relationship fm on fm.id = f.membership_relationship_id
	left join manages_relationship fl on fl.id = f.manages_relationship_id)`

// linksMissingSinceSQL is since when a service lists a system under none of its
// links, an aggregate over the live rows v of the ones that stand: null while it
// lists the system under any (#3756). A record made again under a new id leaves the
// old link missing, and the service has not dropped the system. A live row is there
// once the service has reported the record.
const linksMissingSinceSQL = `case when bool_and(v.missing_since is not null) then max(v.missing_since) end`

// fillPresenceSQL is what the service in a slot f says of the system, over every
// link fl of its that stands: never reported, missing or live, and empty for a
// member, which fills the slot through no link. A subquery, so a read that does not
// ask for the presence never works it out. The rules' own read of many systems
// takes it from one aggregate instead (systemRuleSlotsMany).
const fillPresenceSQL = `case when f.manages_relationship_id is null then '' else (
	select case when count(*) = 0 then '` + presenceNeverReported + `' when ` + linksMissingSinceSQL + ` is not null then '` + presenceMissing + `' else '` + presenceLive + `' end
	from manages_relationship l join manages_relationship_live v on v.relationship_id = l.id
	where l.downstream_system_id = f.system_id and l.upstream_component_id = fl.upstream_component_id and l.ended_at is null) end`

// slotServicePresenceSQL is the presence a reader is shown of the service c in a
// slot, ra its row of fillRows: unknown while the service is not heard, as on the
// relationship itself (readUnheardPresence).
var slotServicePresenceSQL = `case when ra.presence in ('` + presenceLive + `', '` + presenceMissing + `') and ` + serviceUnheardSQL("ra.component_id") + ` then '` + presenceUnknown + `' else ra.presence end`

// slotPositionLockKey is the advisory-lock key AssignSlot, UnassignSlot and
// SwapPositions all take on a (system, slot) pair, so position allocation and
// reordering serialize against each other (#626). Both halves are ids, not
// names: two systems (like two slots across different owners) can share a
// name, but never an id.
func slotPositionLockKey(systemID, slotID string) string {
	return "slot_fill/" + systemID + "/" + slotID
}

// systemStaffingLockKey is the advisory-lock key that serializes a system's
// staffing writes against a change of its standard (#506, ADR-0506): staffing
// writes take it shared (lockSystemForStaffing), a standard change exclusive
// (lockSystemStandardChange). An id, never a name.
func systemStaffingLockKey(systemID string) string {
	return "system/staffing/" + systemID
}

// lockSystemForStaffing takes the system's staffing lock SHARED for the rest of
// a staffing write (#506, ADR-0506), before the write resolves its slot. A
// standard change holds the same lock exclusive while it carries the system's
// staffing onto the new standard's slots, so a staffing write either finishes
// before the change reads the assignments or resolves its slot after the change
// commits, against the new standard. Without it, an assign resolved against the
// standard being left could land after the change had settled the rest,
// stranding exactly the row the change exists to carry. Staffing writes share
// the lock, so they never wait on each other here.
//
// It is an advisory lock and not the system's row FOR SHARE on purpose: every
// label cascade takes the label lock and then system rows FOR UPDATE, and a
// staffing write takes the label lock after this one (it re-stamps the
// component's label), so a row lock here would close a cycle with every
// cascade. The label path never takes this key, so no cycle forms.
func lockSystemForStaffing(ctx context.Context, q txQuerier, systemID string) error {
	if _, err := q.Exec(ctx, `select pg_advisory_xact_lock_shared(hashtextextended($1, 0))`, systemStaffingLockKey(systemID)); err != nil {
		return fmt.Errorf("storage: lock system %s for staffing: %w", systemID, err)
	}
	return nil
}

// lockSystemStandardChange takes the system's staffing lock EXCLUSIVE for the
// rest of a standard change, after the slot-name lock and before the change
// touches the system's row, so no staffing write on the system is mid-flight
// while the change carries its staffing (see lockSystemForStaffing).
func lockSystemStandardChange(ctx context.Context, q txQuerier, systemID string) error {
	return lockAdvisory(ctx, q, systemStaffingLockKey(systemID))
}

// SwapPositions exchanges the positions of whichever components currently
// hold positions a and b within a slot. It is an ordering change only: who
// occupies the slot and the system's health are unaffected, so this does
// not recompute health the way AssignSlot and UnassignSlot do. Either
// position not currently held by an occupant is ErrAssignmentMissing, the
// same not-found the rest of the staffing surface uses for "there is
// nothing here to act on", and so is a position held by an occupant outside
// componentRead, the caller's component:read set (#3040): the slot's read
// names only the occupants and positions that set admits (#3032), so a swap
// reaching another must not tell it from an empty position. Swapping a
// position with itself is a no-op.
func (p *PG) SwapPositions(ctx context.Context, actorID, systemName, slotName string, a, b int, read, action, componentRead scope.Set) error {
	if err := checkScopeWiring(componentRead, "component"); err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin swap positions: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Resolved once (see AssignSlot's comment), with the same read-then-action
	// split (#736) and ambiguity judged inside the read scope (ruling 2, #627).
	sys, err := resolveScoped(ctx, tx, systemConfig, systemName, read, action)
	if err != nil {
		return err
	}
	if err := lockSystemForStaffing(ctx, tx, sys.ID); err != nil {
		return err
	}
	slotID, _, _, _, err := p.resolveSlot(ctx, tx, sys.ID, slotName)
	if err != nil {
		return err
	}
	if err := lockAdvisory(ctx, tx, slotPositionLockKey(sys.ID, slotID)); err != nil {
		return err
	}
	if a == b {
		return nil
	}
	if err := requireReadableOccupants(ctx, tx, sys.ID, slotID, []int{a, b}, componentRead, read); err != nil {
		return err
	}

	// The uniqueness constraint on (system_id, slot_id, position) is
	// DEFERRABLE INITIALLY IMMEDIATE precisely for this statement: a plain
	// unique index is checked per updated tuple, so a single UPDATE moving
	// two rows into each other's slots would raise the moment the first row
	// lands on the other's position. Deferring it to end-of-transaction
	// lets both land before either is checked. No ON CONFLICT may ever name
	// this constraint as its arbiter (Postgres refuses a deferrable
	// constraint as an arbiter); a fill names no arbiter at all.
	if _, err := tx.Exec(ctx, `set constraints slot_fill_position_key deferred`); err != nil {
		return fmt.Errorf("storage: defer position uniqueness: %w", err)
	}
	beforeSwap, err := slotOccupantsImage(ctx, tx, sys.ID, slotID, systemName, slotName, a, b)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		update slot_fill
		   set position = case position when $3 then $4 when $4 then $3 end
		 where system_id = $1::uuid
		   and slot_id = $2
		   and position in ($3, $4)`, sys.ID, slotID, a, b)
	if err != nil {
		return mapSlotWriteErr(err)
	}
	if tag.RowsAffected() != 2 {
		return ErrAssignmentMissing
	}
	afterSwap, err := slotOccupantsImage(ctx, tx, sys.ID, slotID, systemName, slotName, a, b)
	if err != nil {
		return err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "slot_fill", slotID, beforeSwap, afterSwap); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit swap positions: %w", err)
	}
	return nil
}

// requireReadableOccupants is ErrAssignmentMissing unless every one of
// positions holds an occupant inside componentRead: an empty position and one
// held outside the caller's component:read are one answer (#3040). The caller
// holds the slot's position lock, so the occupants cannot move under it. A
// child system in a slot that holds systems (#3657) is held to systemRead.
func requireReadableOccupants(ctx context.Context, q txQuerier, systemID, slotID string, positions []int, componentRead, systemRead scope.Set) error {
	rows, err := q.Query(ctx, `
		select coalesce(ra.component_id, ra.child_system_id)::text, ra.child_system_id is not null from `+fillRows+` ra
		where ra.system_id = $1::uuid and ra.slot_id = $2 and ra.position = any($3::int[])`,
		systemID, slotID, positions)
	if err != nil {
		return fmt.Errorf("storage: read slot occupants: %w", err)
	}
	var comps, children []string
	n := 0
	for rows.Next() {
		var id string
		var child bool
		if err := rows.Scan(&id, &child); err != nil {
			rows.Close()
			return fmt.Errorf("storage: read slot occupants: %w", err)
		}
		n++
		if child {
			children = append(children, id)
		} else {
			comps = append(comps, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: read slot occupants: %w", err)
	}
	if n != len(positions) {
		return ErrAssignmentMissing
	}
	for _, set := range []struct {
		tbl  scopeTable
		ids  []string
		read scope.Set
	}{{componentTable, comps, componentRead}, {systemTable, children, systemRead}} {
		if len(set.ids) == 0 {
			continue
		}
		readable, err := inScopeIDs(ctx, q, set.tbl, set.ids, set.read)
		if err != nil {
			return err
		}
		for _, id := range set.ids {
			if !readable[id] {
				return ErrAssignmentMissing
			}
		}
	}
	return nil
}

// slotRef pairs a catalog row's id (for the subtree/membership check) with
// its name (for a refusal message): shared shape for a slot's accepted
// component_types and its pinned products.
type slotRef struct {
	ID   uuid.UUID
	Name string
}

// slotRefNames projects a []slotRef to its names, in the order resolved
// (alphabetical, per resolveSlot's queries), so a multi-type or multi-product
// refusal reads deterministically.
func slotRefNames(refs []slotRef) []string {
	names := make([]string, len(refs))
	for i, r := range refs {
		names[i] = r.Name
	}
	return names
}

// resolveSlot finds a slot by name for a system, looking at both arcs (the
// system's own slots and those its standard declares), and returns its id,
// label, and the typed-slot guard's requirements: the component_types
// it accepts (empty means any) and the products it pins (empty means any
// product of an accepted type). Takes the system's id directly: every caller
// has already resolved it (AssignSlot, UnassignSlot, SwapPositions), and the
// slot name it looks up within stays scoped to a single owner arc either way,
// so binding the id here avoids one more name-subquery that would raise
// SQLSTATE 21000 the moment two systems share a name (#627).
//
// Every match is read, not just the first (#503, ADR-0503): a name declared on
// both arcs, which the declaration paths now refuse but a database from before
// that rule can still hold, is a SlotNameCollision naming both owners, never
// whichever row the database happened to return.
func (p *PG) resolveSlot(ctx context.Context, q txQuerier, systemID, slotName string) (id, label string, acceptedTypes, pinnedProducts []slotRef, err error) {
	rows, err := q.Query(ctx, `
		with sys as (select id, name, standard_id from system where id = $1::uuid)
		select r.id, coalesce(r.label, ''), sys.name,
		       coalesce((select st.name from standard st where st.id = r.standard_id), '')
		from sys
		join system_slot r
		     on (r.owner_kind = 'system' and r.system_id = sys.id)
		     or (r.owner_kind = 'standard' and r.standard_id = sys.standard_id)
		where r.name = $2`, systemID, slotName)
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("storage: resolve slot %s/%s: %w", systemID, slotName, err)
	}
	var matches int
	var systemName, standardName string
	for rows.Next() {
		var mID, mLabel, mSystem, mStandard string
		if err := rows.Scan(&mID, &mLabel, &mSystem, &mStandard); err != nil {
			rows.Close()
			return "", "", nil, nil, fmt.Errorf("storage: scan slot %s/%s: %w", systemID, slotName, err)
		}
		matches++
		systemName = mSystem
		if mStandard != "" {
			standardName = mStandard
		}
		id, label = mID, mLabel
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", "", nil, nil, fmt.Errorf("storage: resolve slot %s/%s: %w", systemID, slotName, err)
	}
	switch {
	case matches == 0:
		return "", "", nil, nil, ErrSlotNotFound
	case matches > 1:
		return "", "", nil, nil, &SlotNameCollision{Slot: slotName, Standard: standardName, System: systemName, SystemID: systemID}
	}

	acceptedTypes, pinnedProducts, err = slotGuardSets(ctx, q, id)
	if err != nil {
		return "", "", nil, nil, err
	}
	return id, label, acceptedTypes, pinnedProducts, nil
}

// slotGuardSets loads one slot's typed-slot requirements, the two sets the guard
// compares a component against: the component_types it accepts (empty means
// any) and the products it pins (empty means any product of an accepted type),
// each alphabetical so a refusal naming them reads deterministically.
func slotGuardSets(ctx context.Context, q querier, slotID string) (acceptedTypes, pinnedProducts []slotRef, err error) {
	typeRows, err := q.Query(ctx, `
		select ct.id, ct.name
		from system_slot_type rt join component_type ct on ct.id = rt.component_type_id
		where rt.slot_id = $1
		order by ct.name`, slotID)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: slot accepted types %s: %w", slotID, err)
	}
	defer typeRows.Close()
	for typeRows.Next() {
		var t slotRef
		if err := typeRows.Scan(&t.ID, &t.Name); err != nil {
			return nil, nil, fmt.Errorf("storage: scan accepted type: %w", err)
		}
		acceptedTypes = append(acceptedTypes, t)
	}
	if err := typeRows.Err(); err != nil {
		return nil, nil, err
	}

	prodRows, err := q.Query(ctx, `
		select pr.id, pr.name
		from system_slot_product rp join product pr on pr.id = rp.product_id
		where rp.slot_id = $1
		order by pr.name`, slotID)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: slot pinned products %s: %w", slotID, err)
	}
	defer prodRows.Close()
	for prodRows.Next() {
		var pr slotRef
		if err := prodRows.Scan(&pr.ID, &pr.Name); err != nil {
			return nil, nil, fmt.Errorf("storage: scan pinned product: %w", err)
		}
		pinnedProducts = append(pinnedProducts, pr)
	}
	return acceptedTypes, pinnedProducts, prodRows.Err()
}

// slotShortfall is the typed-slot guard (#626), the one judgment of whether a
// component may fill a slot: its product's component_type must fall within
// the subtree of a type the slot accepts (any type, if the slot accepts none),
// and if the slot pins products, its product must be one of them. It returns
// the refusal naming both parties (TypeShortfall, ProductPinShortfall), or nil
// when the component fits. AssignSlot runs it before staffing, and a standard
// change runs it again before carrying an occupant onto the new standard's
// slot of the same name (ADR-0506), so no path staffs a mismatch.
func (p *PG) slotShortfall(ctx context.Context, q querier, componentID, componentName, slotDisplay string, acceptedTypes, pinnedProducts []slotRef) error {
	cls, err := p.classifyComponent(ctx, q, componentID)
	if err != nil {
		return err
	}
	if len(acceptedTypes) > 0 {
		within := false
		for _, at := range acceptedTypes {
			ok, err := p.TypeIsWithin(ctx, cls.TypeID, at.ID)
			if err != nil {
				return err
			}
			if ok {
				within = true
				break
			}
		}
		if !within {
			short := &TypeShortfall{
				Component: componentName, ComponentType: cls.TypeName,
				Slot: slotDisplay, WantTypes: slotRefNames(acceptedTypes),
			}
			if short.ComponentLabel, short.ComponentTypeLabel, _, err = componentLabels(ctx, q, componentID); err != nil {
				return err
			}
			if short.WantTypeLabels, err = catalogLabels(ctx, q, "component_type", componentTypeCatalog, acceptedTypes); err != nil {
				return err
			}
			return short
		}
	}
	if len(pinnedProducts) > 0 {
		pinned := false
		for _, pp := range pinnedProducts {
			if pp.ID == cls.ProductID {
				pinned = true
				break
			}
		}
		if !pinned {
			short := &ProductPinShortfall{
				Component: componentName, ComponentProduct: cls.ProductName,
				Slot: slotDisplay, WantProducts: slotRefNames(pinnedProducts),
			}
			if short.ComponentLabel, _, short.ProductLabel, err = componentLabels(ctx, q, componentID); err != nil {
				return err
			}
			if short.WantProductLabels, err = catalogLabels(ctx, q, "product", "product", pinnedProducts); err != nil {
				return err
			}
			return short
		}
	}
	return nil
}

// componentLabels is a component's label, its type's and its product's, each
// as the console shows it: an operator's own label for a shipped type, and the
// name of a row that has none.
func componentLabels(ctx context.Context, q querier, componentID string) (component, componentType, product string, err error) {
	err = q.QueryRow(ctx, `select coalesce(c.label, c.name), coalesce(s.image->>'label', ct.label, ct.name), coalesce(pr.label, pr.name)
		from component c join product pr on pr.id = c.product_id join component_type ct on ct.id = pr.component_type_id
		left join catalog_shadow s on s.catalog = '`+componentTypeCatalog+`' and s.row_id = ct.id
		where c.id = $1::uuid`, componentID).Scan(&component, &componentType, &product)
	if err != nil {
		return "", "", "", fmt.Errorf("storage: read the labels of component %s: %w", componentID, err)
	}
	return component, componentType, product, nil
}

// catalogLabels is the labels of these rows of one catalog, in order.
func catalogLabels(ctx context.Context, q querier, table, catalog string, refs []slotRef) ([]string, error) {
	ids := make([]string, len(refs))
	for i, r := range refs {
		ids[i] = r.ID.String()
	}
	var out []string
	if err := q.QueryRow(ctx, `select coalesce(array_agg(l order by l), '{}') from (
			select coalesce(s.image->>'label', t.label, t.name) l from `+table+` t
			left join catalog_shadow s on s.catalog = $2 and s.row_id = t.id where t.id = any($1::uuid[])) x`, ids, catalog).Scan(&out); err != nil {
		return nil, fmt.Errorf("storage: read the %s labels: %w", table, err)
	}
	return out, nil
}

// isService is whether a component's product is a service: one that serves
// systems from outside them, and so fills a slot through its link (#3756).
func isService(ctx context.Context, q querier, componentID string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `select exists (select 1 from component c join product p on p.id = c.product_id where c.id = $1::uuid and p.kind = $2)`,
		componentID, ProductService).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: read what kind component %s is: %w", componentID, err)
	}
	return ok, nil
}

// componentClassification is the pair the typed-slot guard compares against a
// slot's accepted types and pinned products: the component's product and that
// product's component_type. Every component carries a product and every
// product a component_type (both NOT NULL floors, #614), so this always
// resolves once the component itself is confirmed to exist.
type componentClassification struct {
	ProductID   uuid.UUID
	ProductName string
	TypeID      uuid.UUID
	TypeName    string
}

// classifyComponent resolves a component's typed-slot classification. Takes
// the component's id directly: AssignSlot has already resolved it (see its
// comment).
func (p *PG) classifyComponent(ctx context.Context, q querier, componentID string) (*componentClassification, error) {
	var c componentClassification
	err := q.QueryRow(ctx, `
		select pr.id, pr.name, ct.id, ct.name
		from component c
		join product pr on pr.id = c.product_id
		join component_type ct on ct.id = pr.component_type_id
		where c.id = $1::uuid`, componentID).Scan(&c.ProductID, &c.ProductName, &c.TypeID, &c.TypeName)
	if err != nil {
		return nil, fmt.Errorf("storage: classify component %s: %w", componentID, err)
	}
	return &c, nil
}

// mapSlotWriteErr discriminates a slot write's Postgres error by constraint
// name (#626): a plain isUniqueViolation check cannot tell a name collision
// from a double-staffing race from a position race, and would report all
// three as "a slot with this name is already declared here".
func mapSlotWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505":
			switch pgErr.ConstraintName {
			case "slot_fill_membership_key", "slot_fill_manages_key":
				return ErrComponentAlreadyStaffed
			case "slot_fill_position_key":
				return ErrSlotPositionTaken
			}
			return ErrSlotExists
		case pgErr.Code == "23514" && pgErr.ConstraintName == "system_slot_capacity_check":
			return ErrCapacityBelowQuorum
		case pgErr.Code == "23514" && (pgErr.ConstraintName == "system_slot_owner_arc_check" || pgErr.ConstraintName == "slot_choice_owner_arc_check"):
			// A bogus owner name resolves to NULL through slotOwnerExpr rather
			// than failing outright (#626): the arc CHECK is what catches it, so
			// the same unknown-reference sentinel a bad accepted type or pinned
			// product gets applies here too.
			return ErrSlotRefNotFound
		case pgErr.Code == "23503",
			// an unknown component_type, product, or alternate id resolves to
			// null (or, for the four-column system_slot_alternate_fk, a
			// foreign owner) on a guarded reference
			pgErr.Code == "23502" && (pgErr.ColumnName == "component_type_id" || pgErr.ColumnName == "product_id"):
			return ErrSlotRefNotFound
		}
	}
	return fmt.Errorf("storage: slot write: %w", err)
}
