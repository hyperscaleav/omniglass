package health

import "time"

// Cause is why an owner's health is what it is, beside the value (#3102,
// ADR-2895): Impacted when every alarm pulling it down is a consequence of
// an upstream outage, own otherwise. Root names the earliest root alarm it
// sits under, impacted or mixed ("" for none), RootSince that root's start.
// The worst-wins order of the values is unchanged: a cause never moves one.
type Cause struct {
	Impacted  bool
	Root      string
	RootSince time.Time
}

// Word is the cause as recorded: "impacted" or "own".
func (c Cause) Word() string {
	if c.Impacted {
		return "impacted"
	}
	return "own"
}

// CauseAlarm is one active alarm as the cause reads it: its level's health
// effect, and its root while it is a consequence ("" for a root).
type CauseAlarm struct {
	Effect    string
	Root      string
	RootSince time.Time
}

// earliest folds one root into a cause's named root, the earliest kept.
func (c *Cause) earliest(root string, since time.Time) {
	if root == "" {
		return
	}
	if c.Root == "" || since.Before(c.RootSince) || (since.Equal(c.RootSince) && root < c.Root) {
		c.Root, c.RootSince = root, since
	}
}

// fold reads a set of pullers: impacted when there is one and each is, the
// earliest root of any named.
func fold(n int, impacted int, roots []Cause) Cause {
	var c Cause
	for _, r := range roots {
		c.earliest(r.Root, r.RootSince)
	}
	c.Impacted = n > 0 && impacted == n
	return c
}

// ComponentCause is a component's cause from its active alarms: the alarms
// whose level makes its health what it is pull it down (a degraded alarm
// beside an outage does not decide an outage's cause). Pure.
func ComponentCause(alarms []CauseAlarm) Cause {
	effects := make([]string, len(alarms))
	for i, a := range alarms {
		effects[i] = a.Effect
	}
	verdict := ComponentValue(effects)
	n, impacted := 0, 0
	var roots []Cause
	for _, a := range alarms {
		if verdict == Healthy || EffectValue(a.Effect) != verdict {
			continue
		}
		n++
		if a.Root != "" {
			impacted++
			roots = append(roots, Cause{Root: a.Root, RootSince: a.RootSince})
		}
	}
	return fold(n, impacted, roots)
}

// slotPullers reads one slot's part in its system's cause: whether it pulls
// the system to verdict, and if so whether only by impacted components.
func slotPullers(r Slot, verdict Value) (pulls, impacted bool, roots []Cause) {
	if verdict == Healthy || r.Contributes() != verdict {
		return false, false, nil
	}
	if r.Down() == 0 || !r.Impaired() {
		return true, false, nil // short of what was never installed: own
	}
	impacted = true
	for _, c := range r.Assigned {
		if c.Occupies() {
			continue
		}
		if !c.Cause.Impacted {
			impacted = false
		}
		if c.Cause.Root != "" {
			roots = append(roots, c.Cause)
		}
	}
	return true, impacted, roots
}

// SystemCause is a system's cause over the slots that count (the
// unconditional ones and each choice's active alternate, as SystemValueWith
// folds them): impacted when every slot pulling it to its health is short
// only of impacted components. A slot contributing less (an incomplete one
// beside an outage) decides nothing. Pure.
func SystemCause(unconditional []Slot, choices []Choice) Cause {
	verdict := SystemValueWith(unconditional, choices)
	slots := append([]Slot(nil), unconditional...)
	for _, ch := range choices {
		if alt, ok := ch.Active(); ok {
			slots = append(slots, alt.Slots...)
		}
	}
	n, impacted := 0, 0
	var roots []Cause
	for _, r := range slots {
		pulls, imp, rs := slotPullers(r, verdict)
		if !pulls {
			continue
		}
		n++
		if imp {
			impacted++
		}
		roots = append(roots, rs...)
	}
	return fold(n, impacted, roots)
}

// Valued is a child's recorded health and its cause.
type Valued struct {
	Value Value
	Cause Cause
}

// RollUpCause is a location's cause over its children: impacted when every
// child at the location's health is. Pure.
func RollUpCause(children []Valued) Cause {
	values := make([]Value, len(children))
	for i, c := range children {
		values[i] = c.Value
	}
	verdict := RollUp(values)
	n, impacted := 0, 0
	var roots []Cause
	for _, c := range children {
		if verdict == Healthy || c.Value != verdict {
			continue
		}
		n++
		if c.Cause.Impacted {
			impacted++
		}
		if c.Cause.Root != "" {
			roots = append(roots, c.Cause)
		}
	}
	return fold(n, impacted, roots)
}
