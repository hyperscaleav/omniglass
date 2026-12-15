package health

import (
	"fmt"
	"strings"
)

// A system's health from its alarms (#3656, ADR-3331): the worst of its open
// alarms' effects, and Incomplete for a slot short of parts that were never
// put in. Slots reach health only through the alarms of the rules that read
// them (the shipped slot-outage and slot-degraded among them), as a
// component's health comes only from its alarms.

// Incomplete reports whether the slot is short of parts never put in: fewer
// members were assigned than its quorum, and its impact is not none. A
// member that is put in and failing never makes it incomplete; that is an
// alarm's job.
func (r Slot) Incomplete() bool {
	return len(r.Assigned) < r.want() && ImpactValue(r.Impact) != Healthy
}

// countingSlots is the slots that count: the unconditional ones and each
// choice's active alternate's.
func countingSlots(unconditional []Slot, choices []Choice) []Slot {
	slots := append([]Slot(nil), unconditional...)
	for _, c := range choices {
		if alt, ok := c.Active(); ok {
			slots = append(slots, alt.Slots...)
		}
	}
	return slots
}

// SystemIncomplete reports whether any slot that counts is incomplete. A
// choice's alternate not taken never makes the system incomplete.
func SystemIncomplete(unconditional []Slot, choices []Choice) bool {
	for _, r := range countingSlots(unconditional, choices) {
		if r.Incomplete() {
			return true
		}
	}
	return false
}

// SystemValueFromAlarms is a system's health: the worst of its open alarms'
// effects, Incomplete when nothing worse holds and a slot is incomplete,
// else Healthy. Pure.
func SystemValueFromAlarms(alarms []SystemAlarm, incomplete bool) Value {
	v := alarmsValue(alarms)
	if incomplete {
		v = Worse(v, Incomplete)
	}
	return v
}

// holding is the alarms that hold the system at its health: those whose
// effect is the health. An incomplete or healthy system has none.
func holding(alarms []SystemAlarm) []SystemAlarm {
	v := alarmsValue(alarms)
	if v == Healthy {
		return nil
	}
	var out []SystemAlarm
	for _, a := range alarms {
		if EffectValue(a.Effect) == v {
			out = append(out, a)
		}
	}
	return out
}

// earliestOpened is the alarm opened first, by its open time and then its
// id.
func earliestOpened(as []SystemAlarm) SystemAlarm {
	e := as[0]
	for _, a := range as[1:] {
		if a.Since.Before(e.Since) || (a.Since.Equal(e.Since) && a.ID < e.ID) {
			e = a
		}
	}
	return e
}

// SystemCauseFromAlarms is a system's cause from the alarms holding it:
// impacted when every one is a consequence of a root outside the system,
// own otherwise (and own with no root for an incomplete system no alarm
// holds). The named root is the root of the earliest-opened holding alarm,
// for own and impacted alike; an alarm that is a root names itself. Pure.
func SystemCauseFromAlarms(alarms []SystemAlarm) Cause {
	hold := holding(alarms)
	if len(hold) == 0 {
		return Cause{}
	}
	impacted := true
	for _, a := range hold {
		if a.Root == "" || !a.RootOutside {
			impacted = false
		}
	}
	e := earliestOpened(hold)
	c := Cause{Impacted: impacted, Root: e.Root, RootSince: e.RootSince}
	if e.Root == "" {
		c.Root, c.RootSince = e.ID, e.Since
	}
	return c
}

// SystemReasonFromAlarms is the health in words: the earliest-opened alarm
// holding the system, else each slot that counts and is incomplete, else
// that nothing holds it. It reads the same inputs as SystemValueFromAlarms,
// so the two cannot disagree. Pure.
func SystemReasonFromAlarms(alarms []SystemAlarm, unconditional []Slot, choices []Choice) string {
	if hold := holding(alarms); len(hold) > 0 {
		a := earliestOpened(hold)
		if len(a.Slots) > 0 {
			return "alarm on slot " + strings.Join(a.Slots, ", ") + ": " + a.Message
		}
		return "alarm: " + a.Message
	}
	var parts []string
	for _, r := range countingSlots(unconditional, choices) {
		if r.Incomplete() {
			parts = append(parts, fmt.Sprintf("slot %s is short %d (never installed)", r.Name, r.want()-len(r.Assigned)))
		}
	}
	if len(parts) == 0 {
		return "no alarm is open and no slot is short"
	}
	return strings.Join(parts, "; ")
}
