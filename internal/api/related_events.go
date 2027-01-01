package api

import (
	"context"
	"strconv"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What an alarm or an event is related to (#4198, ADR-4198): the other end of
// each link a related_to rule made. It is apart from the cause. The gateway
// decides what the caller may open (relatedSeen): an end they may not is the
// name and label of its component or system and nothing else.

type relatedBody struct {
	Rule           string     `json:"rule,omitempty" doc:"The correlation rule that linked the two, by name, as it was named then"`
	RuleID         string     `json:"rule_id,omitempty" doc:"The rule's uuid; the rule may since have been changed or deleted"`
	RuleLabel      string     `json:"rule_label,omitempty" doc:"The rule's label as it is now, its name when it has none; absent once the rule is deleted"`
	EventID        string     `json:"event_id,omitempty" doc:"The other event's id, as an event read gives it"`
	EventType      string     `json:"event_type,omitempty" doc:"The other event's type, by name"`
	ReceivedAt     *time.Time `json:"received_at,omitempty" doc:"When the server received the other event, which is what the rule compared"`
	Message        string     `json:"message,omitempty" doc:"The other event's message"`
	AlarmID        string     `json:"alarm_id,omitempty" doc:"The alarm the other event opened; absent when it opened none"`
	Severity       string     `json:"severity,omitempty" doc:"That alarm's severity level"`
	Component      string     `json:"component,omitempty" doc:"The component the other event is on, by name; absent for a system's"`
	ComponentID    string     `json:"component_id,omitempty" doc:"That component's uuid"`
	ComponentLabel string     `json:"component_label,omitempty" doc:"That component's label"`
	System         string     `json:"system,omitempty" doc:"The system the other event is on, by name; absent for a component's"`
	SystemID       string     `json:"system_id,omitempty" doc:"That system's uuid"`
	SystemLabel    string     `json:"system_label,omitempty" doc:"That system's label"`
	Hidden         bool       `json:"hidden,omitempty" doc:"True when you may not open the other end (component:read, or system:read for a system's): component and component_label, or system and system_label, name it, and everything else is left out. One entry stands for all of that component's or system's events"`
}

func toRelatedBodies(rs []storage.Related) []relatedBody {
	if len(rs) == 0 {
		return nil
	}
	out := make([]relatedBody, len(rs))
	for i, r := range rs {
		out[i] = relatedBody{Component: r.ComponentName, ComponentLabel: r.ComponentLabel, System: r.SystemName, SystemLabel: r.SystemLabel, Hidden: r.Hidden}
		if r.Hidden {
			continue
		}
		b := &out[i]
		b.Rule, b.RuleID, b.RuleLabel, b.EventID, b.EventType = r.Rule, r.RuleID, r.RuleLabel, strconv.FormatInt(r.EventID, 10), r.EventType
		b.ReceivedAt, b.Message, b.AlarmID, b.Severity = &r.ReceivedAt, r.Message, r.AlarmID, r.Severity
		b.ComponentID, b.SystemID = r.ComponentID, r.SystemID
	}
	return out
}

// related reads the links of some alarms and events as the caller may see them.
func (a *authenticator) linkedTo(ctx context.Context, gw storage.Gateway, alarmIDs []string, eventIDs []int64) (storage.RelatedTo, error) {
	return gw.ListRelated(ctx, alarmIDs, eventIDs, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read"))
}

// relateAlarms puts on each alarm what it is related to.
func (a *authenticator) relateAlarms(ctx context.Context, gw storage.Gateway, bodies []alarmBody) error {
	ids := make([]string, len(bodies))
	for i := range bodies {
		ids[i] = bodies[i].ID
	}
	got, err := a.linkedTo(ctx, gw, ids, nil)
	if err != nil {
		return err
	}
	for i := range bodies {
		bodies[i].Related = toRelatedBodies(got.Alarms[bodies[i].ID])
	}
	return nil
}

// relatedEvents is what each of some events is related to, by event id.
func (a *authenticator) relatedEvents(ctx context.Context, gw storage.Gateway, events []storage.Event) (map[int64][]storage.Related, error) {
	ids := make([]int64, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	got, err := a.linkedTo(ctx, gw, nil, ids)
	return got.Events, err
}
