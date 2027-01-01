package storage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The alarm write side. An alarm is component-local and impairs it wholesale
// (#626): a component's own verdict is the worst of its active alarms'
// severities, and the rollup notices when that verdict is no longer Healthy,
// which is the only way an alarm reaches a system now.
//
// Raising and clearing both recompute health in the SAME transaction. That is the
// slice's load-bearing rule: an alarm and the verdict it caused must never be
// separately visible, and a verdict computed later would stamp its transition at
// the time somebody looked rather than the time the fleet changed.

// AlarmService is one component named on an alarm because a value holding its
// rule's firing came through it (#3633), and how it relates to the alarm's
// owner: Through is the relationship type (manages, schedules).
type AlarmService struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Label   string `json:"label"`
	Through string `json:"relationship_type"`
}

// Alarm is one raised problem on a component. ClearedAt is nil while the alarm
// is active; clearing keeps the row, so the record of what was wrong and when
// survives the fix.
type Alarm struct {
	ID            string
	ComponentID   string
	ComponentName string
	Severity      string
	Message       string
	// DedupKey names WHAT this alarm is about (ADR-0075): the
	// one-open invariant is per (component, dedup_key), enforced by the partial
	// unique index while the row is open.
	DedupKey  string
	RaisedAt  time.Time
	ClearedAt *time.Time
	// AcknowledgedAt and AcknowledgedBy record that a HUMAN has seen this
	// alarm, and are ORTHOGONAL to ClearedAt (#728): raised state belongs to
	// the problem, acknowledgement to a person, so an alarm can be raised and
	// unacknowledged (the queue an operator works), raised and acknowledged
	// (somebody is on it), or cleared having never been acknowledged.
	// AcknowledgedBy is the acknowledger's IDENTIFIER, not their uuid and not a
	// label: a person's username, a machine user's name, or an outpost's name,
	// resolved by userIdent. It is what an operator surface renders
	// (ADR-0062), and it reads empty once that user is purged, while
	// audit_log keeps the identifier it denormalized.
	AcknowledgedAt *time.Time
	AcknowledgedBy string
	// RaisedByRuleID is the event rule that raised the alarm (#919), or the
	// standard rule that raised a system's (#3205); nil for a hand-raised
	// one or once its rule is deleted.
	RaisedByRuleID *string
	// RaisedByRule is that rule's name, carried beside its id.
	RaisedByRule *string
	// RaisedByRuleKind names the catalog that rule is in:
	// "component_event_rule" or "system_event_rule" (#3329), "" for a
	// hand-raised alarm, so a link to it opens the right one.
	RaisedByRuleKind string
	// SnoozedUntil and SnoozedBy are the snooze on the alarm's IDENTITY
	// (#1318, ADR-1318), not on this row: every alarm of the same
	// (component, dedup_key) reads the same pair while the snooze is in
	// force, and none once its deadline passes. SnoozedBy is the identifier
	// of who set it, resolved as AcknowledgedBy is.
	SnoozedUntil *time.Time
	SnoozedBy    string
	// InstanceMissingSince is the hold on a rule's alarm whose instance, a
	// table row, has gone missing (#2888, ADR-2877 point 5): since when, while
	// the alarm is open and no table of its component's endpoints sees the
	// row, nil otherwise. A held alarm is never resolved by the absence; it
	// clears when the instance ends, with that reason.
	InstanceMissingSince *time.Time
	// RootAlarmID names the root alarm this one is caused by (#3100,
	// ADR-2895): an upstream's outage explains it. "" for a root. The root's
	// component (its id, name and label) rides beside it, read through the
	// root. What the root itself says is a read of its own (RootAlarms), made
	// only for a root the reader may open (#3869).
	RootAlarmID        string
	RootComponentID    string
	RootComponentName  string
	RootComponentLabel string
	// Cause is the alarm's direct cause (#4174): nil for one nothing caused, and
	// for a system's.
	Cause *AlarmCause
	// Services names the components the values holding the alarm's rule
	// firing came through (#3633), by current name, sorted by name, each with
	// how it relates. It is the last set the firing held while the alarm was
	// open and stays on the row once it clears. Empty for a hand-raised alarm
	// and for one held by values a component reported itself.
	Services []AlarmService
	// PromotedAt is when a caused alarm became a root of its own (#3101): its
	// root cleared and it was still failing once its rule's fire sustain had
	// run since. RootAlarmID stays, as history. nil otherwise.
	PromotedAt *time.Time
	// LocationID and Systems are the fleet queue's context (#2333), read by
	// ListFleetAlarms alone and empty on every other read. LocationID is where the
	// alarm is: its component's location, or that of the nearest component above it
	// with one, else that of the first system it is in that is anywhere. Whoever may
	// read the alarm is told where it is, even at a location they may not open
	// (ADR-3888), so what names it to them goes through LocationPaths. Empty for one
	// placed nowhere the caller may be told of. Systems are the names of the systems
	// the component is a member of.
	LocationID string
	Systems    []string
	// SystemIDs are those systems' uuids, parallel to Systems, so a console link
	// addresses the one system rather than a name two locations may share.
	SystemIDs []string
	// OwnerKind is what the alarm is on (#3204, ADR-3200): "component", or
	// "system" for a standard rule's evaluation over a system's slots
	// together. A system alarm carries no ComponentID; SystemID and
	// SystemName name its system, and Slots the slots it is about.
	OwnerKind  string
	SystemID   string
	SystemName string
	// Slots are the slots a system alarm names, each with the member it
	// evaluated, and the members in no slot it names; a member outside the
	// reader's component read is left unnamed (its slot still is), except a
	// service, which is named without its id. Nil on a component's alarm.
	Slots []AlarmSlot
}

// AlarmSlot is one slot a system alarm is about, and the member in it the
// rule evaluated (#3204): ComponentID and ComponentName are empty when the
// reader may not read that member, or the member has since been deleted. A
// service such a reader may not read keeps its name and label and has no
// ComponentID (#3756, ADR-3869). A label is "" when the thing has none.
//
// A slot that holds systems names a child system instead (#3657):
// ChildSystemID and ChildSystemName, empty when the reader may not read the
// child. One row names at most one member. An empty Slot names a member that
// fills no slot (#3696).
type AlarmSlot struct {
	Slot            string
	ComponentID     string
	ComponentName   string
	ComponentLabel  string
	ChildSystemID   string
	ChildSystemName string
	ChildLabel      string
}

// member is the id of the member the slot row names, a component's or a
// child system's, "" for none.
func (s AlarmSlot) member() string {
	if s.ChildSystemID != "" {
		return s.ChildSystemID
	}
	return s.ComponentID
}

// alarmSlotArgs spreads slot rows over insertAlarmSlotsSQL's arrays.
func alarmSlotArgs(alarmID string, slots []AlarmSlot) (a, s, c []string, k []bool) {
	for _, sl := range slots {
		a, s, c, k = append(a, alarmID), append(s, sl.Slot), append(c, sl.member()), append(k, sl.ChildSystemID != "")
	}
	return a, s, c, k
}

// insertAlarmSlotsSQL writes alarm_slot rows from four arrays bound at $1:
// the alarm, the slot, the member ("" for none) and whether the member is a
// child system. A member read back from a firing's identity (slot=id) comes
// without its kind, so an id that is a system's is taken as a child's.
const insertAlarmSlotsSQL = `insert into alarm_slot (alarm_id, slot_name, component_id, child_system_id)
	select t.a::uuid, t.s, case when not x.child then m.id end, case when x.child then m.id end
	from unnest($1::text[], $2::text[], $3::text[], $4::bool[]) as t(a, s, c, k)
	cross join lateral (select nullif(t.c, '')::uuid as id) m
	cross join lateral (select t.k or exists (select 1 from system sy where sy.id = m.id) as child) x`

// AlarmCause is what an alarm was put down to: the alarm that directly caused
// it and the component that one is on, the correlation rule that linked the two,
// and the relationship it went through, the alarm's own component's to Via, by
// what it carries and the port of Via it comes from. Via is the cause's
// component, or one on the way to it. An alarm or a rule that is gone since is
// "". The caller scrubs what its reader may not open.
type AlarmCause struct {
	AlarmID        string `json:"alarm_id"`
	ComponentID    string `json:"component_id"`
	ComponentName  string `json:"component"`
	ComponentLabel string `json:"component_label"`
	RuleID         string `json:"rule_id"`
	RuleName       string `json:"rule"`
	RuleLabel      string `json:"rule_label"`
	ViaID          string `json:"via_id"`
	ViaName        string `json:"via"`
	ViaLabel       string `json:"via_label"`
	Protocol       string `json:"protocol"`
	Port           string `json:"port"`
	// EventKey and RelatedKey are the pair the rule linked by: what this alarm's
	// event rule read, and what the rule looked for at the other end of the
	// relationship. Both are "" for an alarm linked before they were kept whose
	// rule is gone.
	EventKey   string `json:"event_key"`
	RelatedKey string `json:"related_key"`
}

// Active reports whether the alarm is still raised.
func (a Alarm) Active() bool { return a.ClearedAt == nil }

// Acknowledged reports whether somebody has recorded that they have seen this
// alarm. It says nothing about whether the alarm is still raised.
func (a Alarm) Acknowledged() bool { return a.AcknowledgedAt != nil }

// Caused reports whether an upstream's outage explains the alarm: it
// names a root alarm (#3100).
func (a Alarm) Caused() bool { return a.RootAlarmID != "" && a.PromotedAt == nil }

// Snoozed reports whether the alarm is snoozed.
func (a Alarm) Snoozed() bool { return a.SnoozedUntil != nil }

// Instance is what a rule's alarm is about within its component: the instance
// of the sample its rule judged, read from the rule key (ruleDedupKey), such as
// the endpoint a reachability-lost alarm names. Two alarms of one rule on one
// component differ only here, so a surface that lists both names it. Empty for
// a hand-raised alarm (its key may not sit in the rule namespace) and for a
// rule that judges one series per component.
func (a Alarm) Instance() string {
	if !strings.HasPrefix(a.DedupKey, "rule:") {
		return ""
	}
	return ruleKeyInstance(a.DedupKey)
}

// AlarmFilter narrows a component's alarm list. The zero value is what is wrong
// now: active alarms, acknowledged or not.
type AlarmFilter struct {
	// IncludeCleared widens the list from the active set to the whole history.
	IncludeCleared bool
	// Unacknowledged keeps only the alarms nobody has looked at. With the zero
	// IncludeCleared this is exactly "raised and unacknowledged", the queue an
	// operator actually works; with IncludeCleared it also returns the alarms
	// that came and went unattended.
	Unacknowledged bool
	// Since and Until bound the overlap of an alarm's raised-to-cleared interval
	// with a range (#2425, #2426): kept when raised at or before Until and still
	// active or cleared at or after Since, so an alarm raised before the range
	// and open in it is kept. A zero value is no bound on that side.
	Since time.Time
	Until time.Time
	// Limit caps the list, newest first; zero is no cap.
	Limit int

	// The fleet queue's filters (#2333), read by ListFleetAlarms alone.
	// Severities keeps the named levels; Location keeps the alarms whose
	// component sits in the named location or any below it; Acknowledged and
	// Snoozed keep one side of the fact (nil keeps both). PageToken resumes
	// after the page that returned it.
	// State picks the fleet list's set: the active alarms (the default), the
	// cleared ones, or all of them (#2426).
	State      string
	Severities []string
	Location   string
	// LocationRead is the caller's location:read set, required with Location:
	// the name resolves only among the locations it admits (#3040), so naming
	// one the caller cannot read matches nothing, as a missing name does,
	// rather than telling it which readable components sit beneath it.
	LocationRead scope.Set
	Acknowledged *bool
	Snoozed      *bool
	PageToken    string
}

// The fleet list's states (#2426). The empty state is AlarmStateActive.
const (
	AlarmStateActive  = "active"
	AlarmStateCleared = "cleared"
	AlarmStateAll     = "all"
)

// ErrPageToken is a page_token this server did not issue, or one cut off: the
// caller's fault (a 422), never a silently restarted list.
var ErrPageToken = errors.New("storage: invalid page token")

// AlarmSpec is the raise input: a severity, an operator's note on what is
// wrong, and the dedup key that names what it is about.
type AlarmSpec struct {
	Severity string
	Message  string
	// DedupKey names what the alarm is about (required): a re-raise of the same key
	// on the same component returns the existing open alarm, never a duplicate.
	DedupKey string
}

// Alarm sentinels. A bad severity is a request fault (422), not a server error:
// it is something the caller sent.
var (
	ErrAlarmNotFound = errors.New("storage: alarm not found or already cleared")
	ErrAlarmSeverity = errors.New("storage: unknown alarm severity")
	// ErrAlarmInvalid is a hand raise the platform refuses (a dedup key in the
	// rule namespace): a 422.
	ErrAlarmInvalid = errors.New("storage: alarm is invalid")
)

// alarmCols is the read shape. acknowledged_by surfaces the acting user's
// IDENTIFIER rather than its uuid, so every alarm read hands the API something
// an operator recognises (ADR-0062); it reads empty once that user is
// purged, which is honest, and audit_log still names them.
//
// The identifier sources are projected as their own columns and folded in Go
// (userIdent), which is where that policy lives since #564 dropped the
// stored function. A projection rather than a join, because one of the four
// statements reading this shape is an UPDATE ... RETURNING: RETURNING cannot
// left-join, and giving the UPDATE a FROM clause would change which rows it
// updates.
//
// The component's name comes the same way, as a scalar subquery rather than a
// join, so every read path carries the component's uuid AND its name (#557: the
// winning raise used to echo the caller's ref while the others scanned a uuid).
// The hold on a rule's alarm whose instance is missing (#2888) is read the same
// way, derived from the instance's rows rather than stored, so it lifts the
// moment the row returns.
var alarmCols = `a.id, coalesce(a.component_id::text, ''), coalesce((select c.name from component c where c.id = a.component_id), ''),
	a.severity, a.message, a.dedup_key, a.raised_at, a.cleared_at, coalesce(a.raised_by_rule_id, a.system_event_rule_id)::text,
	coalesce((select r.name from component_event_rule r where r.id = a.raised_by_rule_id), (select r.name from system_event_rule r where r.id = a.system_event_rule_id)),
	a.acknowledged_at, ` + userIdentCols("a.acknowledged_by") + `,
	` + snoozeOf("snoozed_until") + `, ` + userIdentCols(snoozeOf("snoozed_by")) + `,
	` + alarmHeldSinceSQL() + `,
	coalesce(a.root_alarm_id::text, ''), ` + rootCol("r.component_id::text") + `,
	` + rootCol("(select c.name from component c where c.id = r.component_id)") + `,
	` + rootCol("(select coalesce(c.label, '') from component c where c.id = r.component_id)") + `,
	a.promoted_at, a.owner_kind, coalesce(a.system_id::text, ''), coalesce((select s.name from system s where s.id = a.system_id), ''),
	case when a.system_event_rule_id is not null then 'system_event_rule' when a.raised_by_rule_id is not null then 'component_event_rule' else '' end,
	` + alarmServicesSQL + `, ` + alarmCauseSQL

// alarmCauseSQL reads an alarm's direct cause (AlarmCause) as one json object,
// null for an alarm nothing caused, the common case, which reads nothing more.
const alarmCauseSQL = `case when a.cause_component_id is not null then (select jsonb_build_object(
		'alarm_id', coalesce(ca.id::text, ''), 'component_id', coalesce(cc.id::text, ''), 'component', coalesce(cc.name, ''), 'component_label', coalesce(cc.label, ''),
		'rule_id', coalesce(cr.id::text, ''), 'rule', coalesce(cr.name, ''), 'rule_label', coalesce(cr.label, ''),
		'via_id', coalesce(v.id::text, ''), 'via', coalesce(v.name, ''), 'via_label', coalesce(v.label, ''),
		'protocol', coalesce(a.cause_protocol, ''), 'port', coalesce(a.cause_port, ''),
		'event_key', coalesce(a.cause_event_key, ''), 'related_key', coalesce(a.cause_related_key, ''))
	from (select) one left join alarm ca on ca.id = a.cause_alarm_id left join component cc on cc.id = ca.component_id
	left join correlation_rule cr on cr.id = a.correlation_rule_id left join component v on v.id = a.cause_component_id) end`

// alarmServicesSQL reads the components named on the alarm (#3633) as a json
// list of {id, name, label, relationship_type}, by their current names. An
// alarm that names none, the common case, reads no component. A scalar
// subquery, so it rides the UPDATE ... RETURNING reads; an id whose component
// is gone has no row to read, so it drops out of the list and never breaks a
// read. How each relates is read from its relationships, as a value's origin
// is (originLookup): its row to the alarm's owner, a live one first, else the
// rows it has anywhere (a system's alarm held by a member's value), read by
// upstreamTypeSQL's probes and not a sort of every row it has; manages wins a
// tie.
var alarmServicesSQL = `case when a.upstream_component_ids = '{}' then '[]'::jsonb else coalesce((select jsonb_agg(jsonb_build_object('id', c.id, 'name', c.name, 'label', coalesce(c.label, ''),
		'relationship_type', coalesce(own.t, ` + upstreamTypeSQL("c.id") + `, '')) order by c.name)
	from component c
	left join lateral (select r.relationship_type as t from ` + recordRows + ` r where r.upstream_component_id = c.id
		and (r.downstream_component_id = a.component_id or r.downstream_system_id = a.system_id)
		order by r.ended_at is null desc, r.relationship_type limit 1) own on true
	where c.id = any(a.upstream_component_ids)), '[]'::jsonb) end`

// rootCol reads one text column of the alarm's root (#3100) as a scalar
// subquery, ” with no root, so it rides UPDATE ... RETURNING as the snooze
// does.
func rootCol(col string) string {
	return "coalesce((select " + col + " from alarm r where r.id = a.root_alarm_id), '')"
}

// snoozeOf reads one column of the snooze in force on the alarm's dedup key
// (#1318): a scalar subquery on the primary key, so it rides the UPDATE ...
// RETURNING reads as the acknowledger's projection does. A snooze past its
// deadline that the sweep has not yet ended reads as no snooze: the row is
// only waiting to be swept.
func snoozeOf(col string) string {
	return "(select s." + col + " from alarm_snooze s where (s.component_id = a.component_id or s.system_id = a.system_id) and s.dedup_key = a.dedup_key and s.snoozed_until > now())"
}

func scanAlarm(row pgx.Row) (*Alarm, error) { return scanAlarmWith(row) }

// RootAlarm is what an alarm that caused others says of itself.
type RootAlarm struct {
	Message   string
	RaisedAt  time.Time
	ClearedAt *time.Time
}

// RootAlarms reads the message and times of each alarm among ids, by id. It
// does no scope check: the caller passes only the roots its reader may open.
func (p *PG) RootAlarms(ctx context.Context, ids []string) (map[string]RootAlarm, error) {
	out := make(map[string]RootAlarm, len(ids))
	valid := uuidRoots(ids)
	if len(valid) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `select id::text, message, raised_at, cleared_at from alarm where id = any($1::uuid[])`, valid)
	if err != nil {
		return nil, fmt.Errorf("storage: root alarms: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var a RootAlarm
		if err := rows.Scan(&id, &a.Message, &a.RaisedAt, &a.ClearedAt); err != nil {
			return nil, fmt.Errorf("storage: scan a root alarm: %w", err)
		}
		out[id] = a
	}
	return out, rows.Err()
}

// scanAlarmWith scans the alarmCols projection plus extra trailing columns a
// read appended to it.
func scanAlarmWith(row pgx.Row, extra ...any) (*Alarm, error) {
	var a Alarm
	var ackUsername, ackServiceName, ackOutpostName *string
	var snzUsername, snzServiceName, snzOutpostName *string
	var managedBy, cause []byte
	dest := append([]any{&a.ID, &a.ComponentID, &a.ComponentName, &a.Severity, &a.Message,
		&a.DedupKey, &a.RaisedAt, &a.ClearedAt, &a.RaisedByRuleID, &a.RaisedByRule, &a.AcknowledgedAt, &ackUsername, &ackServiceName, &ackOutpostName,
		&a.SnoozedUntil, &snzUsername, &snzServiceName, &snzOutpostName, &a.InstanceMissingSince,
		&a.RootAlarmID, &a.RootComponentID, &a.RootComponentName, &a.RootComponentLabel, &a.PromotedAt,
		&a.OwnerKind, &a.SystemID, &a.SystemName, &a.RaisedByRuleKind, &managedBy, &cause}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	if len(managedBy) > 0 {
		if err := json.Unmarshal(managedBy, &a.Services); err != nil {
			return nil, fmt.Errorf("storage: read the services on an alarm: %w", err)
		}
	}
	if len(cause) > 0 {
		if err := json.Unmarshal(cause, &a.Cause); err != nil {
			return nil, fmt.Errorf("storage: read the cause of an alarm: %w", err)
		}
	}
	a.AcknowledgedBy = userIdent(ackUsername, ackServiceName, ackOutpostName)
	a.SnoozedBy = userIdent(snzUsername, snzServiceName, snzOutpostName)
	return &a, nil
}

// RaiseAlarm raises an alarm on a component, then recomputes the health
// chain in the same transaction. An unknown component is ErrComponentNotFound.
func (p *PG) RaiseAlarm(ctx context.Context, actorID, componentName string, spec AlarmSpec) (*Alarm, error) {
	// The rule: prefix is the rule key namespace (ruleDedupKey): a hand raise
	// keyed in it would stand in for a rule's alarm, or be cleared as one.
	// The key defaults to the message, so a message is judged the same way.
	key := spec.DedupKey
	if key == "" {
		key = spec.Message
	}
	if strings.HasPrefix(key, "rule:") {
		return nil, fmt.Errorf("%w: a hand-raised alarm's dedup_key (its message when none is given) may not begin rule:, which names a rule's alarm", ErrAlarmInvalid)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin raise alarm: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// The component is resolved once, before the insert, so a typo reads as a
	// missing component rather than an opaque foreign-key fault, and its id is
	// bound directly everywhere below rather than re-resolved by name: under
	// scoped name uniqueness (#627) a second name-lookup could land on a
	// different row sharing the same name, or fail outright with SQLSTATE
	// 21000 ("more than one row returned by a subquery used as an
	// expression").
	component, err := scopedByName(ctx, tx, componentConfig, componentName)
	if err != nil {
		return nil, err
	}

	message := spec.Message
	if message == "" {
		message = spec.DedupKey
	}
	a, _, err := p.raiseAlarmTx(ctx, tx, actorID, component, spec, nil, handOpening(ctx, tx, actorID, component.ID, message))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit raise alarm: %w", err)
	}
	return a, nil
}

// raiseAlarmTx is RaiseAlarm's body inside a transaction the caller owns: the
// hand raise and the rule evaluator (#919) raise through the same guarded
// conditional insert, audit row and health recompute. ruleID names the rule
// that raised it, nil for a hand raise, and opening the event that opens it
// (#4196), written after the alarm and before its cause is chosen. A raise that
// lands on an open alarm of the same dedup key returns that alarm and false, and
// writes nothing.
func (p *PG) raiseAlarmTx(ctx context.Context, tx pgx.Tx, actorID string, component *Component, spec AlarmSpec, ruleID *string, opening alarmOpening) (*Alarm, bool, error) {
	if spec.DedupKey == "" {
		// The message is the dedup key when the raiser supplies no
		// explicit key (ADR-0075): the same message re-raised is the
		// same alarm. A raise with neither key nor message has no known
		// identity, and the insert below mints a unique placeholder so it
		// dedups with nothing, exactly the pre-key behavior.
		spec.DedupKey = spec.Message
	}
	// The guarded conditional insert (ADR-0075): the partial unique index
	// carries the one-open-per-dedup-key invariant, and a losing raise reads
	// the existing open alarm back instead of minting a duplicate. The
	// no-op path writes no audit row and recomputes nothing: nothing changed.
	//
	// Every read path, this one included, carries the component's uuid and
	// its name (#557).
	a := Alarm{ComponentID: component.ID, ComponentName: component.Name, Severity: spec.Severity,
		Message: spec.Message, DedupKey: spec.DedupKey, RaisedByRuleID: ruleID}
	var eventID int64
	err := tx.QueryRow(ctx, `
		insert into alarm (component_id, severity, message, dedup_key, raised_by_rule_id, opening_event_id, event_at, correlation_version)
		values ($1::uuid, $2, $3, coalesce(nullif($4, ''), gen_random_uuid()::text), $5::uuid, coalesce(nullif($6::bigint, 0), `+nextEventIDSQL+`), $7, $8)
		on conflict (component_id, dedup_key) where cleared_at is null do nothing
		returning id, raised_at, dedup_key, opening_event_id`,
		component.ID, spec.Severity, spec.Message, spec.DedupKey, ruleID, opening.eventID, opening.at, p.rulesVersion()).Scan(&a.ID, &a.RaisedAt, &a.DedupKey, &eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		// The severity names a level in the catalog (#917). A raise that
		// lands on an open alarm's dedup key inserts nothing, so the foreign
		// key never checks it: check here, on this path only, so the winning
		// raise costs no extra statement.
		var known bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from severity_level where name = $1)`, spec.Severity).Scan(&known); err != nil {
			return nil, false, fmt.Errorf("storage: check alarm severity: %w", err)
		}
		if !known {
			return nil, false, ErrAlarmSeverity
		}
		existing, gerr := scanAlarm(tx.QueryRow(ctx, `
			select `+alarmCols+`
			from alarm a
			where a.component_id = $1::uuid
			  and a.dedup_key = $2 and a.cleared_at is null`, component.ID, spec.DedupKey))
		if gerr != nil {
			return nil, false, fmt.Errorf("storage: read existing open alarm on %q: %w", component.Name, gerr)
		}
		return existing, false, nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "alarm_severity_fkey" {
		return nil, false, ErrAlarmSeverity
	}
	if err != nil {
		return nil, false, fmt.Errorf("storage: insert alarm on %q: %w", component.Name, err)
	}
	if opening.write != nil {
		if err := opening.write(a.ID, eventID); err != nil {
			return nil, false, err
		}
	}

	// Correlation (#3100): an upstream's outage explains the new alarm, and
	// an alarm that can explain others may explain the open alarms below
	// it, both decided by the one chooser as a round of one (rootRoundTx).
	// Both before the health recompute and the notifications, which read
	// the root. The components whose alarms it adopted are marked, not
	// recomputed here: their health locks would be waited on while their
	// alarm rows are held (#3102). The sweep recomputes them.
	roots, err := p.rootRoundTx(ctx, tx, []string{a.ID}, true)
	if err != nil {
		return nil, false, err
	}
	a.RootAlarmID = roots[a.ID]
	if err := writeAlarmAudit(ctx, tx, actorID, "create", a.ID, nil, a); err != nil {
		return nil, false, err
	}
	// The component is in hand: its chain without a second lookup.
	if err := p.recomputeChain(ctx, tx, []ownerRef{{ID: component.ID, Name: component.Name}}, nil, nil); err != nil {
		return nil, false, err
	}
	// The raise's notifications, in its transaction (#618): a hand raise
	// and a rule's raise both pass here, and a re-raise that landed on an
	// open alarm returned above, so each opened alarm notifies once.
	if err := p.queueNotificationsTx(ctx, tx, component.ID, a.ID, TransitionRaised); err != nil {
		return nil, false, err
	}
	return &a, true, nil
}

// ClearAlarm marks an active alarm cleared and recomputes health in the same
// transaction. Clearing an alarm that is already cleared, belongs to another
// component, or does not exist is ErrAlarmNotFound: clearing twice is an explicit
// miss, not a silent success.
func (p *PG) ClearAlarm(ctx context.Context, actorID, componentName, alarmID string) error {
	// A malformed id is a miss rather than a server error: the address simply does
	// not name an alarm, and letting it reach Postgres would be a 500 for a typo.
	if _, err := uuid.Parse(alarmID); err != nil {
		return ErrAlarmNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin clear alarm: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Resolved once, id bound below instead of re-derived by name (see
	// RaiseAlarm). Unlike RaiseAlarm this function never checked component
	// existence explicitly before: an unknown name's subquery used to resolve
	// to no id, which then matched no alarm row, reading as ErrAlarmNotFound.
	// ErrComponentNotFound folds into that same sentinel here to preserve
	// that exact prior behavior; ErrAmbiguousName, which could not have
	// occurred before scoped uniqueness exists, is left to propagate.
	component, err := scopedByName(ctx, tx, componentConfig, componentName)
	if errors.Is(err, ErrComponentNotFound) {
		return ErrAlarmNotFound
	} else if err != nil {
		return err
	}

	var cleared time.Time
	var dedupKey, root, message string
	var ruleID *string
	var opened bool
	if err := tx.QueryRow(ctx, `
		update alarm set cleared_at = now(), updated_at = now()
		where id = $1 and component_id = $2::uuid and cleared_at is null
		returning cleared_at, dedup_key, `+causedRootSQL+`, coalesce(nullif(message, ''), dedup_key), raised_by_rule_id::text, opening_event_id is not null`,
		alarmID, component.ID).Scan(&cleared, &dedupKey, &root, &message, &ruleID, &opened); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAlarmNotFound
		}
		return fmt.Errorf("storage: clear alarm %s: %w", alarmID, err)
	}
	// The clear of an alarm a person raised writes its closing event (#4196). A
	// rule's alarm has the rule's own, and one raised before alarms had events
	// has no start to close.
	if opened && handRaised(ruleID, dedupKey) {
		if err := writeHandAlarmEvent(ctx, tx, writerclass.AlarmCleared, actorID, component.ID, alarmID, message, 0); err != nil {
			return err
		}
	}
	// Both images, and the dedup key: an alarm's audit rows outlive it (#1339).
	image := map[string]any{"component": component.Name, "dedup_key": dedupKey, "cleared_at": cleared}
	// A hand clear keeps its own meaning; the image names the root it was
	// caused by (#3101).
	if root != "" {
		image["root_alarm_id"] = root
	}
	if err := writeAlarmAudit(ctx, tx, actorID, "update", alarmID, map[string]any{"cleared_at": nil}, image); err != nil {
		return err
	}
	if err := p.RecomputeHealth(ctx, tx, component.ID); err != nil {
		return err
	}
	// A clear is the alarm's transition whoever records it (decision 6 of
	// #618), so a hand clear notifies as a rule's does.
	if err := p.queueNotificationsTx(ctx, tx, component.ID, alarmID, TransitionCleared); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit clear alarm: %w", err)
	}
	return nil
}

// AcknowledgeAlarm records that a human has seen this alarm, and changes nothing
// else. It deliberately does NOT recompute health: an alarm's raised state
// belongs to its problem, so acknowledging is not fixing, and a recompute here
// would stamp a transition at a moment when nothing about the fleet changed.
//
// Acknowledging twice is IDEMPOTENT, not a refusal (#728). The recorded fact is
// "a human has seen this", which is monotonic, and the FIRST sighting is the
// operationally meaningful one (time to acknowledge), so a second call keeps the
// first person and the first time, writes no second audit row, and returns the
// row. It is the same shape as a re-raise of an open alarm returning the
// existing alarm (ADR-0075): the no-op leg changed nothing, so it records
// nothing.
//
// A cleared alarm is acknowledgeable too. The two facts are independent in both
// directions, and the record of who read an alarm outlives the fix exactly as
// the row itself does.
func (p *PG) AcknowledgeAlarm(ctx context.Context, actorID, componentName, alarmID string) (*Alarm, error) {
	// A malformed id is a miss rather than a server error: the address simply does
	// not name an alarm (see ClearAlarm).
	if _, err := uuid.Parse(alarmID); err != nil {
		return nil, ErrAlarmNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin acknowledge alarm: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Resolved once and bound by id below, never re-derived by name: under scoped
	// name uniqueness (#627) a second lookup could land on a different row. An
	// unknown component folds into the alarm miss, as it does in ClearAlarm, so a
	// typo in either half of the address reads the same way.
	component, err := scopedByName(ctx, tx, componentConfig, componentName)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, ErrAlarmNotFound
	} else if err != nil {
		return nil, err
	}

	// The guarded conditional update: `acknowledged_at is null` is what makes the
	// second acknowledgement a no-op rather than an overwrite, decided by the
	// database rather than by a read-then-write this transaction could lose.
	acked, err := scanAlarm(tx.QueryRow(ctx, `
		update alarm a set acknowledged_at = now(), acknowledged_by = nullif($3, '')::uuid, updated_at = now()
		where a.id = $1 and a.component_id = $2::uuid and a.acknowledged_at is null
		returning `+alarmCols, alarmID, component.ID, actorID))
	if errors.Is(err, pgx.ErrNoRows) {
		// Either the alarm is already acknowledged (the idempotent leg) or the id
		// names no alarm on this component (a miss). One read tells them apart.
		existing, gerr := scanAlarm(tx.QueryRow(ctx, `
			select `+alarmCols+` from alarm a
			where a.id = $1 and a.component_id = $2::uuid`, alarmID, component.ID))
		if errors.Is(gerr, pgx.ErrNoRows) {
			return nil, ErrAlarmNotFound
		}
		if gerr != nil {
			return nil, fmt.Errorf("storage: read acknowledged alarm %s: %w", alarmID, gerr)
		}
		return existing, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: acknowledge alarm %s: %w", alarmID, err)
	}

	if err := writeAuditRes(ctx, tx, actorID, "acknowledge", "alarm", alarmID, map[string]any{"acknowledged_at": nil},
		map[string]any{"component": component.Name, "dedup_key": acked.DedupKey, "acknowledged_at": acked.AcknowledgedAt}); err != nil {
		return nil, err
	}
	if err := p.noteAlarmChange(ctx, tx, "component", component.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit acknowledge alarm: %w", err)
	}
	return acked, nil
}

// ListAlarms returns a component's alarms, newest first: what is wrong now by
// default, the whole history with IncludeCleared, and only what nobody has looked
// at with Unacknowledged. An unknown component is ErrComponentNotFound rather
// than an empty list, so a typo is visible.
func (p *PG) ListAlarms(ctx context.Context, componentName string, filter AlarmFilter) ([]Alarm, error) {
	component, err := scopedByName(ctx, p.pool, componentConfig, componentName)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		select `+alarmCols+`
		from alarm a
		where a.component_id = $1::uuid and ($2 or a.cleared_at is null)
		  and (not $3 or a.acknowledged_at is null)
		  and ($4::timestamptz is null or a.cleared_at is null or a.cleared_at >= $4)
		  and ($5::timestamptz is null or a.raised_at <= $5)
		order by a.raised_at desc, a.id desc
		limit $6::int`, component.ID, filter.IncludeCleared, filter.Unacknowledged, optTime(filter.Since), optTime(filter.Until), optLimit(filter.Limit))
	if err != nil {
		return nil, fmt.Errorf("storage: list alarms %q: %w", componentName, err)
	}
	defer rows.Close()

	out := []Alarm{}
	for rows.Next() {
		a, err := scanAlarm(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan alarm: %w", err)
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// AlarmRange bounds a system's alarms read. With Since zero it is the trailing
// Window (#940): every active alarm whatever its age, and every alarm cleared
// inside Window (zero keeps every cleared one). With Since set it is the
// alarms raised during Since..Until (#2425): raised at or before Until (zero is
// now) and not cleared before Since, active or cleared alike.
type AlarmRange struct {
	Window time.Duration
	Since  time.Time
	Until  time.Time
}

// optLimit is a cap as a nullable query argument: zero is SQL null, no limit.
func optLimit(n int) any {
	if n <= 0 {
		return nil
	}
	return n
}

// optTime is a time as a nullable query argument: zero is SQL null.
func optTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

// ListSystemAlarms returns a system's members' alarms in one query, newest
// first (#940), over rng (AlarmRange), capped at limit. It
// is what a system's Activity polls to explain its alarms, so the poll is
// one request however many members the system has. The system is resolved
// (and scope-checked) by the caller and passed by id. compRead, the caller's
// component:read set, decides which members' alarms it names (#3040, the rule
// the system's members and health reads follow, #3032 and #3021): it is
// injected into the query, so an alarm on a member the caller cannot read is
// never fetched.
func (p *PG) ListSystemAlarms(ctx context.Context, systemID string, rng AlarmRange, limit int, compRead, sysRead scope.Set) ([]Alarm, error) {
	if err := checkScopeWiring(compRead, "component"); err != nil {
		return nil, err
	}
	var bound string
	args := []any{systemID, limit}
	if rng.Since.IsZero() {
		bound, args = tsSince("a.cleared_at", rng.Window, args...)
		bound = "(a.cleared_at is null or " + bound + ")"
	} else {
		args = append(args, rng.Since, optTime(rng.Until))
		bound = "(a.cleared_at is null or a.cleared_at >= $3) and ($4::timestamptz is null or a.raised_at <= $4)"
	}
	f := newReadFilter(componentTable, compRead, len(args)+1)
	args = append(args, f.Args...)
	rows, err := p.pool.Query(ctx, f.With+`
		select `+alarmCols+`
		from alarm a
		where ((a.component_id in (select m.upstream_component_id from membership_relationship m where m.downstream_system_id = $1::uuid and m.upstream_component_id is not null)
		    and `+f.Pred("a.component_id")+`)
		  -- the system's own alarms (#3204): the caller already reads it
		  or a.system_id = $1::uuid)
		  and `+bound+`
		order by a.raised_at desc, a.id desc
		limit $2`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list system alarms %s: %w", systemID, err)
	}
	defer rows.Close()

	out := []Alarm{}
	for rows.Next() {
		a, err := scanAlarm(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan system alarm: %w", err)
		}
		out = append(out, *a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, p.attachAlarmSlots(ctx, p.pool, out, compRead, sysRead)
}

// ListFleetAlarms returns the active alarms across every component the caller
// may read, in one query (#2025): the worst severity first (by the level's
// rank), newest first within a level, capped at limit. The caller's component
// scope is injected here through scopedListSQL, the same rooted walk every
// scoped component list takes, so an out-of-scope alarm is never read at all.
// An empty or wholly malformed scope is an empty list, not an error.
//
// It is also the alarm queue (#2333): the filter narrows by severity, location
// subtree, acknowledgement and snooze, each row carries its component's
// location and systems (read in this query and one batched path walk, never
// per row), and a non-empty second return is the page_token for the next page.
// The cursor is keyset, on the same (rank, raised_at, id) the list orders by,
// so a page costs the same however deep it is and an alarm raised mid-walk
// never shifts the pages.
func (p *PG) ListFleetAlarms(ctx context.Context, read, systemRead scope.Set, filter AlarmFilter, limit int) ([]Alarm, string, error) {
	cur, err := decodeAlarmCursor(filter.PageToken)
	if err != nil {
		return nil, "", err
	}
	// Either tier opens the queue (#3200): a component reader sees the
	// components' alarms in read, a system reader the systems' own in
	// systemRead.
	if read.Empty() && systemRead.Empty() {
		return []Alarm{}, "", nil
	}
	compSQL := `select id from component where false`
	args, ok := scopedListArgs(componentTable, read)
	if ok && !read.Empty() {
		compSQL = scopedListSQL(componentTable, "id", read)
	} else {
		args = nil
	}
	ctes := ""
	// A row names only the systems inside the caller's system read: reading a
	// component never discloses the systems it belongs to.
	sf := newNamedReadFilter(systemTable, systemRead, len(args)+1, "vis_sys")
	args = append(args, sf.Args...)
	if sf.cte != "" {
		ctes += ", " + sf.cte
	}
	bind := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	// A component's alarm in the caller's component read, or a system's own
	// alarm (#3204) in their system read.
	where := []string{"(a.component_id in (select id from comp) or (a.system_id is not null and " + sf.Pred("a.system_id") + "))"}
	switch filter.State {
	case AlarmStateCleared:
		where = append(where, "a.cleared_at is not null")
	case AlarmStateAll:
	default:
		where = append(where, "a.cleared_at is null")
	}
	if !filter.Since.IsZero() {
		where = append(where, "(a.cleared_at is null or a.cleared_at >= "+bind(filter.Since)+"::timestamptz)")
	}
	if !filter.Until.IsZero() {
		where = append(where, "a.raised_at <= "+bind(filter.Until)+"::timestamptz")
	}
	if filter.Unacknowledged {
		where = append(where, "a.acknowledged_at is null")
	}
	if filter.Acknowledged != nil {
		where = append(where, "(a.acknowledged_at is not null) = "+bind(*filter.Acknowledged))
	}
	if filter.Snoozed != nil {
		where = append(where, "("+snoozeOf("snoozed_until")+" is not null) = "+bind(*filter.Snoozed))
	}
	if len(filter.Severities) > 0 {
		where = append(where, "a.severity = any("+bind(filter.Severities)+"::text[])")
	}
	if filter.Location != "" {
		if err := checkScopeWiring(filter.LocationRead, "location"); err != nil {
			return nil, "", err
		}
		lf := newNamedReadFilter(locationTable, filter.LocationRead, len(args)+1, "vis_loc")
		args = append(args, lf.Args...)
		if lf.cte != "" {
			ctes += ", " + lf.cte
		}
		// The components under the named location: its plane roots, then their
		// descendants (a nested component sits where its plane root sits). The
		// name resolves among the locations the caller may read (#3040).
		ctes += `, loc_t as (
				select id from location where name = ` + bind(filter.Location) + ` and ` + lf.Pred("id") + `
				union all select l.id from location l join loc_t on l.parent_id = loc_t.id
			), comp_t as (
				select id from component where parent_id is null and location_id in (select id from loc_t)
				union all select c.id from component c join comp_t on c.parent_id = comp_t.id
			), sys_t as (
				-- a system's own alarm (#3204): systems placed there, and the
				-- systems nested in them, which sit where their parent does
				select id from system where location_id in (select id from loc_t)
				union all select s.id from system s join sys_t on s.parent_id = sys_t.id where s.location_id is null
			)`
		where = append(where, "(a.component_id in (select id from comp_t) or a.system_id in (select id from sys_t))")
	}
	if cur != nil {
		r, at, id := bind(cur.rank), bind(cur.raisedAt), bind(cur.id)
		where = append(where, "(coalesce(l.rank, 0) < "+r+" or (coalesce(l.rank, 0) = "+r+" and (a.raised_at, a.id) < ("+at+"::timestamptz, "+id+"::uuid)))")
	}
	lim := bind(limit + 1)
	rows, err := p.pool.Query(ctx, `
		with recursive comp as (`+compSQL+`)`+ctes+`
		select `+alarmCols+`, coalesce(l.rank, 0),
			case when a.system_id is not null then array[(select s.name from system s where s.id = a.system_id)] else
			coalesce((select array_agg(s.name order by s.name, s.id) from membership_relationship m join system s on s.id = m.downstream_system_id
				where m.upstream_component_id = a.component_id and `+sf.Pred("s.id")+`), '{}') end,
			case when a.system_id is not null then array[a.system_id::text] else
			coalesce((select array_agg(s.id::text order by s.name, s.id) from membership_relationship m join system s on s.id = m.downstream_system_id
				where m.upstream_component_id = a.component_id and `+sf.Pred("s.id")+`), '{}') end
		from alarm a
		left join severity_level l on l.name = a.severity
		where `+strings.Join(where, " and ")+`
		order by coalesce(l.rank, 0) desc, a.raised_at desc, a.id desc
		limit `+lim, args...)
	if err != nil {
		return nil, "", fmt.Errorf("storage: list fleet alarms: %w", err)
	}
	defer rows.Close()

	out := []Alarm{}
	ranks := []int{}
	for rows.Next() {
		var rank int
		var systems, systemIDs []string
		a, err := scanAlarmWith(rows, &rank, &systems, &systemIDs)
		if err != nil {
			return nil, "", fmt.Errorf("storage: scan fleet alarm: %w", err)
		}
		a.Systems = systems
		a.SystemIDs = systemIDs
		out = append(out, *a)
		ranks = append(ranks, rank)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out, ranks = out[:limit], ranks[:limit]
		last := out[limit-1]
		next = encodeAlarmCursor(alarmCursor{rank: ranks[limit-1], raisedAt: last.RaisedAt, id: last.ID})
	}
	if err := p.attachAlarmLocations(ctx, out); err != nil {
		return nil, "", err
	}
	if err := p.attachAlarmSlots(ctx, p.pool, out, read, systemRead); err != nil {
		return nil, "", err
	}
	return out, next, nil
}

// attachAlarmLocations fills each alarm's LocationID. A component placed only
// through its systems sits where they do (#2426): it reads only each alarm's own
// SystemIDs, the systems the caller may read, so a hidden system never says
// where a component is. One statement a tier for the whole page.
func (p *PG) attachAlarmLocations(ctx context.Context, alarms []Alarm) error {
	var comps, systems []string
	for _, a := range alarms {
		if a.ComponentID != "" {
			comps = append(comps, a.ComponentID)
		}
	}
	at, err := componentPlaces(ctx, p.pool, comps)
	if err != nil {
		return err
	}
	for i := range alarms {
		if alarms[i].LocationID = at[alarms[i].ComponentID].LocationID; alarms[i].LocationID == "" {
			systems = append(systems, alarms[i].SystemIDs...)
		}
	}
	places, err := systemPlaces(ctx, p.pool, systems)
	if err != nil {
		return err
	}
	for i := range alarms {
		for _, id := range alarms[i].SystemIDs {
			if alarms[i].LocationID != "" {
				break
			}
			alarms[i].LocationID = places[id]
		}
	}
	return nil
}

// alarmCursor is the position a fleet page ended at: the sort key of its last
// row. The token is that key, opaque to the client.
type alarmCursor struct {
	rank     int
	raisedAt time.Time
	id       string
}

func encodeAlarmCursor(c alarmCursor) string {
	raw := strconv.Itoa(c.rank) + "|" + c.raisedAt.UTC().Format(time.RFC3339Nano) + "|" + c.id
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeAlarmCursor reads a token back; the empty token is the first page (nil).
func decodeAlarmCursor(tok string) (*alarmCursor, error) {
	if tok == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return nil, ErrPageToken
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 {
		return nil, ErrPageToken
	}
	rank, err := strconv.Atoi(parts[0])
	if err != nil {
		return nil, ErrPageToken
	}
	at, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil {
		return nil, ErrPageToken
	}
	if _, err := uuid.Parse(parts[2]); err != nil {
		return nil, ErrPageToken
	}
	return &alarmCursor{rank: rank, raisedAt: at, id: parts[2]}, nil
}

// activeAlarms is the health report's read: what is currently wrong with a
// component, so the report can name the alarm behind a down occupant. Takes the
// component's id directly (resolveHealthSlots' assignee join already has it;
// see resolvedSlot.AssignedIDs), not its name: two components can share a name
// once #627 lands, but the component id a slot fill points at never does.
func (p *PG) activeAlarms(ctx context.Context, q txQuerier, componentID string) ([]Alarm, error) {
	rows, err := q.Query(ctx, `
		select `+alarmCols+`
		from alarm a
		where a.component_id = $1::uuid and a.cleared_at is null
		order by a.raised_at desc, a.id desc`, componentID)
	if err != nil {
		return nil, fmt.Errorf("storage: active alarms %q: %w", componentID, err)
	}
	defer rows.Close()

	var out []Alarm
	for rows.Next() {
		a, err := scanAlarm(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan active alarm: %w", err)
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// activeAlarmsFor is activeAlarms for a set of components in one read, grouped
// by component id, each list newest first.
func (p *PG) activeAlarmsFor(ctx context.Context, q txQuerier, componentIDs []string) (map[string][]Alarm, error) {
	rows, err := q.Query(ctx, `
		select `+alarmCols+`
		from alarm a
		where a.component_id = any($1::uuid[]) and a.cleared_at is null
		order by a.raised_at desc, a.id desc`, componentIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: active alarms: %w", err)
	}
	defer rows.Close()
	out := map[string][]Alarm{}
	for rows.Next() {
		a, err := scanAlarm(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan active alarm: %w", err)
		}
		out[a.ComponentID] = append(out[a.ComponentID], *a)
	}
	return out, rows.Err()
}

// clearAlarmByDedupTx clears the open alarm of one dedup key on a component
// raised by ruleID (the rule evaluator's clear, #919; a rule clears only its
// own alarms), audited and with health recomputed in
// the caller's transaction. It returns the cleared alarm's id, which the
// rule's clear event carries (#949). No open alarm of that dedup key is not
// an error: there is nothing to clear, nothing is written, and the id is "".
//
// A clear with a cause (an instance that ended, #2888) carries its reason
// and the sentence the alarm's timeline reads (the image's Message) in its
// audit row, as the re-key's closes do (RekeyedReason).
func (p *PG) clearAlarmByDedupTx(ctx context.Context, tx pgx.Tx, actorID string, component *Component, dedupKey string, ruleID *string, cause clearCause) (string, error) {
	var alarmID, root string
	var cleared time.Time
	err := tx.QueryRow(ctx, `
		update alarm set cleared_at = now(), updated_at = now(), cleared_reason = nullif($4, '')
		where component_id = $1::uuid and dedup_key = $2 and cleared_at is null
		  and raised_by_rule_id is not distinct from $3::uuid
		returning id, cleared_at, `+causedRootSQL, component.ID, dedupKey, ruleID, cause.reason).Scan(&alarmID, &cleared, &root)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: clear alarm %s on %q: %w", dedupKey, component.Name, err)
	}
	image := map[string]any{"component": component.Name, "dedup_key": dedupKey, "cleared_at": cleared, "raised_by_rule_id": ruleID}
	if cause.reason != "" {
		image["reason"], image["Message"] = cause.reason, cause.message
	}
	// A caused alarm that clears names its root (#3101): with the root still
	// open, or cleared before it and not yet promoted, it closes with it.
	// A hand clear keeps its own meaning; the image names the root it was
	// caused by (#3101).
	if root != "" {
		image["root_alarm_id"] = root
	}
	if err := writeAlarmAudit(ctx, tx, actorID, "update", alarmID, map[string]any{"cleared_at": nil}, image); err != nil {
		return "", err
	}
	if err := p.RecomputeHealth(ctx, tx, component.ID); err != nil {
		return "", err
	}
	return alarmID, p.queueNotificationsTx(ctx, tx, component.ID, alarmID, TransitionCleared)
}

// writeAlarmAudit records a person's change to an alarm: a raise, clear,
// snooze end or promotion. A transition whose actor is the system (""), the
// evaluator's or the platform's own, writes no audit row: the alarm row, its
// cleared_reason and its fired and cleared events already record it (#3357).
// An acknowledge is a person's by construction and keeps writeAuditRes.
func writeAlarmAudit(ctx context.Context, tx pgx.Tx, actorID, verb, resourceID string, old, new any) error {
	if actorID == "" {
		return nil
	}
	return writeAuditRes(ctx, tx, actorID, verb, "alarm", resourceID, old, new)
}
