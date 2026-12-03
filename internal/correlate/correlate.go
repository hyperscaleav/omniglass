// Package correlate is dependency correlation (#2895, ADR-2895): given the
// dependency graph and the open alarms that can explain others, it names the
// root alarm a component's alarms are consequences of. Pure: storage loads
// the edges and alarms and records the answer.
package correlate

import (
	"sort"
	"time"
)

// Edge is one dependency edge: Dependent depends on Upstream, of any kind
// (power, host, path, signal). Port is a path edge's port on the upstream,
// "" for none.
type Edge struct {
	Dependent, Upstream, Kind, Port string
}

// Alarm is an open alarm that may explain a dependent's alarms. Outage is
// whether its severity takes its component out (an outage explains everything
// downstream of the component); Instance is what it is about within its
// component, so an alarm on a switch's port explains the component plugged
// into that port. Root is the alarm's own root when it is itself consequential
// (and not promoted), "" when it is a root.
type Alarm struct {
	ID        string
	Component string
	Instance  string
	Since     time.Time
	Outage    bool
	Root      string
}

// rootID is the root an explaining alarm passes on: its own root when it is
// consequential, else itself.
func (a Alarm) rootID() string {
	if a.Root != "" {
		return a.Root
	}
	return a.ID
}

// explains reports whether a, open on e's upstream, explains e's dependent:
// an alarm about a port explains the edge on that port alone, whatever its
// level (a port alarm at an outage level says nothing of another port);
// any other alarm explains every edge when it takes the upstream out.
func explains(a Alarm, e Edge) bool {
	if a.Component != e.Upstream {
		return false
	}
	if a.Instance != "" {
		return e.Port != "" && a.Instance == e.Port
	}
	return a.Outage
}

// Root names the root alarm a component's alarms are consequences of, and
// whether there is one. The walk goes up the edges a level at a time from
// component, over every kind, each upstream visited once (a cycle
// terminates); the first level holding an explaining alarm decides, its
// earliest alarm by Since (then the smaller id) winning, and that alarm's own
// root is passed on, so a chain names one root. Nothing on component itself
// ever roots it: an upstream reached back through a cycle is skipped, and so
// is an alarm whose root is an alarm of component's own.
func Root(component string, edges []Edge, alarms []Alarm) (string, bool) {
	up := map[string][]Edge{}
	for _, e := range edges {
		up[e.Dependent] = append(up[e.Dependent], e)
	}
	byComp := map[string][]Alarm{}
	own := map[string]bool{}
	for _, a := range alarms {
		byComp[a.Component] = append(byComp[a.Component], a)
		if a.Component == component {
			own[a.ID] = true
		}
	}
	visited := map[string]bool{component: true}
	level := []string{component}
	for len(level) > 0 {
		var found []Alarm
		var next []string
		for _, c := range level {
			for _, e := range up[c] {
				if e.Upstream == component {
					continue
				}
				for _, a := range byComp[e.Upstream] {
					if explains(a, e) && !own[a.rootID()] {
						found = append(found, a)
					}
				}
				if !visited[e.Upstream] {
					visited[e.Upstream] = true
					next = append(next, e.Upstream)
				}
			}
		}
		if len(found) > 0 {
			sort.Slice(found, func(i, j int) bool {
				if !found[i].Since.Equal(found[j].Since) {
					return found[i].Since.Before(found[j].Since)
				}
				return found[i].ID < found[j].ID
			})
			return found[0].rootID(), true
		}
		level = next
	}
	return "", false
}
