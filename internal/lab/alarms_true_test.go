package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// impairedComponents is the ids of the components the lab's simulator holds
// an impairment for: the dev fleet's seeded faults (#2434), broken on purpose.
func impairedComponents(ctx context.Context, c *http.Client, base string) (map[string]bool, error) {
	var sim struct {
		Devices []struct {
			ComponentID string          `json:"component_id"`
			Impairment  json.RawMessage `json:"impairment"`
		} `json:"devices"`
	}
	if err := getJSON(ctx, c, base+"/api/v1/outposts/"+OutpostName+"/simulation", &sim); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, d := range sim.Devices {
		if len(d.Impairment) > 0 && string(d.Impairment) != "null" {
			out[d.ComponentID] = true
		}
	}
	return out, nil
}

// labAlarm is an open alarm as the fleet's alarm queue reads it.
type labAlarm struct {
	ID          string `json:"id"`
	OwnerKind   string `json:"owner_kind"`
	Component   string `json:"component"`
	ComponentID string `json:"component_id"`
	System      string `json:"system"`
	SystemID    string `json:"system_id"`
	Rule        string `json:"raised_by_rule"`
	RuleID      string `json:"raised_by_rule_id"`
	Message     string `json:"message"`
}

// onSystem is whether the alarm is on a system, which has no component.
func (a labAlarm) onSystem() bool { return a.OwnerKind == "system" }

// owner is the name the alarm is on, for the lines that report it.
func (a labAlarm) owner() string {
	if a.onSystem() {
		return a.System
	}
	return a.Component
}

// ownerID is the uuid the alarm is on, a system's or a component's.
func (a labAlarm) ownerID() string {
	if a.onSystem() {
		return a.SystemID
	}
	return a.ComponentID
}

// eventsPath is where the alarm's owner lists its events.
func (a labAlarm) eventsPath() string {
	if a.onSystem() {
		return "/api/v1/systems/" + url.PathEscape(a.SystemID) + "/events?limit=200"
	}
	return "/api/v1/components/" + url.PathEscape(a.ComponentID) + "/events?limit=200"
}

// rulePath is where the alarm's rule lists what it holds, found by the rule's
// uuid in the catalog the alarm's kind of owner uses.
func (a labAlarm) rulePath(ctx context.Context, c *http.Client, base string) (string, error) {
	collection, key := "event-rules", "event_rules"
	if a.onSystem() {
		collection, key = "system-event-rules", "system_event_rules"
	}
	var list map[string][]struct {
		ID        string `json:"id"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	}
	if err := getJSON(ctx, c, base+"/api/v1/"+collection, &list); err != nil {
		return "", err
	}
	for _, r := range list[key] {
		if r.ID == a.RuleID {
			return "/api/v1/" + collection + "/" + r.Namespace + "/" + url.PathEscape(r.Name) + "/state", nil
		}
	}
	return "", fmt.Errorf("rule %s (%s) is in no %s", a.Rule, a.RuleID, collection)
}

func openLabAlarms(ctx context.Context, c *http.Client, base string) ([]labAlarm, error) {
	var out struct {
		Alarms []labAlarm `json:"alarms"`
	}
	err := getJSON(ctx, c, base+"/api/v1/alarms", &out)
	return out.Alarms, err
}

// untrueAlarms is the lab's account of #2434: every open alarm was raised by
// a rule, carries the event that raised it, is one its rule still holds
// firing on the component, and, for a reachability alarm, sits on a component
// whose reachability reads down. It also names any seeded fault whose device
// holds no open alarm. It returns what is not true, empty once all is.
func untrueAlarms(ctx context.Context, c *http.Client, base string) ([]string, error) {
	alarms, err := openLabAlarms(ctx, c, base)
	if err != nil {
		return nil, err
	}
	impaired, err := impairedComponents(ctx, c, base)
	if err != nil {
		return nil, err
	}
	var bad []string
	alarmed := map[string]bool{}
	for _, a := range alarms {
		alarmed[a.ComponentID] = true
		if a.Rule == "" {
			bad = append(bad, fmt.Sprintf("%s: %q has no rule behind it", a.owner(), a.Message))
			continue
		}
		var evs struct {
			Events []struct {
				AlarmID string `json:"alarm_id"`
			} `json:"events"`
		}
		if err := getJSON(ctx, c, base+a.eventsPath(), &evs); err != nil {
			return nil, err
		}
		fired := false
		for _, e := range evs.Events {
			fired = fired || e.AlarmID == a.ID
		}
		if !fired {
			bad = append(bad, fmt.Sprintf("%s: %q has no triggering event", a.owner(), a.Message))
		}
		var state struct {
			Firings []struct {
				ComponentID string `json:"component_id"`
				SystemID    string `json:"system_id"`
			} `json:"firings"`
		}
		statePath, err := a.rulePath(ctx, c, base)
		if err != nil {
			return nil, err
		}
		if err := getJSON(ctx, c, base+statePath, &state); err != nil {
			return nil, err
		}
		firing := false
		for _, f := range state.Firings {
			firing = firing || (f.ComponentID != "" && f.ComponentID == a.ComponentID) || (f.SystemID != "" && f.SystemID == a.SystemID)
		}
		if !firing {
			bad = append(bad, fmt.Sprintf("%s: %q is open while %s no longer fires on it", a.owner(), a.Message, a.Rule))
		}
		if a.Rule == "reachability-lost" && !a.onSystem() {
			var reach struct {
				Endpoints []struct {
					Verdict *struct {
						Value string `json:"value"`
					} `json:"reachability"`
				} `json:"endpoints"`
			}
			if err := getJSON(ctx, c, base+"/api/v1/components/"+a.ComponentID+"/reachability", &reach); err != nil {
				return nil, err
			}
			down := false
			for _, e := range reach.Endpoints {
				down = down || (e.Verdict != nil && e.Verdict.Value == "down")
			}
			if !down {
				bad = append(bad, fmt.Sprintf("%s: reachability lost while every endpoint reads up", a.Component))
			}
		}
	}
	for id := range impaired {
		if !alarmed[id] {
			bad = append(bad, fmt.Sprintf("component %s is impaired and holds no open alarm", id))
		}
	}
	return bad, nil
}
