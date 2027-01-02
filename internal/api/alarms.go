package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The alarm surface: what is currently wrong with a component. Raising and
// clearing are the two writes that move health from the component end, and
// each recomputes the rollup in its own transaction, so the alarm and the
// verdict it caused are never separately visible. An alarm impairs its
// component wholesale (#626): it no longer names what it takes away, only how
// bad it is.
//
// Alarms hang off the component and ride its gating: component:read to see them,
// component:update to raise or clear one. Every route resolves the component
// first, and the write routes resolve it with BOTH sets (#736): outside the
// caller's component:read the component is a non-disclosing 404, and inside it
// but outside the write's own scope the refusal is a 403 that says so. The list
// route passes its read set for both halves, which is the same set twice and so
// the plain non-disclosing 404 it always was.
//
// Acknowledging is the exception, and deliberately so: it carries its OWN
// permission (alarm:acknowledge) and resolves its ACTION scope from that
// permission rather than from component:update, because recording that a human
// has seen an alarm is not editing the component. A role may hold one without
// the other, and binding the two would let a wide component read or a narrow
// component write decide who may acknowledge. The read half is still plain
// component:read and still grants nothing; it only decides which refusal a
// caller is owed, which is the distinction #728 could not make and filed.

type alarmBody struct {
	ID          string          `json:"id"`
	OwnerKind   string          `json:"owner_kind" enum:"component,system" doc:"What the alarm is on: a component, or a system for a system event rule's evaluation over its slots together (#3200)"`
	Component   string          `json:"component" doc:"The component the alarm is on, by name; empty for a system's alarm"`
	ComponentID string          `json:"component_id" doc:"The component's uuid, the stable form of component; empty for a system's alarm"`
	System      string          `json:"system,omitempty" doc:"The system a system's alarm is on, by name; absent for a component's alarm"`
	SystemID    string          `json:"system_id,omitempty" doc:"That system's uuid"`
	Slots       []alarmSlotBody `json:"slots,omitempty" doc:"The slots a system's alarm is about, each with the member it evaluated; a member outside the caller's component:read is left unnamed, its slot still named. Absent for a component's alarm"`
	// The rule that raised the alarm (#919), absent on a hand-raised one.
	RaisedByRule     string     `json:"raised_by_rule,omitempty" doc:"The rule that raised the alarm, by name: an event rule on a component's alarm, a system event rule on a system's; absent when an operator raised it"`
	RaisedByRuleID   string     `json:"raised_by_rule_id,omitempty" doc:"The raising rule's uuid"`
	RaisedByRuleKind string     `json:"raised_by_rule_kind,omitempty" enum:"component_event_rule,system_event_rule" doc:"The catalog the raising rule is in: component_event_rule (on a component's alarm) or system_event_rule (on a system's); absent when an operator raised it"`
	Severity         string     `json:"severity" doc:"The severity level the alarm was raised at, by name (see /severity-levels)"`
	Message          string     `json:"message"`
	DedupKey         string     `json:"dedup_key" doc:"What the alarm is about: one open alarm per (component, dedup_key)"`
	Instance         string     `json:"instance,omitempty" doc:"What a rule's alarm is about within its component: the instance of the sample its rule evaluated, such as the endpoint a reachability alarm names. Two alarms of one rule on one component differ only here. Absent for a hand-raised alarm and for a rule that evaluates one series per component"`
	RaisedAt         time.Time  `json:"raised_at"`
	ClearedAt        *time.Time `json:"cleared_at,omitempty" doc:"Null while the alarm is active"`
	Active           bool       `json:"active"`
	// The acknowledgement is orthogonal to cleared: an alarm can be acknowledged
	// and still raised, raised and unacknowledged, or cleared having never been
	// acknowledged.
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty" doc:"When a human first recorded seeing this alarm; null while nobody has. Independent of cleared_at"`
	AcknowledgedBy string     `json:"acknowledged_by,omitempty" doc:"Who acknowledged it, by name; empty while unacknowledged, or once that user has been purged (the audit log keeps the name)"`
	Acknowledged   bool       `json:"acknowledged" doc:"Whether anybody has recorded seeing this alarm; says nothing about whether it is still raised"`
	// The snooze belongs to the alarm's dedup key (#1318), so every alarm of
	// the same (component, dedup_key) reads the same pair.
	SnoozedUntil *time.Time `json:"snoozed_until,omitempty" doc:"Until when the alarm (by component and dedup_key) is snoozed: its notifications are written suppressed until then. Null while it is not snoozed. Independent of acknowledged and cleared_at"`
	SnoozedBy    string     `json:"snoozed_by,omitempty" doc:"Who snoozed the alarm, by name; empty while it is not snoozed, or once that user has been purged (the audit log keeps the name)"`
	// The hold on a rule's alarm whose instance is missing (#2888).
	InstanceMissingSince *time.Time `json:"instance_missing_since,omitempty" doc:"Since when the instance a rule's open alarm is about, a table row, has been missing from every complete read of its table: the alarm is held, never resolved by the absence, and clears when the instance ends (expired, ended by an operator, or its table or endpoint gone), with that reason on its timeline. Absent while the row is live, and on a cleared or hand-raised alarm"`
	// The fleet queue's context (#2333): present on GET /alarms only.
	Location     string                  `json:"location,omitempty" doc:"The name of the location the alarm's component sits in (its own, else that of the nearest component it is inside, else a system it is in); absent when the component is unplaced or the caller may not read that location (location:read), and on every read but the fleet queue"`
	LocationPath string                  `json:"location_path,omitempty" doc:"That location's dotted ancestor path, root first (for example boi.17c)"`
	Above        []fleetAboveBody        `json:"above,omitempty" doc:"Every location above the alarm, outermost first and the one its component (or its system) sits at last. One the caller may not read is its name and label alone, with no id, and location, location_path and location_id are then absent (ADR-3888). Absent when it is placed nowhere, and when its only location is that of a system the caller may not read; only on the fleet queue"`
	Systems      []string                `json:"systems,omitempty" doc:"The names of the systems the alarm's component is a member of; only on the fleet queue"`
	LocationID   string                  `json:"location_id,omitempty" doc:"That location's uuid, the stable form of location; only on the fleet queue"`
	SystemIDs    []string                `json:"system_ids,omitempty" doc:"Those systems' uuids, in the same order as systems; only on the fleet queue"`
	ManagedBy    []upstreamComponentBody `json:"managed_by,omitempty" doc:"The components that manage the alarm's owner and that values holding its rule firing came through (#3633), by current name: each reported a value the rule read. The last set the firing held, kept once the alarm clears. A component the caller may not read (component:read) is named by its name and label alone, as plain text with no id (ADR-3869). Absent for a hand-raised alarm, when the values were the owner's own, and when every such component schedules the owner (scheduled_by)"`
	ScheduledBy  []upstreamComponentBody `json:"scheduled_by,omitempty" doc:"The components that schedule the alarm's owner and that values holding its rule firing came through (#3633), named as managed_by names its components. A component is in one list or the other, by the relationship its values came through"`
	// Dependency correlation (#3100, ADR-2895).
	Caused     bool           `json:"caused,omitempty" doc:"Whether another alarm caused this one. A component's alarm is caused only where a correlation rule that is on links it to an alarm on something it depends on (cause names the two). A system's is caused by the alarms of its members, or by a rule that explains it. A caused alarm is grouped under root_alarm, and while it is one its notifications are written suppressed as caused by an upstream outage, except to a person who cannot open the root, who is told with the root's name (its clear follows whoever was told). False for a root"`
	PromotedAt *time.Time     `json:"promoted_at,omitempty" doc:"When this alarm stopped being a caused alarm and became a root of its own: its root cleared and it was still failing once its rule's fire sustain had run since. root_alarm still names the outage that once explained it. Absent otherwise"`
	RootAlarm  *alarmRootBody `json:"root_alarm,omitempty" doc:"The root alarm this one is (or, once promoted, was) caused by: the nearest alarm that caused it, a chain naming one root. When the root's component is outside the caller's component:read, it names that component by component and component_label alone, with no id, message or times (ADR-3869). Absent for a root"`
	// The direct cause, the rule that said so and the relationship (#4174).
	Related []relatedBody   `json:"related,omitempty" doc:"What a related_to correlation rule linked this alarm to, newest first, at most 50: other alarms and events, each with the rule that linked them. It is apart from the cause and changes nothing else. An end you may not open is its component's or system's name alone (hidden), after the ends you may, with no count of its events"`
	Cause   *alarmCauseBody `json:"cause,omitempty" doc:"What a component's alarm was put down to directly: the alarm that caused it, the correlation rule that linked the two and the relationship it went through. root_alarm names the start of the chain, which may be further up. Kept once the alarm stands on its own (promoted_at), as root_alarm is. Absent for an alarm nothing caused and for a system's own"`
}

// upstreamComponentBody is a component a value, event, log line or alarm came
// through (#3633, #3739): the one shape every read names it by.
type upstreamComponentBody struct {
	NameRef
	ID string `json:"id,omitempty" doc:"The managing component's uuid, the stable form of name, so a link survives a rename; left out when the caller may not read the managing component (component:read), who then sees its name and label alone, as plain text (ADR-3869)"`
}

// splitAlarmServices sorts the components named on an alarm into the list
// the relationship they relate by says (#3633): a component that schedules
// the owner is scheduled_by, and any other managed_by, the word a component
// relates by before schedules routed values.
func splitAlarmServices(svcs []storage.AlarmService) (managed, scheduled []upstreamComponentBody) {
	for _, o := range svcs {
		b := upstreamComponentBody{NameRef: NameRef{Name: o.Name, Label: o.Label}, ID: o.ID}
		if o.Through == relationship.TypeSchedules {
			scheduled = append(scheduled, b)
		} else {
			managed = append(managed, b)
		}
	}
	return managed, scheduled
}

// scrubUpstreams leaves the id off each component the caller may not read
// (component:read, in scope), keeping its name and label as plain text
// (ADR-3869), and fills a missing label, in one scope read for every
// reference given (#3739). A nil reference is skipped.
func (a *authenticator) scrubUpstreams(ctx context.Context, gw storage.Gateway, refs []*upstreamComponentBody) error {
	seen := map[string]bool{}
	var ids []string
	for _, r := range refs {
		if r != nil && r.ID != "" && !seen[r.ID] {
			seen[r.ID] = true
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	visible, err := gw.InScopeIDs(ctx, "component", ids, a.scopeFor(ctx, "component", "read"))
	if err != nil {
		return err
	}
	labels, err := gw.EntityLabels(ctx, ids)
	if err != nil {
		return err
	}
	for _, r := range refs {
		if r == nil {
			continue
		}
		if r.Label == "" {
			r.Label = labels[r.ID]
		}
		if !visible[r.ID] {
			*r = r.NameRef.upstream()
		}
	}
	return nil
}

// scrubServices leaves the id off each component named on an alarm that the
// caller may not read (component:read, in scope), keeping its name and label
// as plain text (ADR-3869): a reader of the alarm sees which component its
// values came through, and cannot open it from here. One scope read for the
// whole response.
func (a *authenticator) scrubServices(ctx context.Context, gw storage.Gateway, bodies []alarmBody) error {
	var refs []*upstreamComponentBody
	for i := range bodies {
		for _, list := range [][]upstreamComponentBody{bodies[i].ManagedBy, bodies[i].ScheduledBy} {
			for j := range list {
				refs = append(refs, &list[j])
			}
		}
	}
	return a.scrubUpstreams(ctx, gw, refs)
}

// alarmSlotBody is one slot a system alarm names (#3204).
type alarmSlotBody struct {
	Slot           string `json:"slot" doc:"The slot, by name; empty when the alarm names a member that fills no slot"`
	Component      string `json:"component,omitempty" doc:"The component in it the rule evaluated, by name; absent when the member is a child system or the caller may not read it. A service the caller may not read is still named, by component and component_label alone (ADR-3869)"`
	ComponentLabel string `json:"component_label,omitempty" doc:"That component's current label; absent when it has none"`
	ComponentID    string `json:"component_id,omitempty" doc:"That component's uuid; absent when the member is a child system, and for a service the caller may not read"`
	System         string `json:"system,omitempty" doc:"The child system in it the rule evaluated, for a slot that holds systems (#3657), by name; absent when the member is a component or the caller may not read it"`
	SystemLabel    string `json:"system_label,omitempty" doc:"That child system's current label; absent when it has none"`
	SystemID       string `json:"system_id,omitempty" doc:"That child system's uuid; absent when the member is a component"`
}

func toAlarmSlotBodies(slots []storage.AlarmSlot) []alarmSlotBody {
	if slots == nil {
		return nil
	}
	out := make([]alarmSlotBody, len(slots))
	for i, x := range slots {
		out[i] = alarmSlotBody{Slot: x.Slot, Component: x.ComponentName, ComponentLabel: x.ComponentLabel, ComponentID: x.ComponentID,
			System: x.ChildSystemName, SystemLabel: x.ChildLabel, SystemID: x.ChildSystemID}
	}
	return out
}

// alarmRootBody names an alarm's root (#3100): the alarm on the upstream whose
// outage explains it.
type alarmRootBody struct {
	ID             string     `json:"id,omitempty" doc:"The root alarm's id; absent when the caller may not read the root's component"`
	Component      string     `json:"component" doc:"The root alarm's component, by name; empty when the root is a system's own alarm (a system event rule's that explains this one, #3209)"`
	ComponentLabel string     `json:"component_label,omitempty" doc:"That component's current label; absent when it has none"`
	ComponentID    string     `json:"component_id,omitempty" doc:"That component's uuid; absent for a system's own alarm, and when the caller may not read the component (component:read), which is then named by component and component_label alone (ADR-3869)"`
	Message        string     `json:"message,omitempty" doc:"The root alarm's message; absent when the caller may not read the root's component"`
	RaisedAt       *time.Time `json:"raised_at,omitempty" doc:"When the root alarm was raised: the outage's start. Absent when the caller may not read the root's component (ADR-3869)"`
	ClearedAt      *time.Time `json:"cleared_at,omitempty" doc:"When the root alarm cleared; absent while it is open, and when the caller may not read the root's component (ADR-3869), so a root with neither time may be hidden, not open"`
}

// alarmCauseBody is an alarm's direct cause (#4174).
type alarmCauseBody struct {
	Component      string                 `json:"component" doc:"The component whose alarm caused this one, by name"`
	ComponentLabel string                 `json:"component_label,omitempty" doc:"That component's current label; absent when it has none"`
	ComponentID    string                 `json:"component_id,omitempty" doc:"That component's uuid; absent when the caller may not read it (component:read), who then sees its name and label alone (ADR-3869)"`
	AlarmID        string                 `json:"alarm_id,omitempty" doc:"The alarm that caused this one; absent when the caller may not read its component, and once that alarm is gone"`
	Rule           string                 `json:"rule,omitempty" doc:"The correlation rule that linked the two alarms, by name; absent once that rule is deleted"`
	RuleLabel      string                 `json:"rule_label,omitempty" doc:"That rule's label"`
	RuleID         string                 `json:"rule_id,omitempty" doc:"That rule's uuid"`
	Pair           *correlationPairBody   `json:"pair,omitempty" doc:"The entry of each side of the rule that matched: event is what this alarm is about, related_event what the rule looked for at the other end of the relationship"`
	Relationship   *alarmRelationshipBody `json:"relationship,omitempty" doc:"The relationship it went through, from this alarm's component to the one at its other end: the cause's own component, or one on the way to it that has no alarm. For a rule on side downstream, that is the component plugged into this alarm's port. Absent when the caller may not read that component (component:read)"`
}

// alarmRelationshipBody is a relationship from an alarm's component to the one
// at its other end, as a correlation rule reads it.
type alarmRelationshipBody struct {
	NameRef
	ID       string `json:"id" doc:"The uuid of the component at the other end"`
	Protocol string `json:"protocol" doc:"What the connection between them carries, a protocol of the connection catalog"`
	Port     string `json:"port,omitempty" doc:"The port the connection comes from, on the component depended on; absent when it is not known"`
}

func causeBodyOf(a *storage.Alarm) *alarmCauseBody {
	c := a.Cause
	if c == nil {
		return nil
	}
	b := &alarmCauseBody{Component: c.ComponentName, ComponentLabel: c.ComponentLabel, ComponentID: c.ComponentID, AlarmID: c.AlarmID,
		Rule: c.RuleName, RuleLabel: c.RuleLabel, RuleID: c.RuleID, Pair: toPairBody(c.EventKey, c.RelatedKey)}
	if c.ViaID != "" {
		b.Relationship = &alarmRelationshipBody{NameRef: NameRef{Name: c.ViaName, Label: c.ViaLabel}, ID: c.ViaID, Protocol: c.Protocol, Port: c.Port}
	}
	return b
}

// scrubCauses cuts each direct cause down to its component's name and label
// unless the caller may open that component (ADR-3869), and leaves out a
// relationship to a component they may not open: a list of relationships leaves
// that one out too (ADR-3633). The rule goes with the rest: it says what kind of
// alarm that component has. A rule that reads what other components show says
// something of those too, so it goes unless the caller may open every one it can
// have read (#4578).
func (a *authenticator) scrubCauses(ctx context.Context, gw storage.Gateway, bodies []alarmBody) error {
	var refs []relatedRef
	for i := range bodies {
		if c := bodies[i].Cause; c != nil {
			refs = append(refs, relatedRef{"component", &c.ComponentID})
			if c.Relationship != nil {
				refs = append(refs, relatedRef{"component", &c.Relationship.ID})
			}
		}
	}
	if len(refs) == 0 {
		return nil
	}
	reads, err := a.reasonReads(ctx, gw, bodies)
	if err != nil {
		return err
	}
	rel, err := a.relatedReadsFor(ctx, gw, refs)
	if err != nil {
		return err
	}
	for i := range bodies {
		c := bodies[i].Cause
		if c == nil {
			continue
		}
		if c.Relationship != nil && !rel.admits("component", &c.Relationship.ID) {
			c.Relationship = nil
		}
		if reads[bodies[i].ID] {
			c.Rule, c.RuleLabel, c.RuleID = "", "", ""
		}
		if !rel.admits("component", &c.ComponentID) {
			*c = alarmCauseBody{Component: c.Component, ComponentLabel: c.ComponentLabel, Relationship: c.Relationship}
		}
	}
	return nil
}

// reasonReads is which of bodies have a reason read from a component the caller
// may not open (storage.ReasonReads). A caller who may open every component is
// asked nothing of them.
func (a *authenticator) reasonReads(ctx context.Context, gw storage.Gateway, bodies []alarmBody) (map[string]bool, error) {
	read := a.scopeFor(ctx, "component", "read")
	if read.All {
		return nil, nil
	}
	var ids []string
	for _, b := range bodies {
		if b.Cause != nil && b.Cause.Rule != "" {
			ids = append(ids, b.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	reads, err := gw.ReasonReads(ctx, ids, read)
	if err != nil {
		return nil, huma.Error500InternalServerError("read related rows")
	}
	return reads, nil
}

func toAlarmBody(a *storage.Alarm) alarmBody {
	managed, scheduled := splitAlarmServices(a.Services)
	return alarmBody{
		ID:                   a.ID,
		OwnerKind:            ownerKindOr(a.OwnerKind),
		Component:            a.ComponentName,
		ComponentID:          a.ComponentID,
		System:               a.SystemName,
		SystemID:             a.SystemID,
		Slots:                toAlarmSlotBodies(a.Slots),
		RaisedByRule:         derefStr(a.RaisedByRule),
		RaisedByRuleID:       derefStr(a.RaisedByRuleID),
		RaisedByRuleKind:     a.RaisedByRuleKind,
		Severity:             a.Severity,
		Message:              a.Message,
		DedupKey:             a.DedupKey,
		Instance:             a.Instance(),
		RaisedAt:             a.RaisedAt,
		ClearedAt:            a.ClearedAt,
		Active:               a.Active(),
		AcknowledgedAt:       a.AcknowledgedAt,
		AcknowledgedBy:       a.AcknowledgedBy,
		Acknowledged:         a.Acknowledged(),
		SnoozedUntil:         a.SnoozedUntil,
		SnoozedBy:            a.SnoozedBy,
		InstanceMissingSince: a.InstanceMissingSince,
		Systems:              a.Systems,
		SystemIDs:            a.SystemIDs,
		Caused:               a.Caused(),
		PromotedAt:           a.PromotedAt,
		RootAlarm:            rootBodyOf(a),
		Cause:                causeBodyOf(a),
		ManagedBy:            managed,
		ScheduledBy:          scheduled,
	}
}

// ownerKindOr is an alarm's owner kind, a component's when unset.
func ownerKindOr(k string) string {
	if k == "" {
		return "component"
	}
	return k
}

func rootBodyOf(a *storage.Alarm) *alarmRootBody {
	// A system's alarm's root is its own system's (#3209): read with it, no
	// component to name.
	if a.RootAlarmID == "" || (a.RootComponentID == "" && a.OwnerKind != "system") {
		return nil
	}
	return &alarmRootBody{ID: a.RootAlarmID, Component: a.RootComponentName, ComponentLabel: a.RootComponentLabel, ComponentID: a.RootComponentID}
}

// scrubRoots names each alarm's root by its component's name and label alone
// unless the caller may open that component (ADR-3869): a reader of the alarm
// sees what caused it, and cannot open the root or read its alarm from here.
// It does the same for each service the alarm names that the caller may not
// read, and for its direct cause.
func (a *authenticator) scrubRoots(ctx context.Context, gw storage.Gateway, bodies []alarmBody) error {
	// Every alarm read comes through here, so what each is related to is read
	// here too, already cut to what the caller may open.
	if err := a.relateAlarms(ctx, gw, bodies); err != nil {
		return err
	}
	if err := a.scrubServices(ctx, gw, bodies); err != nil {
		return err
	}
	if err := a.scrubCauses(ctx, gw, bodies); err != nil {
		return err
	}
	roots := make([]**alarmRootBody, len(bodies))
	for i := range bodies {
		roots[i] = &bodies[i].RootAlarm
	}
	return a.scrubAndDescribeRoots(ctx, gw, roots)
}

// scrubAndDescribeRoots cuts each root the caller may not open down to its
// component's name and label, then reads what the others say.
func (a *authenticator) scrubAndDescribeRoots(ctx context.Context, gw storage.Gateway, roots []**alarmRootBody) error {
	if err := a.scrubRootRefs(ctx, gw, roots); err != nil {
		return err
	}
	return describeRoots(ctx, gw, roots)
}

// scrubRootRefs cuts each named root whose component the caller's
// component:read does not admit down to the component's name and label, in
// one batched scope check.
func (a *authenticator) scrubRootRefs(ctx context.Context, gw storage.Gateway, roots []**alarmRootBody) error {
	refs := make([]relatedRef, 0, len(roots))
	for _, r := range roots {
		if *r != nil && (*r).ComponentID != "" {
			refs = append(refs, relatedRef{"component", &(*r).ComponentID})
		}
	}
	if len(refs) == 0 {
		return nil
	}
	rel, err := a.relatedReadsFor(ctx, gw, refs)
	if err != nil {
		return err
	}
	for _, r := range roots {
		if *r != nil && (*r).ComponentID != "" && !rel.admits("component", &(*r).ComponentID) {
			*r = NameRef{Name: (*r).Component, Label: (*r).ComponentLabel}.root()
		}
	}
	return nil
}

// alarmOut is one alarm's response body, its root scrubbed (scrubRoots).
func (a *authenticator) alarmOut(ctx context.Context, gw storage.Gateway, al *storage.Alarm) (*alarmOutput, error) {
	b := []alarmBody{toAlarmBody(al)}
	if err := a.scrubRoots(ctx, gw, b); err != nil {
		return nil, err
	}
	return &alarmOutput{Body: b[0]}, nil
}

type snoozeAlarmInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	ID   string `path:"id" doc:"The alarm id: any alarm of the dedup key to snooze"`
	Body struct {
		Duration string `json:"duration" doc:"How long from now the alarm stays snoozed, from 1m to 7d: a duration such as 15m, 1h, 4h or 24h, or whole days such as 7d. Snoozing a snoozed alarm replaces its deadline, shorter or longer"`
	}
}

// parseSnoozeDuration reads a snooze's duration: a Go duration (15m, 1h,
// 24h) or whole days (7d), the unit an operator thinks in at the top of the
// bound. Anything else, or anything outside the bound, is the 422 naming it.
func parseSnoozeDuration(s string) (time.Duration, error) {
	var d time.Duration
	var err error
	if n, ok := strings.CutSuffix(s, "d"); ok && n != "" && strings.Trim(n, "0123456789") == "" && len(n) <= 3 {
		days := 0
		for _, c := range n {
			days = days*10 + int(c-'0')
		}
		d = time.Duration(days) * 24 * time.Hour
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil || d < storage.SnoozeMin || d > storage.SnoozeMax {
		return 0, storage.ErrSnoozeDuration
	}
	return d, nil
}

type listAlarmsInput struct {
	Name           string    `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	IncludeCleared bool      `query:"include_cleared" doc:"Include cleared alarms, so the list is the history rather than what is wrong now"`
	Unacknowledged bool      `query:"unacknowledged" doc:"Only the alarms nobody has looked at. On its own this is the queue an operator works (raised and unacknowledged); with include_cleared it also returns the alarms that came and went unattended"`
	Since          time.Time `query:"since" doc:"Only the alarms still raised at or after this RFC 3339 time: active, or cleared at or after it. With include_cleared, a timeline's read of what was raised during a range" example:"2026-11-23T00:00:00Z"`
	Until          time.Time `query:"until" doc:"Only the alarms raised at or before this RFC 3339 time; must not be earlier than since" example:"2026-11-23T12:00:00Z"`
}

// systemAlarmsInput is the system's alarms read, with the optional range a
// timeline reads it over (#2425).
type systemAlarmsInput struct {
	Name  string    `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Since time.Time `query:"since" doc:"Read the alarms raised during since..until instead of the default (active ones, and those cleared in the last 30 days): active, or cleared at or after since, and raised at or before until" example:"2026-11-23T00:00:00Z"`
	Until time.Time `query:"until" doc:"The range's end, with since; defaults to now and must not be earlier than since" example:"2026-11-23T12:00:00Z"`
}

// componentRangeLimit caps a component's ranged read at the system read's
// 500 (#2425): a flapping alarm over a long range could otherwise answer
// tens of thousands of rows. The unranged read stays uncapped, as it was.
func componentRangeLimit(since, until time.Time) int {
	if since.IsZero() && until.IsZero() {
		return 0
	}
	return systemAlarmLimit
}

// alarmRangeErr refuses an inverted range.
func alarmRangeErr(since, until time.Time) error {
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return huma.Error400BadRequest("since must not be after until")
	}
	return nil
}

type listAlarmsOutput struct {
	Body struct {
		Component string      `json:"component"`
		Alarms    []alarmBody `json:"alarms"`
		Health    string      `json:"health" doc:"The component's own health, the one its active alarms make (healthy, degraded, or outage), whatever the filter: a component's view reads it here rather than off the whole fleet view. unknown when nothing has ever observed the component (no alarm raised, no endpoint delivered): there is nothing to call healthy on"`
	}
}

type raiseAlarmInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	Body struct {
		Severity string `json:"severity" minLength:"1" doc:"How bad it is: a severity level by name (see /severity-levels); the level declares what the alarm does to the component (none, degraded or outage)"`
		Message  string `json:"message,omitempty" doc:"What is wrong, for the operator reading it later"`
		DedupKey string `json:"dedup_key,omitempty" doc:"What the alarm is about; defaults to the message. Raising an already-open (component, dedup_key) returns the existing open alarm instead of a duplicate. A key (or, without one, a message) beginning rule: is refused (422): that namespace is a rule's firing"`
	}
}

// systemAlarmInput and systemSnoozeAlarmInput are the inputs of a system's alarm
// verbs: the name is a system's, so its doc says system (#3398).
type systemAlarmInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	ID   string `path:"id" doc:"The alarm id"`
}

type systemSnoozeAlarmInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	ID   string `path:"id" doc:"The alarm id: any alarm of the dedup key to snooze"`
	Body struct {
		Duration string `json:"duration" doc:"How long from now the alarm stays snoozed, from 1m to 7d: a duration such as 15m, 1h, 4h or 24h, or whole days such as 7d. Snoozing a snoozed alarm replaces its deadline, shorter or longer"`
	}
}

type alarmOutput struct {
	Body alarmBody
}

type clearAlarmInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	ID   string `path:"id" doc:"The alarm id"`
}

// systemAlarmWindow and systemAlarmLimit bound the system's alarms read: the
// window is the system's Activity history (the health report's 30 days), and
// the cap keeps a flapping member from making the read fleet-sized.
const (
	systemAlarmWindow = 30 * 24 * time.Hour
	systemAlarmLimit  = 500
)

type systemAlarmsOutput struct {
	Body struct {
		System string      `json:"system"`
		Alarms []alarmBody `json:"alarms"`
	}
}

// The fleet's alarm list (#2025) caps at fleetAlarmDefault unless the caller
// asks for more, up to fleetAlarmMax.
const (
	fleetAlarmDefault = 200
	fleetAlarmMax     = 1000
)

type listFleetAlarmsInput struct {
	State          string    `query:"state" enum:"active,cleared,all" default:"active" doc:"Which alarms: active (still raised, the default), cleared (a cleared alarm is history, with when it cleared), or all"`
	Since          time.Time `query:"since" doc:"Only the alarms still raised at or after this RFC 3339 time: active, or cleared at or after it" example:"2026-11-23T00:00:00Z"`
	Until          time.Time `query:"until" doc:"Only the alarms raised at or before this RFC 3339 time; must not be earlier than since" example:"2026-11-23T12:00:00Z"`
	Unacknowledged bool      `query:"unacknowledged" doc:"Only the alarms nobody has looked at: the queue an operator, or an agent, works"`
	Limit          int       `query:"limit" minimum:"0" maximum:"1000" doc:"At most this many, the worst first; 0 or absent means 200"`
	Severity       []string  `query:"severity,explode" doc:"Only alarms at these severity levels, by name (see /severity-levels); repeat the parameter for several"`
	Location       string    `query:"location" doc:"Only alarms whose component sits in this location or any location below it, by name; a location the caller may not read (location:read) matches nothing, as one that does not exist does"`
	Acknowledged   string    `query:"acknowledged" enum:"true,false" doc:"true keeps the acknowledged alarms, false the unacknowledged ones; absent keeps both"`
	Snoozed        string    `query:"snoozed" enum:"true,false" doc:"true keeps the snoozed alarms, false the ones not snoozed; absent keeps both"`
	PageToken      string    `query:"page_token" doc:"The next_page_token of the previous page: resumes the same worst-first order after it, however many alarms there are"`
}

type listFleetAlarmsOutput struct {
	Body struct {
		Alarms        []alarmBody `json:"alarms"`
		NextPageToken string      `json:"next_page_token,omitempty" doc:"Pass as page_token for the next page; absent on the last page"`
	}
}

// optBool reads an optional true/false query value: nil when absent.
func optBool(v string) *bool {
	if v == "" {
		return nil
	}
	b := v == "true"
	return &b
}

// alarmsPlaced is every location above each alarm, by the uuid of the one it is
// at: whoever may read an alarm is told where it is, by name alone for a location
// they may not open (ADR-3888). One walk for the page.
func (a *authenticator) alarmsPlaced(ctx context.Context, gw storage.Gateway, alarms []storage.Alarm) (map[string][]fleetAboveBody, error) {
	var ids []string
	for i := range alarms {
		if at := alarms[i].LocationID; at != "" {
			ids = append(ids, at)
		}
	}
	return a.locationsAbove(ctx, gw, ids)
}

// placeAt says where the alarm is. The location's own name, path and id go only
// to a caller who may open it; above names it for everyone else.
func (b *alarmBody) placeAt(above []fleetAboveBody) {
	b.Above = above
	if !mayOpen(above) {
		return
	}
	names := make([]string, len(above))
	for i := range above {
		names[i] = above[i].Name
	}
	b.Location, b.LocationPath, b.LocationID = names[len(names)-1], strings.Join(names, "."), above[len(above)-1].ID
}

// registerAlarmRoutes wires the component alarm surface.
func registerAlarmRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID: "list-alarms",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/alarms",
		Summary:     "List the fleet's alarms",
		Description: "What is wrong now across every component the caller may read, and every system's own alarm (a system event rule's, naming its slots) in the caller's system:read, in one read: by default the active alarms (state=cleared is the history, each row carrying when it cleared, and state=all both; since and until keep the alarms whose raised-to-cleared interval overlaps that range, so one raised before it and still open in it is kept, and since after until is a 400), worst severity first and newest first within a severity, each naming its component. Each row names its component's location, every location above it (above) and the systems it belongs to: a system only where the caller may read it, and a location they may not read by its name and label alone. Narrow it with severity (repeatable), location (a subtree, by name), acknowledged and snoozed; pass unacknowledged for the queue nobody has looked at. limit is the page size (default 200, at most 1000) and next_page_token continues past it, so a queue of any size pages rather than truncating. It is the triage read: find what is red without walking every component. Gated by component:read or system:read, and each row by its own tier: a component's alarm is listed within the caller's component scope, a system's own alarm within their system scope, so an out-of-scope alarm is never named.",
	}, []string{"component", "read"}, []string{"system", "read"}), func(ctx context.Context, in *listFleetAlarmsInput) (*listFleetAlarmsOutput, error) {
		limit := in.Limit
		if limit <= 0 {
			limit = fleetAlarmDefault
		}
		if !in.Since.IsZero() && !in.Until.IsZero() && in.Since.After(in.Until) {
			return nil, huma.Error400BadRequest("since must not be after until")
		}
		alarms, next, err := gw.ListFleetAlarms(ctx, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read"), storage.AlarmFilter{
			State: in.State, Since: in.Since, Until: in.Until,
			Unacknowledged: in.Unacknowledged, Severities: in.Severity, Location: in.Location, LocationRead: a.scopeFor(ctx, "location", "read"),
			Acknowledged: optBool(in.Acknowledged), Snoozed: optBool(in.Snoozed), PageToken: in.PageToken,
		}, min(limit, fleetAlarmMax))
		if errors.Is(err, storage.ErrPageToken) {
			return nil, huma.Error422UnprocessableEntity("page_token is not one this server issued; start again without it")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("read fleet alarms")
		}
		out := &listFleetAlarmsOutput{}
		out.Body.NextPageToken = next
		placed, err := a.alarmsPlaced(ctx, gw, alarms)
		if err != nil {
			return nil, err
		}
		out.Body.Alarms = make([]alarmBody, 0, len(alarms))
		for i := range alarms {
			b := toAlarmBody(&alarms[i])
			b.placeAt(placed[alarms[i].LocationID])
			out.Body.Alarms = append(out.Body.Alarms, b)
		}
		if err := a.scrubRoots(ctx, gw, out.Body.Alarms); err != nil {
			return nil, err
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-alarms",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/alarms",
		Summary:     "List a system's members' alarms",
		Description: "Every member's alarms and the system's own (a system event rule's, naming its slots) in one read, newest first, each naming its component or its system: the active ones whatever their age, and those cleared in the last 30 days, capped at 500. With since (and optionally until) it is instead every alarm raised during that range, active or cleared, the same cap applying. It is what a system's Timeline reads to lay its alarms on the axis, one request however many members the system has. It names only the alarms on members the caller's component:read admits. since after until is a 400. Gated by system:read; an out-of-scope system is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemAlarmsInput) (*systemAlarmsOutput, error) {
		if err := alarmRangeErr(in.Since, in.Until); err != nil {
			return nil, err
		}
		sys, err := gw.GetSystem(ctx, in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		rng := storage.AlarmRange{Window: systemAlarmWindow}
		if !in.Since.IsZero() {
			rng = storage.AlarmRange{Since: in.Since, Until: in.Until}
		}
		alarms, err := gw.ListSystemAlarms(ctx, sys.ID, rng, systemAlarmLimit, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, huma.Error500InternalServerError("read system alarms")
		}
		out := &systemAlarmsOutput{}
		out.Body.System = sys.Name
		out.Body.Alarms = make([]alarmBody, 0, len(alarms))
		for i := range alarms {
			out.Body.Alarms = append(out.Body.Alarms, toAlarmBody(&alarms[i]))
		}
		if err := a.scrubRoots(ctx, gw, out.Body.Alarms); err != nil {
			return nil, err
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-alarms",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/alarms",
		Summary:     "List a component's alarms",
		Description: "What is currently wrong with this component, newest first, with the component's own health those alarms make. Pass include_cleared for the history rather than the active set, and since/until to keep only the alarms raised during a range (still raised at since or later, raised by until), newest first and capped at 500. since after until is a 400. Gated by component:read; an out-of-scope component is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *listAlarmsInput) (*listAlarmsOutput, error) {
		if err := alarmRangeErr(in.Since, in.Until); err != nil {
			return nil, err
		}
		compID, err := requireComponentInScope(ctx, a, gw, in.Name, "read")
		if err != nil {
			return nil, err
		}
		alarms, err := gw.ListAlarms(ctx, compID, storage.AlarmFilter{
			IncludeCleared: in.IncludeCleared,
			Unacknowledged: in.Unacknowledged,
			Since:          in.Since,
			Until:          in.Until,
			Limit:          componentRangeLimit(in.Since, in.Until),
		})
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		verdict, err := gw.ComponentHealth(ctx, compID)
		if err != nil {
			return nil, huma.Error500InternalServerError("read component health")
		}
		out := &listAlarmsOutput{}
		out.Body.Component = in.Name
		out.Body.Health = verdict
		out.Body.Alarms = make([]alarmBody, 0, len(alarms))
		for i := range alarms {
			out.Body.Alarms = append(out.Body.Alarms, toAlarmBody(&alarms[i]))
		}
		if err := a.scrubRoots(ctx, gw, out.Body.Alarms); err != nil {
			return nil, err
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "raise-component-alarm",
		Method:        http.MethodPost,
		Path:          "/components/{name}/alarms",
		DefaultStatus: http.StatusCreated,
		Summary:       "Raise an alarm on a component",
		Description:   "Raises an alarm on this component, then recomputes health in the same transaction: the component's own health moves, and if it is now outage (an alarm at a level that declares outage), any slot it occupies loses it as an occupant while the alarm is active, which can move its system and location health with it; an alarm at a degraded level degrades the component but leaves it occupying its slots, and one at a level declaring none leaves it healthy and still listed. Gated by component:update; read and update scopes drive the 404 versus 403 split.",
	}, "component", "update"), func(ctx context.Context, in *raiseAlarmInput) (*alarmOutput, error) {
		compID, err := requireComponentInScope(ctx, a, gw, in.Name, "update")
		if err != nil {
			return nil, err
		}
		alarm, err := gw.RaiseAlarm(ctx, actorID(ctx), compID, storage.AlarmSpec{
			Severity: in.Body.Severity,
			Message:  in.Body.Message,
			DedupKey: in.Body.DedupKey,
		})
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		return a.alarmOut(ctx, gw, alarm)
	})

	huma.Register(api, a.gated(removes(removalSoft, huma.Operation{
		OperationID:   "clear-component-alarm",
		Method:        http.MethodDelete,
		Path:          "/components/{name}/alarms/{id}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Clear an alarm",
		Description:   "Marks the alarm cleared and recomputes health in the same transaction, so the recovery is recorded as a transition at the moment it happened. The row is kept: what was wrong and when outlives the fix. Clearing an alarm that is already cleared or does not exist is a 404. Gated by component:update; read and update scopes drive the 404 versus 403 split.",
	}), "component", "update"), func(ctx context.Context, in *clearAlarmInput) (*struct{}, error) {
		compID, err := requireComponentInScope(ctx, a, gw, in.Name, "update")
		if err != nil {
			return nil, err
		}
		if err := gw.ClearAlarm(ctx, actorID(ctx), compID, in.ID); err != nil {
			return nil, mapAlarmErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "acknowledge-component-alarm",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/components/{name}/alarms/{id}:acknowledge",
		Summary:     "Acknowledge an alarm",
		Description: "Records that a human has seen this alarm, and changes nothing else. The alarm stays exactly as raised as it was: acknowledging is not fixing, so health is NOT recomputed and cleared_at is untouched. Acknowledging is orthogonal to clearing in both directions, so a cleared alarm can still be acknowledged by whoever reviews the history, and clearing never acknowledges on an operator's behalf. Acknowledging twice is idempotent: the first person and the first time stay, and the no-op writes no second audit row. Gated by alarm:acknowledge, whose scope is resolved on the component tier from that permission (not from component:update); a component outside the caller's component:read is a non-disclosing 404, and one it can read but not acknowledge on is a 403.",
	}, "alarm", "acknowledge"), func(ctx context.Context, in *clearAlarmInput) (*alarmOutput, error) {
		// The ACTION scope comes from alarm:acknowledge, so only the grants whose
		// role actually carries the acknowledgement contribute their scope: a wide
		// component read does not widen what may be acknowledged, and a user
		// that may acknowledge in one building cannot acknowledge in another one it
		// can merely see.
		//
		// The READ scope is the caller's own component:read, and it decides only
		// which refusal that user is owed (#736, #728): a component outside it
		// is still the non-disclosing 404, and a component inside it that the
		// acknowledgement does not reach is the truthful 403. It grants nothing.
		compID, err := gw.ResolveActionTarget(ctx, "component", in.Name,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "alarm", "acknowledge"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		alarm, err := gw.AcknowledgeAlarm(ctx, actorID(ctx), compID, in.ID)
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		return a.alarmOut(ctx, gw, alarm)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "acknowledge-system-alarm",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/systems/{name}/alarms/{id}:acknowledge",
		Summary:     "Acknowledge a system's alarm",
		Description: "Records that a human has seen a system's own alarm (a system event rule's), as acknowledging a component's alarm does: nothing else changes, health is not recomputed, and acknowledging twice keeps the first person and time. Gated by alarm:acknowledge, whose scope is resolved on the system tier from that permission; a system outside the caller's system:read is a non-disclosing 404, and one it can read but not acknowledge on is a 403.",
	}, "alarm", "acknowledge"), func(ctx context.Context, in *systemAlarmInput) (*alarmOutput, error) {
		sysID, err := gw.ResolveActionTarget(ctx, "system", in.Name,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "alarm", "acknowledge"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		alarm, err := gw.AcknowledgeSystemAlarm(ctx, actorID(ctx), sysID, in.ID)
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		return a.alarmOut(ctx, gw, alarm)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "snooze-system-alarm",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/systems/{name}/alarms/{id}:snooze",
		Summary:     "Snooze a system's alarm",
		Description: "Snoozes a system's own alarm (a system event rule's), by its system and dedup_key, for a duration from now (1m to 7d), exactly as snoozing a component's alarm does: its notifications are written suppressed until the snooze ends, and an alarm still raised when it ends is announced again. Gated by alarm:snooze, whose scope is resolved on the system tier from that permission; a system outside the caller's system:read is a non-disclosing 404, one it can read but not snooze on a 403.",
	}, "alarm", "snooze"), func(ctx context.Context, in *systemSnoozeAlarmInput) (*alarmOutput, error) {
		d, err := parseSnoozeDuration(in.Body.Duration)
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		sysID, err := gw.ResolveActionTarget(ctx, "system", in.Name, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "alarm", "snooze"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		alarm, err := gw.SnoozeSystemAlarm(ctx, actorID(ctx), sysID, in.ID, d)
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		return a.alarmOut(ctx, gw, alarm)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "unsnooze-system-alarm",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/systems/{name}/alarms/{id}:unsnooze",
		Summary:     "End a system alarm's snooze",
		Description: "Ends the snooze on a system's own alarm early; an alarm of that dedup key still raised is announced again as raised. A snooze already ended changes nothing. Gated by alarm:snooze on the system tier, as snoozing is.",
	}, "alarm", "snooze"), func(ctx context.Context, in *systemAlarmInput) (*alarmOutput, error) {
		sysID, err := gw.ResolveActionTarget(ctx, "system", in.Name, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "alarm", "snooze"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		alarm, err := gw.UnsnoozeSystemAlarm(ctx, actorID(ctx), sysID, in.ID)
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		return a.alarmOut(ctx, gw, alarm)
	})

	// Snooze (#1318, ADR-1318) is acknowledgement's shape exactly: its own
	// permission, alarm:snooze, whose scope resolves on the component tier
	// from that permission, with the caller's component:read deciding only
	// between the non-disclosing 404 and the truthful 403.
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "snooze-component-alarm",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/components/{name}/alarms/{id}:snooze",
		Summary:     "Snooze an alarm",
		Description: "Snoozes the alarm, by its component and dedup_key, for a duration from now (1m to 7d), so every notification any alarm of that dedup key would send, a raise or a clear, on any channel, is written suppressed with the reason instead, and a message already waiting to be retried is suppressed when its turn comes. Snoozing a snoozed alarm replaces the deadline. It changes nothing else: it does not acknowledge, does not recompute health, a snoozed alarm stays in the unacknowledged queue, and a clear does not end it. It notifies nothing itself. When the snooze ends, at its deadline or by :unsnooze, with an alarm of that dedup key still raised, that alarm is announced again as raised to whoever the action rules reach then. Audited on this alarm. Gated by alarm:snooze, whose scope is resolved on the component tier from that permission; a component outside the caller's component:read is a non-disclosing 404, and one it can read but not snooze on is a 403.",
	}, "alarm", "snooze"), func(ctx context.Context, in *snoozeAlarmInput) (*alarmOutput, error) {
		d, err := parseSnoozeDuration(in.Body.Duration)
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		compID, err := gw.ResolveActionTarget(ctx, "component", in.Name,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "alarm", "snooze"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		alarm, err := gw.SnoozeAlarm(ctx, actorID(ctx), compID, in.ID, d)
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		return a.alarmOut(ctx, gw, alarm)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "unsnooze-component-alarm",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/components/{name}/alarms/{id}:unsnooze",
		Summary:     "End an alarm's snooze",
		Description: "Ends the alarm's snooze early, exactly as its deadline passing would: if an alarm of that dedup key is still raised, it is announced again as raised to whoever the action rules reach now. Audited on this alarm, naming the caller. Unsnoozing an alarm that is not snoozed is a 200 that writes nothing. Gated by alarm:snooze, resolved as :snooze is.",
	}, "alarm", "snooze"), func(ctx context.Context, in *clearAlarmInput) (*alarmOutput, error) {
		compID, err := gw.ResolveActionTarget(ctx, "component", in.Name,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "alarm", "snooze"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		alarm, err := gw.UnsnoozeAlarm(ctx, actorID(ctx), compID, in.ID)
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		return a.alarmOut(ctx, gw, alarm)
	})
}

type alarmTimelineEntryBody struct {
	At       time.Time `json:"at" doc:"When it happened (a notification: when it was queued, the transition's own moment)"`
	Kind     string    `json:"kind" enum:"event,audit,notification" doc:"An event carrying the alarm (a rule's fire or clear event), an audit row about it, or a notification about it (#618)"`
	What     string    `json:"what" doc:"The event's type (e.g. rule-fired), the audit action (raise or clear when a person or a rule edit did it, acknowledge, snooze, unsnooze, hold when the instance a rule's alarm is about went missing, or resume when it returned; snooze-end and promote appear only on rows written before the platform's own acts stopped being audited), or a notification's status as it stands (queued, sent, failed, or suppressed when its alarm was snoozed or is caused by an upstream outage)"`
	Actor    string    `json:"actor,omitempty" doc:"Who acted, by name; absent when the platform acted for a rule"`
	Rule     string    `json:"rule,omitempty" doc:"The event rule the entry belongs to, by name: the rule that wrote the event, or the rule the platform acted for"`
	Instance string    `json:"instance,omitempty" doc:"The series instance (an endpoint) an event is about"`
	Message  string    `json:"message,omitempty" doc:"The event's message, the message the alarm was raised with, or a notification's rendered subject"`
	// A notification's own fields.
	Notification string `json:"notification,omitempty" doc:"A notification's uuid, what :retry names"`
	ActionRule   string `json:"action_rule,omitempty" doc:"The action rule that queued a notification, by name"`
	Transition   string `json:"transition,omitempty" doc:"The alarm transition a notification is about: raised or cleared"`
	Target       string `json:"target,omitempty" doc:"The target a notification goes to, by name"`
	Attempts     int    `json:"attempts,omitempty" doc:"A notification's attempts so far"`
	Error        string `json:"error,omitempty" doc:"Why a notification's last attempt failed, or why a suppressed one was held back"`
	Channel      string `json:"channel,omitempty" enum:"webhook,inbox,email," doc:"How a notification travels: webhook, a person's inbox, or email"`
	Recipient    string `json:"recipient,omitempty" doc:"The person a notification is addressed to, by username: shown to that person and to holders of user:read:admin"`
	Withheld     bool   `json:"recipient_withheld,omitempty" doc:"True when a notification is addressed to a person whose name the caller may not see"`
}

type alarmTimelineOutput struct {
	Body struct {
		Component string                   `json:"component"`
		AlarmID   string                   `json:"alarm_id"`
		Entries   []alarmTimelineEntryBody `json:"entries" doc:"Oldest first; at one instant an event comes before the audit row it caused"`
	}
}

// registerAlarmTimelineRoute wires an alarm's timeline (#950): its events
// and its audit rows merged by time. Gated alarm:read; the component is
// resolved in the caller's component read scope first, so a component it
// cannot read is the same non-disclosing 404 an unknown one is.
func registerAlarmTimelineRoute(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-alarm-timeline",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/alarms/{id}:timeline",
		Summary:     "Read an alarm's timeline",
		Description: "The alarm's history in one list, oldest first: the events that carry it (an event rule's fire event, which opened it, and its clear event, which resolved it) merged by time with its audit rows (what people did: a hand raise, each acknowledgement, a hand clear, each snooze and unsnooze, and a rule edit that opened or resolved it, naming the editor; plus a hold when the instance a rule's alarm is about went missing and a resume when it returned). A rule's own raise and clear, the end of a snooze and a promotion write no audit row: the events and the alarm row record them and the notifications its transitions queued, each at the moment it was queued with its status as it stands (#618). At one instant an event comes before the audit row it caused, and that before a notification. Gated by alarm:read; a component outside the caller's component read scope, and an alarm not on the component, are a non-disclosing 404.",
	}, "alarm", "read"), func(ctx context.Context, in *clearAlarmInput) (*alarmTimelineOutput, error) {
		compID, err := requireComponentInScope(ctx, a, gw, in.Name, "read")
		if err != nil {
			return nil, err
		}
		entries, err := gw.AlarmTimeline(ctx, compID, in.ID, recipientView(ctx, a))
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		out := &alarmTimelineOutput{}
		out.Body.Component = in.Name
		out.Body.AlarmID = in.ID
		out.Body.Entries = make([]alarmTimelineEntryBody, 0, len(entries))
		for _, e := range entries {
			b := alarmTimelineEntryBody{At: e.At, Kind: e.Kind, What: e.What,
				Actor: e.Actor, Rule: e.Rule, Instance: e.Instance, Message: e.Message}
			if e.Kind == "notification" {
				b.Rule = ""
				b.Notification, b.ActionRule, b.Transition, b.Target, b.Attempts, b.Error = e.NotificationID, e.Rule, e.Transition, e.Target, e.Attempts, e.Error
				b.Channel, b.Recipient, b.Withheld = e.Channel, e.Recipient, e.Personal && e.Recipient == ""
			}
			out.Body.Entries = append(out.Body.Entries, b)
		}
		return out, nil
	})
}

// mapAlarmErr translates the alarm sentinels into HTTP status. A bad severity is
// something the caller sent, so it is a 422.
func mapAlarmErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrAlarmNotFound):
		return huma.Error404NotFound("alarm not found")
	case errors.Is(err, storage.ErrAlarmInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: alarm is invalid: "))
	case errors.Is(err, storage.ErrSnoozeDuration):
		return huma.Error422UnprocessableEntity("duration must be from 1m to 7d (168h), for example 15m, 1h, 4h, 24h or 7d")
	case errors.Is(err, storage.ErrAlarmSeverity):
		return huma.Error422UnprocessableEntity("severity must name a severity level (see /severity-levels)")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	default:
		return huma.Error500InternalServerError("alarm operation failed")
	}
}
