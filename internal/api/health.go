package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The health read: what a system or location's verdict is, WHY, and when it last
// changed. The why is the point. A bare "degraded" tells an operator nothing they
// can act on, so a system's report names the impaired slot, which assigned
// components are down, and the alarm that took each one down; a location's
// report names the systems beneath it with their verdicts, and the system read
// explains the rest.
//
// The verdict served is computed from the very evidence served beside it, so
// the two can never be produced by different code paths landing on different
// answers; a slot can still show impaired without moving the verdict, though,
// when it belongs to a choice's alternate that lost (#626): that slot's
// active flag is false, which is what tells a reader the impairment is not
// the reason for the headline, not a contradiction of it. Reading still
// WRITES nothing: the writes that change health record the transitions, so a
// page view can never stamp a transition at the time somebody looked. The
// transitions are that record.

// healthHistoryWindow is the default span of transitions returned with a
// report, the same shape the reachability strip uses: the last 30 days.
const healthHistoryWindow = 30 * 24 * time.Hour

// The range every health read takes (#2305), so a range picker can drive the
// system, location and component reads alike.

type systemHealthInput struct {
	Name  string    `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Since time.Time `query:"since" doc:"Only the transitions recorded at or after this RFC 3339 time. Defaults to 30 days before until, or before now when until is absent" example:"2026-11-01T00:00:00Z"`
	Until time.Time `query:"until" doc:"Only the transitions recorded at or before this RFC 3339 time. Defaults to now; must not be earlier than since" example:"2026-11-23T00:00:00Z"`
}

type locationHealthInput struct {
	Name  string    `path:"name" doc:"The location's name, or a dotted address (e.g. boi.17c.415a)"`
	Since time.Time `query:"since" doc:"Only the transitions recorded at or after this RFC 3339 time. Defaults to 30 days before until, or before now when until is absent" example:"2026-11-01T00:00:00Z"`
	Until time.Time `query:"until" doc:"Only the transitions recorded at or before this RFC 3339 time. Defaults to now; must not be earlier than since" example:"2026-11-23T00:00:00Z"`
}

type componentHealthInput struct {
	Name  string    `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"hq.west.level-2.boardroom-a.$comp.videobar-1"`
	Since time.Time `query:"since" doc:"Only the transitions recorded at or after this RFC 3339 time. Defaults to 30 days before until, or before now when until is absent" example:"2026-11-01T00:00:00Z"`
	Until time.Time `query:"until" doc:"Only the transitions recorded at or before this RFC 3339 time. Defaults to now; must not be earlier than since" example:"2026-11-23T00:00:00Z"`
}

// healthRange turns the query into the Gateway's range: the default trailing 30 days.
func healthRange(since, until time.Time) (storage.HealthRange, error) {
	return historyRange(since, until, healthHistoryWindow)
}

// historyRange turns a read's since and until into the Gateway's range. since
// after until is a 400. An absent since is the trailing window: measured on the
// database's clock when until is absent too (so the server never names that
// boundary), else window before the until the caller named.
func historyRange(since, until time.Time, window time.Duration) (storage.HistoryRange, error) {
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return storage.HistoryRange{}, huma.Error400BadRequest("since must not be after until")
	}
	r := storage.HistoryRange{Since: since, Until: until}
	if r.Since.IsZero() {
		if r.Until.IsZero() {
			r.Window = window
		} else {
			r.Since = r.Until.Add(-window)
		}
	}
	return r, nil
}

type healthAlarmBody struct {
	ID          string    `json:"id"`
	Component   string    `json:"component" doc:"The component the alarm is on, by name; empty when it is on a child system"`
	ComponentID string    `json:"component_id" doc:"The component's uuid; empty when the alarm is on a child system"`
	System      string    `json:"system,omitempty" doc:"The child system the alarm is on, by name; absent when it is on a component"`
	SystemID    string    `json:"system_id,omitempty" doc:"That child system's uuid"`
	Severity    string    `json:"severity"`
	Message     string    `json:"message"`
	Instance    string    `json:"instance,omitempty" doc:"What a rule's alarm is about within its component: the instance of the sample its rule judged, such as the endpoint a reachability alarm names. Two alarms of one rule on one component differ only here. Absent for a hand-raised alarm and for a rule that judges one series per component"`
	RaisedAt    time.Time `json:"raised_at"`
	// The acknowledgement, with the same names and rules as the component alarm
	// list (alarmBody), so a system page can show and offer it without opening
	// each component (#990). Orthogonal to cleared (ADR-0109).
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty" doc:"When a human first recorded seeing this alarm; null while nobody has. Independent of cleared_at"`
	AcknowledgedBy string     `json:"acknowledged_by,omitempty" doc:"Who acknowledged it, by name; empty while unacknowledged, or once that user has been purged (the audit log keeps the name)"`
	Acknowledged   bool       `json:"acknowledged" doc:"Whether anybody has recorded seeing this alarm; says nothing about whether it is still raised"`
	// The snooze, with the same names as the component alarm list (alarmBody),
	// so a system page offers Snooze or Unsnooze beside the acknowledgement
	// (#2448). Independent of acknowledged and cleared.
	SnoozedUntil *time.Time `json:"snoozed_until,omitempty" doc:"Until when the alarm (by component and dedup_key) is snoozed: its notifications are written suppressed until then. Null while it is not snoozed. Independent of acknowledged and cleared_at"`
	SnoozedBy    string     `json:"snoozed_by,omitempty" doc:"Who snoozed the alarm, by name; empty while it is not snoozed, or once that user has been purged (the audit log keeps the name)"`
	// Dependency correlation (#3100), as the alarm list carries it.
	Caused    bool           `json:"caused,omitempty" doc:"Whether another alarm caused this one: root_alarm. False for a root"`
	RootAlarm *alarmRootBody `json:"root_alarm,omitempty" doc:"The root alarm this one is caused by; absent for a root. When the root's component is outside the caller's component:read it is named by component and component_label alone (ADR-3869)"`
}

type healthSlotBody struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	Quorum     int    `json:"quorum"`
	Satisfying int    `json:"satisfying" doc:"How many of those assigned are working: no open alarm that means outage, and, for a service, still listing this system. A degraded one still counts"`
	Healthy    int    `json:"healthy" doc:"How many of those assigned are healthy: working, with no open alarm that means degraded"`
	// Short and Spare are occupancy-aware, unlike the slots read's
	// understaffed (Quorum minus len(assigned_to), health-blind): a slot can
	// report understaffed 0 here and still be short if an assigned
	// component's own verdict is outage. They live here rather than on the
	// declaration read because computing them needs each occupant's
	// current verdict, which only this read resolves.
	Short      int                     `json:"short" doc:"How many more occupants the slot needs to reach quorum, counting only those working; zero once it does. Diverges from the slots read's understaffed when an assigned component is down"`
	Spare      int                     `json:"spare" doc:"How many occupants the slot has beyond quorum; zero at or below quorum"`
	Impaired   bool                    `json:"impaired" doc:"True when satisfying is below quorum"`
	AssignedTo []string                `json:"assigned_to" doc:"The assigned components the caller may read (component:read), or the child systems (system:read) in a slot that holds systems, by name; satisfying, short and spare count every one assigned"`
	Hidden     int                     `json:"hidden" doc:"How many of those assigned the caller may not read (component:read, or system:read for a child system): unopened_occupants names them. A service is in services instead, and not counted here. Zero for a caller who may read every occupant"`
	Unopened   []NameRef               `json:"unopened_occupants,omitempty" doc:"Those assigned that the caller cannot open, by name and label alone (ADR-4472); absent when there are none"`
	Services   []healthSlotServiceBody `json:"services,omitempty" doc:"The services that fill the slot through their link to the system, each with its own health. One the caller may not read is named here too, with no component_id (ADR-3869). Absent when the slot has none"`
	Down       []string                `json:"down" doc:"Those assigned that the caller may read whose own health is outage, also when the slot has enough without them; empty when the slot is merely short-staffed or only degraded"`
	Alarms     []healthAlarmBody       `json:"alarms" doc:"The active alarms on those down"`
	// Choice, Alternate and Active are the #626 grouping: a slot can belong
	// to an exclusive-or group instead of contributing unconditionally.
	// Choice and Alternate are empty for an unconditional slot (it always
	// counts, active is always true). A slot whose Active is false can
	// still show Impaired true: it is impaired on its own terms, but it is
	// not why the system's verdict reads what it does, because its choice
	// was answered through a different alternate. Rendering impaired
	// without checking active is exactly the contradiction this field
	// exists to prevent: it reads as an impairment the verdict ignored,
	// when it is really one the verdict was never going to count.
	Choice    string `json:"choice,omitempty" doc:"The choice this slot belongs to; absent when the slot is unconditional"`
	Alternate string `json:"alternate,omitempty" doc:"The alternate within choice this slot belongs to; absent when the slot is unconditional"`
	Active    bool   `json:"active" doc:"True for an unconditional slot, or a slot whose alternate is the one currently answering its choice. False means the shipped rules do not check this slot"`
}

// healthSlotServiceBody is a service in a slot, with its own health (#3756).
type healthSlotServiceBody struct {
	Component      string `json:"component" doc:"The service's name"`
	ComponentLabel string `json:"component_label,omitempty" doc:"What an operator reads for it; absent when it has no label"`
	ComponentID    string `json:"component_id,omitempty" doc:"Its uuid, the address to navigate by. Absent where the caller may not read the service (component:read), who sees its name and label alone"`
	Health         string `json:"health,omitempty" enum:"healthy,degraded,outage" doc:"The service's own health, from its open alarms. Absent where the caller may not read the service (component:read)"`
	Presence       string `json:"presence,omitempty" enum:"live,missing,never_reported,unknown" doc:"What the service says of this system's record, as on their relationship; absent where the caller may not read the service: live while it lists the system, missing once it no longer does, never_reported before it has (the service does not count as in the slot yet), unknown while the service is not heard"`
}

// healthMemberBody is one member of a system on its health report (#2459): every
// member, slotted or not, with its open alarms and whether it fills a slot, so
// the console lists every alarm in the system without working out which members
// a slot covers.
type healthMemberBody struct {
	Kind        string            `json:"kind" enum:"component,system" doc:"What the member is: a component, or a child system"`
	Name        string            `json:"name"`
	ID          string            `json:"id" doc:"The member's uuid: a component's, or a child system's"`
	Health      string            `json:"health" doc:"The member's own health: healthy, degraded or outage from its open alarms, or unknown when nothing has ever observed a component. A child system's is by its own open alarms only, which is what its slot counts"`
	OutsideSlot bool              `json:"outside_slot" doc:"True when the member fills no slot in this system. Nothing covers for such a component, so an alarm on it that means outage or degraded counts against the system through the shipped rules. A child system in no slot never affects this system's health"`
	Slot        string            `json:"slot,omitempty" doc:"The name of the slot the member fills in this system (as slots[].name); absent when outside_slot"`
	Alarms      []healthAlarmBody `json:"alarms" doc:"The member's open alarms, newest first"`
}

type healthSystemBody struct {
	ID       string `json:"id" doc:"The system's id"`
	Name     string `json:"name" doc:"The system's short name; not unique across rooms, so address the system by path"`
	Path     string `json:"path" doc:"The system's dotted address, unique: the handle GET /systems/{name} resolves"`
	Label    string `json:"label" doc:"The system's display label"`
	Location string `json:"location" doc:"The dotted path of the location the system is placed at; empty when unplaced"`
	Health   string `json:"health"`
}

type healthTransitionBody struct {
	TS     time.Time `json:"ts"`
	Health string    `json:"health" doc:"healthy, degraded, or outage; a transition recorded by an older release may also read incomplete, a slot short of parts never put in, which is now the system-incomplete rule's alarm"`
	// The cause recorded with the transition (#3102, ADR-2895).
	Cause     string         `json:"cause,omitempty" enum:"own,impacted" doc:"Why the health was what it was from this transition: impacted when every alarm pulling the owner down was caused by an upstream outage, own otherwise. Absent on a healthy transition and on one recorded before causes were"`
	RootAlarm *alarmRootBody `json:"root_alarm,omitempty" doc:"The earliest root alarm the owner sat under from this transition, impacted or mixed; absent for none. When its component is outside the caller's component:read it is named by component and component_label alone (ADR-3869)"`
}

type fleetHealthOutput struct {
	Body struct {
		OwnerKind       string                 `json:"owner_kind"`
		Owner           string                 `json:"owner"`
		Health          string                 `json:"health" doc:"healthy, degraded, or outage, as last recorded. A system's is the worst of its open alarms, by their level's health effect, and healthy when none affects health; a fault in a component moves it only through the alarm of a rule that reads it, such as the shipped component-outage and component-degraded. A location's is the worst of the systems beneath it"`
		Reason          string                 `json:"reason,omitempty" doc:"A system's health in words: the earliest-opened alarm holding it, with its slots (for example: alarm on slot display: ...), else that nothing holds it. Absent for a location"`
		Slots           []healthSlotBody       `json:"slots" doc:"Every slot the system needs filled, as information: who fills it, how many are working and healthy, and whether it counts. It does not decide the health; the alarms do. Empty for a location"`
		Members         []healthMemberBody     `json:"members" doc:"Every member of a system with its own health, its open alarms, and whether it fills a slot; empty for a location"`
		UnopenedMembers []NameRef              `json:"unopened_members,omitempty" doc:"The members of a system that the caller cannot open and that fill no slot, by name and label alone (ADR-4472); one in a slot is named in the slot's unopened_occupants. Absent when there are none"`
		Systems         []healthSystemBody     `json:"systems" doc:"The systems beneath a location with their health; empty for a system"`
		Transitions     []healthTransitionBody `json:"transitions" doc:"The recorded transitions over the window, oldest first: one entry per change, never a sample"`
		CarriedIn       string                 `json:"carried_in,omitempty" doc:"The health in force when the range opened: the last recorded transition before its start, whether the caller bounded the start (an explicit since, or the one derived from until) or the default window opened it. Absent when nothing was recorded before it. A timeline draws the stretch before the first transition from it, and uptime counts that stretch as it"`
		FirstRecordedAt *time.Time             `json:"first_recorded_at,omitempty" doc:"When this owner's health was first recorded; absent if never. How long it has been watched, whatever the range"`
		Cause           string                 `json:"cause,omitempty" enum:"own,impacted" doc:"Why the health is what it is: impacted when every alarm holding the owner at its health is caused by a root outside it (the owner reads Outage, impacted by the root), own otherwise. The health's worst-wins order never moves for it. Absent while healthy (#3102)"`
		RootAlarm       *alarmRootBody         `json:"root_alarm,omitempty" doc:"The root alarm behind the health. For a system, the root of the earliest-opened alarm holding it, own or impacted; an alarm that is a root names itself. Absent for none. When its component is outside the caller's component:read it is named by component and component_label alone (ADR-3869)"`
		Alarms          []alarmBody            `json:"alarms,omitempty" doc:"A system's own open alarms (#3200), each raised by a system event rule (the shipped ones among them), naming the slots and, within the caller's component:read, the members behind it. They decide the system's health, by their level's health effect. Absent for a location and a component"`
	}
}

func toHealthOutput(rep *storage.HealthReport) *fleetHealthOutput {
	out := &fleetHealthOutput{}
	out.Body.OwnerKind = rep.OwnerKind
	out.Body.Owner = rep.OwnerID
	out.Body.Health = rep.Verdict
	out.Body.CarriedIn = rep.CarriedIn
	out.Body.FirstRecordedAt = rep.FirstRecorded
	out.Body.Slots = make([]healthSlotBody, 0, len(rep.Slots))
	for i := range rep.Slots {
		out.Body.Slots = append(out.Body.Slots, toHealthSlotBody(&rep.Slots[i]))
	}
	out.Body.Reason = rep.Reason
	out.Body.UnopenedMembers = nameRefs(rep.UnopenedMembers)
	out.Body.Members = make([]healthMemberBody, 0, len(rep.Members))
	for _, m := range rep.Members {
		out.Body.Members = append(out.Body.Members, healthMemberBody{
			Kind: m.Kind, Name: m.Name, ID: m.ID, Health: m.Health, OutsideSlot: m.OutsideSlot, Slot: m.Slot,
			Alarms: toHealthAlarmBodies(m.Alarms),
		})
	}
	out.Body.Systems = make([]healthSystemBody, 0, len(rep.Systems))
	for _, s := range rep.Systems {
		out.Body.Systems = append(out.Body.Systems, healthSystemBody{ID: s.ID, Name: s.Name, Path: s.Path, Label: s.Label, Location: s.Location, Health: s.Verdict})
	}
	out.Body.Cause = rep.Cause
	out.Body.RootAlarm = healthRootOf(rep.OwnerKind, rep.RootAlarmID, rep.RootComponentID, rep.RootComponentName, rep.RootComponentLabel)
	for i := range rep.Alarms {
		out.Body.Alarms = append(out.Body.Alarms, toAlarmBody(&rep.Alarms[i]))
	}
	out.Body.Transitions = make([]healthTransitionBody, 0, len(rep.Transitions))
	for _, t := range rep.Transitions {
		out.Body.Transitions = append(out.Body.Transitions, healthTransitionBody{TS: t.TS, Health: t.Value, Cause: t.Cause,
			RootAlarm: healthRootOf(rep.OwnerKind, t.RootAlarmID, t.RootComponentID, t.RootComponentName, t.RootComponentLabel)})
	}
	return out
}

func healthRootOf(ownerKind, id, componentID, component, label string) *alarmRootBody {
	// A system's root may be its own alarm (#3209), with no component to name.
	if id == "" || (componentID == "" && ownerKind != "system") {
		return nil
	}
	return &alarmRootBody{ID: id, Component: component, ComponentLabel: label, ComponentID: componentID}
}

// healthOut is a health report's body with every root it names cut to a name
// and label outside the caller's component:read (#3102, the rule scrubRoots
// holds).
func (a *authenticator) healthOut(ctx context.Context, gw storage.Gateway, rep *storage.HealthReport) (*fleetHealthOutput, error) {
	out := toHealthOutput(rep)
	roots := []**alarmRootBody{&out.Body.RootAlarm}
	for i := range out.Body.Transitions {
		roots = append(roots, &out.Body.Transitions[i].RootAlarm)
	}
	// The root behind the health is named alone; one on an alarm also says
	// what it says.
	named := len(roots)
	for i := range out.Body.Members {
		for j := range out.Body.Members[i].Alarms {
			roots = append(roots, &out.Body.Members[i].Alarms[j].RootAlarm)
		}
	}
	for i := range out.Body.Slots {
		for j := range out.Body.Slots[i].Alarms {
			roots = append(roots, &out.Body.Slots[i].Alarms[j].RootAlarm)
		}
	}
	// A system's own alarm is rooted through its failing members (#3656), so
	// its root can name a component the reader may not open.
	for i := range out.Body.Alarms {
		roots = append(roots, &out.Body.Alarms[i].RootAlarm)
	}
	if err := a.scrubRootRefs(ctx, gw, roots); err != nil {
		return nil, err
	}
	if err := describeRoots(ctx, gw, roots[named:]); err != nil {
		return nil, err
	}
	if err := a.scrubServices(ctx, gw, out.Body.Alarms); err != nil {
		return nil, err
	}
	return out, nil
}

func toHealthSlotBody(r *storage.HealthSlot) healthSlotBody {
	body := healthSlotBody{
		Name:       r.Name,
		Label:      r.Label,
		Quorum:     r.Quorum,
		Satisfying: r.Satisfying,
		Healthy:    r.Healthy,
		Short:      r.Short,
		Spare:      r.Spare,
		Impaired:   r.Impaired,
		AssignedTo: nonNil(r.AssignedTo),
		Hidden:     r.Hidden,
		Unopened:   nameRefs(r.Unopened),
		Down:       nonNil(r.Down),
		Alarms:     toHealthAlarmBodies(r.Alarms),
		Choice:     r.Choice,
		Alternate:  r.Alternate,
		Active:     r.Active,
		Services:   make([]healthSlotServiceBody, len(r.Services)),
	}
	for i, s := range r.Services {
		body.Services[i] = healthSlotServiceBody{Component: s.Name, ComponentLabel: s.Label, ComponentID: s.ID, Health: s.Health, Presence: s.Presence}
	}
	return body
}

// toHealthAlarmBodies renders a health report's alarms, never nil.
func toHealthAlarmBodies(alarms []storage.Alarm) []healthAlarmBody {
	out := make([]healthAlarmBody, 0, len(alarms))
	for i := range alarms {
		a := &alarms[i]
		out = append(out, healthAlarmBody{
			ID:          a.ID,
			Component:   a.ComponentName,
			ComponentID: a.ComponentID,
			System:      a.SystemName,
			SystemID:    a.SystemID,
			Severity:    a.Severity,
			Message:     a.Message,
			Instance:    a.Instance(),
			RaisedAt:    a.RaisedAt,

			AcknowledgedAt: a.AcknowledgedAt,
			AcknowledgedBy: a.AcknowledgedBy,
			Acknowledged:   a.Acknowledged(),
			SnoozedUntil:   a.SnoozedUntil,
			SnoozedBy:      a.SnoozedBy,
			Caused:         a.Caused(),
			RootAlarm:      rootBodyOf(a),
		})
	}
	return out
}

// nonNil keeps a nil slice out of the JSON, so a client never has to tell an
// absent list from an empty one.
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// systemHealthListOutput is the BULK health read's body: one verdict per system the
// caller can see, keyed by uuid because that is what a list row holds and because
// a system name is scoped to its placement rather than unique fleet-wide.
//
// Deliberately not a list of health REPORTS. The report is the read a system's
// panel opens; this is the read a list paints a column from, and the whole point
// is that it carries the one fact the column renders and nothing else (#653).
type systemHealthListOutput struct {
	Body struct {
		Systems []systemHealthEntryBody `json:"systems" doc:"One entry per system in the caller's read scope, in no particular order."`
	}
}

type systemHealthEntryBody struct {
	System string `json:"system" doc:"The system's uuid"`
	Health string `json:"health" doc:"healthy, degraded, or outage: the last recorded health"`
}

// componentHealthsInput names the components to read the health of. A list shows a few
// that are in no system; one with more asks again for the rest.
type componentHealthsInput struct {
	Components []string `query:"component,explode" required:"true" minItems:"1" maxItems:"200" doc:"The uuid of a component to read the health of; repeat the parameter for several, 200 at most"`
}

type componentHealthListOutput struct {
	Body struct {
		Components []componentHealthEntryBody `json:"components" doc:"One entry for each component asked for that the caller may read, in no particular order. One they may not read, or that does not exist, is left out"`
	}
}

type componentHealthEntryBody struct {
	Component string `json:"component" doc:"The component's uuid"`
	Health    string `json:"health" doc:"healthy, degraded or outage: the component's own health. unknown when nothing has ever observed it"`
}

// registerHealthRoutes wires the system, location and component health reads.
func registerHealthRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-system-health",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/health",
		Summary:     "Read a system's health",
		Description: "The system's current health and why. The health is the last one recorded: the worst of the system's open alarms, and healthy when none affects health. Each is raised by a system event rule bound to the system, its standard or the platform; GET /system-event-rules lists the shipped ones, which pass the faults of its components and services up to it. Reason names the alarm holding the health and its slots. Alarms lists the system's own open alarms. Slots lists every slot it needs filled as information: its quorum (0 for an optional slot), who fills it, how many are working and healthy, who is down and why, and for a slot in a choice (#626) whether its alternate is the active one. Members lists every component and child system in the system, slotted or not, with its own health, its open alarms and the slot it fills; a component outside every slot counts too, since nothing covers for it, and a child system in no slot never affects the health. Cause and root_alarm say whether the trouble started outside the system. Ids, health and alarms cover only the components the caller's component:read admits (child systems: system:read). One the caller cannot open is named by name and label alone, in a slot's unopened_occupants, or in unopened_members for a member in no slot; a service in a slot is named in its services with no id. The health, the reason and each slot's counts are the system's own, the same for everyone who may read the system. Transitions are the recorded transitions inside since..until (default the last 30 days), one entry per change; since after until is a 400. Gated by system:read; an out-of-scope system is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemHealthInput) (*fleetHealthOutput, error) {
		rng, err := healthRange(in.Since, in.Until)
		if err != nil {
			return nil, err
		}
		rep, err := gw.SystemHealth(ctx, in.Name, rng, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		return a.healthOut(ctx, gw, rep)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-health",
		Method:      http.MethodGet,
		Path:        "/systems:health",
		Summary:     "Read every system's health",
		Description: "The current health for every system in the caller's read scope, in one call: the bulk counterpart of the per-system health read, carrying the one fact a list's health column renders and none of the explanation. A console painting a page of systems reads this once instead of resolving every slot, occupant, alarm and transition per row. A system that has never been recomputed reads healthy. Gated by system:read; an empty scope is an empty list, not a 403.",
	}, "system", "read"), func(ctx context.Context, _ *struct{}) (*systemHealthListOutput, error) {
		vs, err := gw.SystemHealths(ctx, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		out := &systemHealthListOutput{}
		out.Body.Systems = make([]systemHealthEntryBody, 0, len(vs))
		for _, v := range vs {
			out.Body.Systems = append(out.Body.Systems, systemHealthEntryBody{System: v.SystemID, Health: v.Verdict})
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-health",
		Method:      http.MethodGet,
		Path:        "/components:health",
		Summary:     "Read the health of several components",
		Description: "The current health of each component named, in one call. The fleet view says the health of a component in a system; this is the read for a list that shows components in none, such as a platform or a spare, and it answers only for the ones it is asked for. One outside the caller's read scope is left out, as one that does not exist is. A component nothing has ever observed reads unknown. Gated by component:read; an empty scope is an empty list, not a 403.",
	}, "component", "read"), func(ctx context.Context, in *componentHealthsInput) (*componentHealthListOutput, error) {
		for _, id := range in.Components {
			if _, err := uuid.Parse(id); err != nil {
				return nil, huma.Error422UnprocessableEntity("component takes a component's uuid, and " + strconv.Quote(id) + " is not one")
			}
		}
		hs, err := gw.ComponentHealths(ctx, in.Components, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		out := &componentHealthListOutput{}
		out.Body.Components = make([]componentHealthEntryBody, 0, len(hs))
		for _, h := range hs {
			out.Body.Components = append(out.Body.Components, componentHealthEntryBody{Component: h.ComponentID, Health: h.Verdict})
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-location-health",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/locations/{name}/health",
		Summary:     "Read a location's health",
		Description: "The location's current health, worst-wins over every system placed anywhere beneath it, with the systems beneath it the caller may read (system:read) and their health as the drill-down; a system the caller cannot open is never named, though its health still counts in the location's (the system health read names the slot, which occupant is down, and the alarm). Transitions are the recorded transitions inside since..until (default the last 30 days); since after until is a 400. Gated by location:read; an out-of-scope location is a non-disclosing 404.",
	}, "location", "read"), func(ctx context.Context, in *locationHealthInput) (*fleetHealthOutput, error) {
		rng, err := healthRange(in.Since, in.Until)
		if err != nil {
			return nil, err
		}
		rep, err := gw.LocationHealth(ctx, in.Name, rng, a.scopeFor(ctx, "location", "read"), a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapLocationErr(err)
		}
		return a.healthOut(ctx, gw, rep)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-health",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/health",
		Summary:     "Read a component's health",
		Description: "The component's own current health (healthy, degraded or outage from its active alarms; unknown for a device nothing has observed) beside the recorded transitions that got it there, in the shape the system health read returns: slots and systems are empty, transitions are one entry per change inside since..until (default the last 30 days), oldest first. since after until is a 400. Gated by component:read; an out-of-scope component is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentHealthInput) (*fleetHealthOutput, error) {
		rng, err := healthRange(in.Since, in.Until)
		if err != nil {
			return nil, err
		}
		rep, err := gw.ComponentHealthReport(ctx, in.Name, rng, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		return a.healthOut(ctx, gw, rep)
	})
}
