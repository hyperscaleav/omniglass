package health

import (
	"strings"
	"time"
)

// A system's health comes from its alarms, as a component's does (#3645,
// ADR-3331): the worst of its open alarms' effects. Slots and the members in
// them reach it only through the alarms of the rules that read them.

// SystemAlarm is one open alarm owned by a system itself (#3200). Its level's
// health effect is what it does to the system; Root names the alarm it is a
// consequence of, "" for a root.
type SystemAlarm struct {
	ID        string
	Since     time.Time
	Effect    string
	Message   string
	Root      string
	RootSince time.Time
	// RootOutside is whether Root is outside the system (#3656): not on the
	// system, a member of it, a system inside it at any depth, or a member
	// of one of those.
	RootOutside bool
	// Slots is the slots the alarm names (alarm_slot), for the reason.
	Slots []string
}

// SystemValue is a system's health: the worst of its open alarms' effects,
// Healthy when none affects health. Pure.
func SystemValue(alarms []SystemAlarm) Value {
	v := Healthy
	for _, a := range alarms {
		v = Worse(v, EffectValue(a.Effect))
	}
	return v
}

// holding is the alarms that hold the system at its health: those whose
// effect is the health. A healthy system has none.
func holding(alarms []SystemAlarm) []SystemAlarm {
	v := SystemValue(alarms)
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

// SystemCause is a system's cause from the alarms holding it: impacted when
// every one is a consequence of a root outside the system, own otherwise. The
// named root is the root of the earliest-opened holding alarm, for own and
// impacted alike; an alarm that is a root names itself. Pure.
func SystemCause(alarms []SystemAlarm) Cause {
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

// SystemReason is the health in words: the earliest-opened alarm holding the
// system, else that none does. It reads the same inputs as SystemValue, so
// the two cannot disagree. Pure.
func SystemReason(alarms []SystemAlarm) string {
	hold := holding(alarms)
	if len(hold) == 0 {
		return "no open alarm affects its health"
	}
	a := earliestOpened(hold)
	if len(a.Slots) > 0 {
		return "alarm on slot " + strings.Join(a.Slots, ", ") + ": " + a.Message
	}
	return "alarm: " + a.Message
}
