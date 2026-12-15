package health

import (
	"sort"
	"strings"
	"time"
)

// SystemAlarm is one open alarm owned by a system itself (#3200): a standard
// rule's evaluation over the system's slots together. Its level's health effect
// moves the system directly, beside its slots (ADR-0050 as amended by
// ADR-3200); Root names the alarm it is a consequence of, "" for a root.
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

// alarmsValue is the worst its system alarms make a system on their own.
func alarmsValue(alarms []SystemAlarm) Value {
	v := Healthy
	for _, a := range alarms {
		v = Worse(v, EffectValue(a.Effect))
	}
	return v
}

// SystemValueWithAlarms is a system's health from its slots (SystemValueWith)
// and its own open alarms, worst-wins: an outage alarm takes a fully staffed
// system to outage, and clearing it returns the system to the worst of its
// slots. Pure.
func SystemValueWithAlarms(unconditional []Slot, choices []Choice, alarms []SystemAlarm) Value {
	return Worse(SystemValueWith(unconditional, choices), alarmsValue(alarms))
}

// SystemCauseWithAlarms is SystemCause with the system's own alarms among the
// pullers: an alarm at the health state's level pulls the system there, for its
// own reason unless it is a consequence (#2895's root model), and an alarm
// below it decides nothing, as a lesser slot does not. Pure.
func SystemCauseWithAlarms(unconditional []Slot, choices []Choice, alarms []SystemAlarm) Cause {
	verdict := SystemValueWithAlarms(unconditional, choices, alarms)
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

// SystemReasonWithAlarms is SystemReason with the system's own alarms named
// beside the slots, worst first, an alarm before a slot at the same level:
// the reason reads the same inputs as SystemValueWithAlarms, so the two
// cannot disagree. Pure.
func SystemReasonWithAlarms(unconditional []Slot, choices []Choice, alarms []SystemAlarm) string {
	type part struct {
		v    Value
		text string
	}
	var parts []part
	for _, a := range alarms {
		if v := EffectValue(a.Effect); v != Healthy {
			parts = append(parts, part{v, "alarm " + a.Message})
		}
	}
	slots := append([]Slot(nil), unconditional...)
	for _, c := range choices {
		if active, ok := c.Active(); ok {
			slots = append(slots, active.Slots...)
		}
	}
	for _, r := range slots {
		if v := r.Contributes(); v != Healthy {
			parts = append(parts, part{v, slotReason(r)})
		}
	}
	if len(parts) == 0 {
		return "no slot is impaired"
	}
	sort.SliceStable(parts, func(i, j int) bool { return parts[i].v > parts[j].v })
	texts := make([]string, len(parts))
	for i, p := range parts {
		texts[i] = p.text
	}
	return strings.Join(texts, "; ")
}
