// Package health computes a fleet's health from resolved inputs. The
// rollup is a pure function on purpose: the subtle cases (quorum boundaries, a
// slot nobody staffed, a component an alarm has taken down) are where this
// gets quietly wrong, and they are far easier to pin down in a unit test than
// in SQL. Storage resolves the inputs and records the transitions; the
// judgement lives here.
package health

// Value is an entity's health. The zero value is Healthy, so an entity with
// nothing wrong needs no special casing.
type Value int

// The order IS the severity ranking: Worse and RollUp compare these values
// directly, so a new value is inserted at its rank rather than appended.
// Incomplete keeps its rank between Healthy and Degraded, so an old row reads
// as it did.
const (
	Healthy Value = iota
	// Incomplete is read from history only (#3645): a system short of parts
	// nobody put in recorded it before the system-incomplete rule raised a
	// Warning for that instead. Nothing computes it now.
	Incomplete
	Degraded
	Outage
)

func (v Value) String() string {
	switch v {
	case Outage:
		return "outage"
	case Degraded:
		return "degraded"
	case Incomplete:
		return "incomplete"
	default:
		return "healthy"
	}
}

// ParseValue reads a recorded health back. An unrecognized value is Healthy,
// so a stray row cannot make a fleet look broken.
func ParseValue(s string) Value {
	switch s {
	case "outage":
		return Outage
	case "degraded":
		return Degraded
	case "incomplete":
		return Incomplete
	default:
		return Healthy
	}
}

// Worse returns the more severe of two health values. Rollup is worst-wins at
// every level: one outage alarm puts its system in outage regardless of how
// many lesser ones are open beside it.
func Worse(a, b Value) Value {
	if a > b {
		return a
	}
	return b
}

// Component is a member of a slot as the slot's counts see it: its own
// health, from its open alarms, and whether it is a service that no longer lists
// this system (#3756), so does nothing for it however well it is.
type Component struct {
	Name    string
	Value   Value
	Missing bool
}

// Occupies reports whether this member works: no open alarm on it means
// outage, and it did not drop the system. A degraded member still works, so it
// still counts.
func (c Component) Occupies() bool {
	return c.Value != Outage && !c.Missing
}

// Slot is a slot and who was put in it. A slot says how many members it
// needs; what a fault in it means is a rule's job (#3645).
type Slot struct {
	Name     string
	Quorum   int
	Assigned []Component
}

// Satisfying counts the members that work (Occupies).
func (r Slot) Satisfying() int {
	n := 0
	for _, c := range r.Assigned {
		if c.Occupies() {
			n++
		}
	}
	return n
}

// Healthy counts the members that work and have no open alarm that means
// degraded.
func (r Slot) Healthy() int {
	n := 0
	for _, c := range r.Assigned {
		if c.Occupies() && c.Value < Degraded {
			n++
		}
	}
	return n
}

// want is how many members the slot needs. Zero is an optional slot: the
// system does not need it.
func (r Slot) want() int {
	return max(r.Quorum, 0)
}

// Impaired reports whether fewer members work than the slot needs. An
// optional slot never is.
func (r Slot) Impaired() bool {
	return r.Satisfying() < r.want()
}

// Filled reports whether enough members were put in the slot, working or
// not.
func (r Slot) Filled() bool {
	return len(r.Assigned) >= r.want()
}

// Short is how many more working members the slot needs to reach quorum;
// zero once it does.
func (r Slot) Short() int {
	return max(r.want()-r.Satisfying(), 0)
}

// Spare is how many working members the slot has beyond quorum; zero at or
// below it.
func (r Slot) Spare() int {
	return max(r.Satisfying()-r.want(), 0)
}

// Alternate is one way a choice can be satisfied: a named group of slots that
// either all count toward the choice together or not at all (#626). An
// all-in-one room's single video-bar slot and a component-built room's five
// separate slots are two alternates of the same choice: staffing either one
// answers the choice, and the other's unstaffed slots must not read as
// impairments of a system that chose the other way.
type Alternate struct {
	Name  string
	Slots []Slot
}

// share is the part of the alternate's needed slots (quorum above zero) that
// ok holds for. An alternate that needs nothing is 0, never all of nothing:
// a choice cannot be answered by a group that asks for nothing.
func (a Alternate) share(ok func(Slot) bool) float64 {
	needed, n := 0, 0
	for _, r := range a.Slots {
		if r.want() == 0 {
			continue
		}
		needed++
		if ok(r) {
			n++
		}
	}
	if needed == 0 {
		return 0
	}
	return float64(n) / float64(needed)
}

// Installed is the share of the slots this alternate needs that had enough
// members put in them, working or not.
func (a Alternate) Installed() float64 {
	return a.share(Slot.Filled)
}

// Fraction is the share of the slots this alternate needs that have enough
// working members.
func (a Alternate) Fraction() float64 {
	return a.share(func(r Slot) bool { return !r.Impaired() })
}

// Choice is an exclusive-or group: a system satisfies it through exactly one
// of its alternates, whichever is furthest along, not through all of them at
// once.
type Choice struct {
	Name string
	// Alternates is in declaration order: the order a tie between two
	// equally-satisfied alternates breaks by, and the order
	// choice_alternate.position assigns at the storage layer.
	Alternates []Alternate
}

// Active is the alternate the system was built to: the one most filled
// (Installed), then the one with the most working slots (Fraction), then the
// one declared first. What was put in comes first so a fault never hands the
// choice to another alternate: a dead video bar is still how the system was
// built, and its empty parts-built alternate must not hide the outage. An
// alternate with no slots is never active. False when every alternate is
// empty.
func (c Choice) Active() (Alternate, bool) {
	var active Alternate
	found := false
	for _, alt := range c.Alternates {
		if len(alt.Slots) == 0 {
			continue
		}
		switch {
		case !found, alt.Installed() > active.Installed(),
			alt.Installed() == active.Installed() && alt.Fraction() > active.Fraction():
			active, found = alt, true
		}
	}
	return active, found
}

// RollUp folds already-computed child values into a parent, worst-wins. It is
// how a location takes the worst of the systems placed in it and of the
// locations beneath it.
func RollUp(children []Value) Value {
	v := Healthy
	for _, c := range children {
		v = Worse(v, c)
	}
	return v
}

// The three health effects a severity level declares (#2558): what an open
// alarm at the level does to its own component. The effect is declared on the
// level, never implied by an alarm merely existing.
const (
	EffectNone     = "none"
	EffectDegraded = "degraded"
	EffectOutage   = "outage"
)

// ValidEffect reports whether s is one of the three declared effects.
func ValidEffect(s string) bool {
	return s == EffectNone || s == EffectDegraded || s == EffectOutage
}

// The ranks the pre-#2558 rule split on, kept only to derive the effect of a
// custom level created without one: below average is none (a warning no longer
// changes health, #3645), below high is degraded, else outage.
const (
	averageRank = 30
	highRank    = 40
)

// DefaultEffect derives a level's health effect from its rank for a custom
// level that did not declare one.
func DefaultEffect(rank int) string {
	switch {
	case rank < averageRank:
		return EffectNone
	case rank < highRank:
		return EffectDegraded
	default:
		return EffectOutage
	}
}

// EffectValue maps a declared effect to the value an alarm contributes to its
// component. An unrecognized effect is Degraded rather than Healthy: an open
// alarm should never be silently harmless because of a bad value.
func EffectValue(effect string) Value {
	switch effect {
	case EffectNone:
		return Healthy
	case EffectOutage:
		return Outage
	default:
		return Degraded
	}
}

// ComponentValue is a component's own health, independent of any slot it
// fills, from the declared health effects of its open alarms' severity
// levels: an outage when any alarm declares outage, degraded when any
// declares degraded, and healthy when every open alarm declares none (or
// there are none). A component that fills no slot still shows what is wrong
// with it.
func ComponentValue(effects []string) Value {
	v := Healthy
	for _, e := range effects {
		v = Worse(v, EffectValue(e))
	}
	return v
}
