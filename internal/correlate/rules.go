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

// Rule is one pair of a correlation rule (#4174, ADR-4174) as the chooser reads
// it. A rule that lists several events on a side (#4591) is one Rule for each
// pair, all with its ID: a
// related event, on a component the event's component depends on, caused the
// event. A Downstream rule looks the other way (#4166): the related event is on
// a component that depends on the event's, at the very port the event is about,
// and it counts only when something else caused it. Storage hands the chooser the rules that are on. The rule's other
// fields, and the values nothing reads yet, are storage's to refuse.
type Rule struct {
	// ID and Name are the rule's; the name and then the pair order them, so an
	// answer never hangs on the order they are read or listed in.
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
	// When narrows what the fields above picked: given the event, the related
	// event found and the relationship the rule went along, whether the rule still
	// fits. Nil for a rule that says no more than its fields. One that cannot
	// answer must say no.
	When func(event, related Alarm, e Edge) bool
	// Checks is how many things When reads. Of two rules that fit the same two
	// alarms, the one that checks more is the one named.
	Checks int
	// Since and Until are the versions of the rules this form of the rule is for:
	// from Since, and up to but not Until, 0 for no end. A rule that was changed
	// has a form for the alarms open at the time and one for those that opened
	// after (#4197).
	Since, Until int64
}

// covers reports whether the rule, in this form, applies to x: the rules x opened
// under are the ones it is asked by for as long as it is open.
func (r Rule) covers(x Alarm) bool {
	return r.Since <= x.Version && (r.Until == 0 || x.Version < r.Until)
}

// along reports whether the rule travels along e.
func (r Rule) along(e Edge) bool { return slices.Contains(r.Protocols, e.Protocol) }

// Miss is the first thing about a rule that did not fit, "" when all of it did.
// The later a miss is in misses, the closer the rule came.
type Miss string

const (
	MissOff          Miss = "off"
	MissNewer        Miss = "newer"
	MissEvent        Miss = "event"
	MissRelationship Miss = "relationship"
	MissRelated      Miss = "related_event"
	MissEffect       Miss = "alarm_effect"
	MissCaused       Miss = "caused"
	MissPort         Miss = "same_port"
	MissTime         Miss = "time_limit"
	MissLoop         Miss = "loop"
	MissWhen         Miss = "when"
)

// Misses is every way a rule can miss, in the order it is checked.
var Misses = []Miss{MissOff, MissNewer, MissEvent, MissRelationship, MissRelated, MissEffect, MissCaused, MissPort, MissTime, MissLoop, MissWhen}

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
// the related event there, Alarm is it, and Event and Related the pair of values
// it was found by.
type Verdict struct {
	Rule           string
	Miss           Miss
	Alarm          string
	Via            string
	Edge           Edge
	Event, Related string
}

// Explain says of each of r's rules why it does not link x, one verdict a rule,
// in the rules' order. A rule is tried along everything it could go, by each of
// its pairs: its verdict is the try that came closest. It walks as Root does, so
// a rule with no miss is one Root would link x by if it were asked now. A rule x
// opened too early for says so (MissNewer), and an earlier form of a rule speaks
// for it when x opened under that one.
func Explain(x Alarm, r Round) []Verdict {
	g := newGraph(r.Rules, r.Edges, slices.Clone(r.Alarms))
	g.settle(nil)
	out := make([]Verdict, 0, len(g.rules))
	// covered is the rules with a form that applies to x, and named those of them
	// with a pair whose event is x's.
	covered, named := map[string]bool{}, map[string]bool{}
	for _, rule := range g.rules {
		if rule.covers(x) {
			covered[rule.ID] = true
			named[rule.ID] = named[rule.ID] || x.Key != "" && rule.Event == x.Key
		}
	}
	said := map[string]bool{}
	for _, rule := range g.rules {
		if said[rule.ID] {
			continue
		}
		if !rule.covers(x) {
			if !covered[rule.ID] && rule.Until == 0 {
				said[rule.ID] = true
				out = append(out, Verdict{Rule: rule.ID, Miss: MissNewer})
			}
			continue
		}
		said[rule.ID] = true
		v := Verdict{Rule: rule.ID, Miss: MissEvent}
		if named[rule.ID] {
			v.Miss = MissRelationship
			g.offered(x, rule.ID, func(miss Miss, alarm, via string, e Edge, related string) {
				if closer(miss, v.Miss) {
					v.Miss, v.Alarm, v.Via, v.Edge, v.Event, v.Related = miss, "", via, e, "", ""
					// An alarm on another value is not the related event.
					if miss != MissRelated {
						v.Alarm, v.Event, v.Related = alarm, x.Key, related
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
