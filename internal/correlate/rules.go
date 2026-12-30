package correlate

import (
	"slices"
	"time"
)

// The values the platform's own rules read. Each is a shipped property type.
const (
	ReachableKey = "endpoint-reachable"
	LinkKey      = "link-state"
	SignalKey    = "signal-state"
)

// What an alarm's severity does to its component, as a severity level says it.
const (
	EffectOutage   = "outage"
	EffectDegraded = "degraded"
)

// NoticeGap is how long before its cause an alarm may open and still be caused
// by it. A display can be noticed before the switch that took it down. One
// that opened longer ago than this had already failed for another reason. A
// rule with a shorter time limit allows no more than its limit.
const NoticeGap = 5 * time.Minute

// Rule is a correlation rule (#4174, ADR-4174) as the chooser reads it: a
// related event, on a component the event's component depends on, caused the
// event. A Downstream rule looks the other way (#4166): the related event is on
// a component that depends on the event's, at the very port the event is about,
// and it counts only when something else caused it. Storage hands the chooser the rules that are on. The rule's other
// fields, and the values nothing reads yet, are storage's to refuse.
type Rule struct {
	// ID and Name are the rule's; the name orders the rules, so an answer never
	// hangs on the order they are read in.
	ID, Name string
	// Shipped is whether the platform ships it: it then speaks of the shipped
	// values alone, and an operator's own value of the same name is not one.
	Shipped bool
	// Event and Related are the values the two alarms' rules read.
	Event, Related string
	// Effect is what the related alarm does to its component, "" for anything.
	Effect string
	// Protocols is what the relationship between the two may carry.
	Protocols []string
	// SamePort is whether the alarm on the component that provides must be about
	// the port the relationship comes from: the related alarm, or the event's own
	// on a Downstream rule, where it always holds.
	SamePort bool
	// Downstream is whether the related alarm is on a component that depends on
	// the event's, and Caused whether that alarm must have a cause of its own that
	// is not the event's alarm. The two go together.
	Downstream, Caused bool
	// TimeLimit is the longest time between the two events.
	TimeLimit time.Duration
}

// along reports whether the rule travels along e.
func (r Rule) along(e Edge) bool { return slices.Contains(r.Protocols, e.Protocol) }

// Miss is the first thing about a rule that did not fit, "" when all of it did.
// The later a miss is in misses, the closer the rule came.
type Miss string

const (
	MissOff          Miss = "off"
	MissEvent        Miss = "event"
	MissRelationship Miss = "relationship"
	MissRelated      Miss = "related_event"
	MissEffect       Miss = "alarm_effect"
	MissCaused       Miss = "caused"
	MissPort         Miss = "same_port"
	MissTime         Miss = "time_limit"
	MissLoop         Miss = "loop"
)

// Misses is every way a rule can miss, in the order it is checked.
var Misses = []Miss{MissOff, MissEvent, MissRelationship, MissRelated, MissEffect, MissCaused, MissPort, MissTime, MissLoop}

// misses is the first thing about a that keeps it from being the rule's related
// event along e, but for time and place in the chain. A port that is not known,
// on the alarm or on the relationship, is never the same port.
func (r Rule) misses(a Alarm, e Edge) Miss {
	switch {
	case a.Key == "" || a.Key != r.Related:
		return MissRelated
	case r.Effect != "" && a.Effect != r.Effect:
		return MissEffect
	case r.SamePort && !r.Downstream && (a.Instance == "" || a.Instance != e.Port):
		return MissPort
	}
	return ""
}

// Verdict is what one rule says of an alarm: the first thing that did not fit,
// "" when all of it does. Where the rule found a relationship, Edge is the one
// it came closest along and Via the component at its other end; where it found
// the related event there, Alarm is it.
type Verdict struct {
	Rule  string
	Miss  Miss
	Alarm string
	Via   string
	Edge  Edge
}

// Explain says of each of r's rules why it does not link x, one verdict a rule,
// in the rules' order. A rule is tried along everything it could go: its
// verdict is the try that came closest. It walks as Root does, so a rule with
// no miss is one Root would link x by if it were asked now.
func Explain(x Alarm, r Round) []Verdict {
	g := newGraph(r.Rules, r.Edges, slices.Clone(r.Alarms))
	g.settle(nil)
	out := make([]Verdict, 0, len(g.rules))
	for _, rule := range g.rules {
		v := Verdict{Rule: rule.ID, Miss: MissRelationship}
		if x.Key == "" || rule.Event != x.Key {
			v.Miss = MissEvent
		} else {
			g.offered(x, rule.ID, func(miss Miss, alarm, via string, e Edge) {
				if closer(miss, v.Miss) {
					v.Miss, v.Alarm, v.Via, v.Edge = miss, "", via, e
					// An alarm on another value is not the related event.
					if miss != MissRelated {
						v.Alarm = alarm
					}
				}
			})
		}
		out = append(out, v)
	}
	return out
}

// closer reports whether a rule that missed by a came closer than one that
// missed by b.
func closer(a, b Miss) bool {
	return b != "" && (a == "" || slices.Index(Misses, a) > slices.Index(Misses, b))
}
