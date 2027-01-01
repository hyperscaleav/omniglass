package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/sandbox"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The notification delivery row (#618, #1321): one message on its way, a
// stateful row holding its own delivery state. It is written in the SAME
// transaction as the alarm transition it is about, at the one seam every raise
// and clear passes (raiseAlarmTx, ClearAlarm, clearAlarmByDedupTx), so no
// transition is lost and none is written twice; it is rendered then, so a
// retry sends the same bytes; and a server tick drains it (ADR-0618), each
// row under FOR UPDATE SKIP LOCKED held across its send, so two replicas never
// send one row twice unless a replica dies between the send and its commit.

// Notification statuses.
const (
	NotificationQueued = "queued"
	NotificationSent   = "sent"
	NotificationFailed = "failed"
	// NotificationSuppressed is a row written but never sent, because its
	// alarm is snoozed (#1318): terminal, its reason in
	// last_error. The tick never drains it, the inbox never shows it, and
	// :retry refuses it.
	NotificationSuppressed = "suppressed"
)

// The retry policy, code constants named in the docs (decision 5 of #618): a
// failed attempt waits NotificationBackoff, doubling each time, and the
// NotificationMaxAttempts-th failure is final (about 21 minutes from the
// first attempt to the last).
const (
	NotificationMaxAttempts = 8
	NotificationBackoff     = 10 * time.Second
)

// BackoffAfter is the wait after the n-th failed attempt (n from 1).
func BackoffAfter(n int) time.Duration {
	if n < 1 {
		n = 1
	}
	return NotificationBackoff << (n - 1)
}

// Notification is one delivery row as it reads.
type Notification struct {
	ID            string
	AlarmID       string
	ComponentID   string
	ComponentName string
	// SystemID and SystemName name the system a system's alarm is on
	// (#3204); empty on a component's alarm's row, as ComponentID is empty on
	// a system's.
	SystemID   string
	SystemName string
	Transition string
	// RaisedAt and ClearedAt are the alarm's times as this transition saw
	// them, read from the row's stored facts and never from its text (#3899);
	// nil when the facts hold none (ClearedAt on a raised row).
	RaisedAt  *time.Time
	ClearedAt *time.Time
	Rule      string
	Type      string
	Target    string
	// Channel is how it travels: webhook, inbox or email (#1341).
	Channel string
	// Personal is a row addressed to one person. Recipient is that person by
	// name and RecipientID by uuid, both empty when the reader may not see
	// who it is (RecipientView) or the person was purged.
	Personal      bool
	Recipient     string
	RecipientID   string
	ReadAt        *time.Time
	Subject       string
	Text          string
	Status        string
	Attempts      int
	NextAttemptAt *time.Time
	LastStatus    *int
	LastError     string
	SentAt        *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
	// The root of a row suppressed as a caused alarm (#3100): read through
	// the alarm at read time, never stored on the row, so a reader's scope
	// decides whether it is named (the API scrubs it). Empty otherwise.
	RootAlarmID, RootComponentID, RootComponentName, RootComponentLabel string
}

// Notification sentinels.
var (
	ErrNotificationNotFound  = errors.New("storage: notification not found")
	ErrNotificationForbidden = errors.New("storage: notification is outside the action's scope")
	// ErrNotificationNotRetryable is a :retry of a notification that has not
	// failed: a queued one is already on its way, a sent one arrived.
	ErrNotificationNotRetryable = errors.New("storage: only a failed notification that was attempted is retried")
)

const notificationCols = `n.id::text, n.alarm_id::text, coalesce(n.component_id::text, ''), coalesce((select c.name from component c where c.id = n.component_id), ''),
	coalesce(n.system_id::text, ''), coalesce((select s.name from system s where s.id = n.system_id), ''),
	n.transition, coalesce(n.facts->>'RaisedAt', ''), coalesce(n.facts->>'ClearedAt', ''),
	n.rule_name, n.type_name, n.target_name, n.channel, n.recipient_name is not null, coalesce(n.recipient_name, ''),
	coalesce(n.recipient_user_id::text, ''), n.read_at, n.subject, n.text, n.status, n.attempts,
	case when n.status = 'queued' then n.next_attempt_at end, n.last_status, coalesce(n.last_error, ''), n.sent_at, n.created_at, n.updated_at,
	coalesce(nr.id::text, ''), coalesce(nr.component_id::text, ''), coalesce((select c.name from component c where c.id = nr.component_id), ''),
	coalesce((select c.label from component c where c.id = nr.component_id), '')`

// notificationRootJoin joins a row suppressed as a caused alarm to its alarm's
// root (#3100), aliased nr; every read of notificationCols carries it.
const notificationRootJoin = ` left join lateral (select r.id, r.component_id from alarm na join alarm r on r.id = na.root_alarm_id
		where na.id = n.alarm_id and n.status = 'suppressed' and n.last_error = '` + CausedSuppressed + `') nr on true`

// RecipientView is who may see a person-addressed row's recipient (#1341,
// decision 5): the recipient themselves (Self, their user uuid) and a
// holder of the user directory's admin-tier read (All). Everyone else
// sees the row, so an alarm's history stays complete, without the name.
type RecipientView struct {
	Self string
	All  bool
}

// withhold blanks a recipient the view may not see.
func (v RecipientView) withhold(n *Notification) {
	if v.All || (n.RecipientID != "" && n.RecipientID == v.Self) {
		return
	}
	n.Recipient, n.RecipientID = "", ""
	// A relay's refusal can quote the person's address (550 <who@...>:
	// rejected), so a withheld row's reason is withheld with the name.
	if n.Personal && n.LastError != "" {
		n.LastError = "(withheld with the recipient)"
	}
	// A personal rule's row (a person's, through no target) is named by its
	// owner's rule, which can say whose it is: withheld with the name.
	if n.Personal && n.Target == "" {
		n.Rule = ""
	}
}

func scanNotification(row pgx.Row) (*Notification, error) {
	var n Notification
	var raisedAt, clearedAt string
	if err := row.Scan(&n.ID, &n.AlarmID, &n.ComponentID, &n.ComponentName, &n.SystemID, &n.SystemName, &n.Transition, &raisedAt, &clearedAt, &n.Rule, &n.Type, &n.Target,
		&n.Channel, &n.Personal, &n.Recipient, &n.RecipientID, &n.ReadAt,
		&n.Subject, &n.Text, &n.Status, &n.Attempts, &n.NextAttemptAt, &n.LastStatus, &n.LastError, &n.SentAt, &n.CreatedAt, &n.UpdatedAt,
		&n.RootAlarmID, &n.RootComponentID, &n.RootComponentName, &n.RootComponentLabel); err != nil {
		return nil, err
	}
	n.RaisedAt, n.ClearedAt = parseFactTime(raisedAt), parseFactTime(clearedAt)
	return &n, nil
}

// --- the queue: written in the alarm transition's transaction ---------------

type outboxWriteKey struct{}

// OutboxWriteOf reports whether ctx belongs to an alarm transition's outbox
// write (the action rules read and the notification rows inserted, #3354), so
// a query tracer can price it apart from the evaluation whose transaction it
// runs in. It marks nothing else and changes no behavior.
func OutboxWriteOf(ctx context.Context) bool {
	v, _ := ctx.Value(outboxWriteKey{}).(bool)
	return v
}

// queuedRule is one enabled action rule that fires on a transition, with its
// type's templates (the rule's own, else the official one for the
// transition) and its enabled targets.
type queuedRule struct {
	id, name, when                      string
	typeID, typeName                    string
	subject, text                       string
	targetIDs, targetNames, targetKinds []string
	// A personal rule's owner, its only recipient, and its channels (#1353).
	ownerID, ownerName string
	channels           []string
	// optOutAllowed lets a group member opt out (#1354); optedOut are those
	// who have, read only when the rule allows it.
	optOutAllowed bool
	optedOut      map[string]bool
}

// queuedRow is one row a firing rule writes: to a webhook target, or to one
// person on one channel through a group or person target.
type queuedRow struct {
	targetID, targetName, channel, status string
	recipientID, recipientName            *string
	// The firing rule's own: set when the transition's rows are gathered.
	rule                  *queuedRule
	subject, text, reason string
}

// queueNotificationsTx writes the notifications one alarm transition causes,
// in the caller's transaction: for every enabled action rule on the
// transition whose when holds over the alarm's facts, one row per enabled
// target. Nothing queues when no rule watches the transition, which is one
// indexed statement. A rule whose when fails to run, or whose type fails to
// render, still writes its rows, failed with the reason, so the problem is on
// the alarm's timeline rather than in a log; the transition itself never
// fails for a notification.
func (p *PG) queueNotificationsTx(ctx context.Context, tx pgx.Tx, componentID, alarmID, transition string) error {
	return p.queueOwnerNotificationsTx(ctx, tx, alarmOwner{kind: "component", id: componentID}, alarmID, transition)
}

// queueSystemNotificationsTx is queueNotificationsTx for a system's own alarm
// (#3204): the same rules evaluated over the same facts, each person kept only
// when their system read admits the system.
func (p *PG) queueSystemNotificationsTx(ctx context.Context, tx pgx.Tx, systemID, alarmID, transition string) error {
	return p.queueOwnerNotificationsTx(ctx, tx, alarmOwner{kind: "system", id: systemID}, alarmID, transition)
}

// queuePromotedTx queues the raise of a caused alarm that now stands on its
// own (#3101): whoever was already told of it is not told again (#4510).
func (p *PG) queuePromotedTx(ctx context.Context, tx pgx.Tx, owner alarmOwner, alarmID string) error {
	return p.queueSavedTx(ctx, tx, owner.kind, notifyAsk{owner: owner.id, alarm: alarmID, promoted: true}, TransitionRaised)
}

func (p *PG) queueOwnerNotificationsTx(ctx context.Context, tx pgx.Tx, owner alarmOwner, alarmID, transition string) error {
	if s := settlingFrom(ctx); s != nil && owner.kind == "component" {
		s.notices = append(s.notices, alarmNotice{owner: owner.id, alarm: alarmID, transition: transition})
		return nil
	}
	return p.queueSavedTx(ctx, tx, owner.kind, notifyAsk{owner: owner.id, alarm: alarmID}, transition)
}

// queueSavedTx queues one alarm's notifications under a savepoint of its own.
func (p *PG) queueSavedTx(ctx context.Context, tx pgx.Tx, kind string, ask notifyAsk, transition string) error {
	alarmID := ask.alarm
	ctx = context.WithValue(ctx, outboxWriteKey{}, true)
	// Everything a notification writes runs under a savepoint: whatever goes
	// wrong in it (a rule deleted between the read and the insert, a value
	// the database refuses) rolls back to here and is logged, and the alarm
	// transition commits as if no rule had matched. The notification lane
	// never fails, or stalls into failing, the transition it is about.
	if _, err := tx.Exec(ctx, `savepoint notify_queue`); err != nil {
		return fmt.Errorf("storage: notification savepoint: %w", err)
	}
	if err := p.queueNotificationsMany(ctx, tx, kind, transition, []notifyAsk{ask}); err != nil {
		if _, rerr := tx.Exec(ctx, `rollback to savepoint notify_queue`); rerr != nil {
			return fmt.Errorf("storage: roll back the notification savepoint: %w (after %v)", rerr, err)
		}
		slog.Warn("an alarm transition's notifications were not queued", "facility", "notify",
			"alarm", alarmID, "transition", transition, "error", err.Error())
		return nil
	}
	if _, err := tx.Exec(ctx, `release savepoint notify_queue`); err != nil {
		return fmt.Errorf("storage: release the notification savepoint: %w", err)
	}
	return nil
}

// loadOptOuts reads, in one statement, who opted out of each firing rule
// that allows it (#1354); a rule that does not allow it reads none, so an
// admin who takes the permission back takes every opt-out with it.
func loadOptOuts(ctx context.Context, q querier, rs []*queuedRule) error {
	var ids []string
	at := map[string]*queuedRule{}
	for _, r := range rs {
		if r.optOutAllowed {
			ids = append(ids, r.id)
			at[r.id] = r
			r.optedOut = map[string]bool{}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `select rule_id::text, user_id::text from action_rule_opt_out where rule_id = any($1::uuid[])`, ids)
	if err != nil {
		return fmt.Errorf("storage: read opt-outs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var rid, pid string
		if err := rows.Scan(&rid, &pid); err != nil {
			return fmt.Errorf("storage: scan opt-out: %w", err)
		}
		at[rid].optedOut[pid] = true
	}
	return rows.Err()
}

// rowsFor lays out the rows one firing rule writes: one per webhook target,
// and one per person per channel through its group and person targets, a
// person reached twice by one rule (a member of two of its groups, or named
// directly too) told once per channel. An inbox row is delivered by its own
// commit, so it is written sent; a rule that failed writes every row failed.
func rowsFor(r queuedRule, status string, people map[string][]recipient) []queuedRow {
	var out []queuedRow
	told := map[string]bool{}
	if r.ownerID != "" {
		// A personal rule names no target: its owner, on its channels.
		for _, ch := range r.channels {
			st := status
			if st == NotificationQueued && ch == DeliveryInbox {
				st = NotificationSent
			}
			pid, pname := r.ownerID, r.ownerName
			out = append(out, queuedRow{channel: ch, status: st, recipientID: &pid, recipientName: &pname})
		}
		return out
	}
	// A person a target names directly is attributed to that target before
	// any group reaches them, so their own opt-out of the group never stops
	// what names them by name.
	order := make([]int, 0, len(r.targetIDs))
	for i, k := range r.targetKinds {
		if k == TargetUser {
			order = append(order, i)
		}
	}
	for i, k := range r.targetKinds {
		if k != TargetUser {
			order = append(order, i)
		}
	}
	for _, i := range order {
		id := r.targetIDs[i]
		if !isPersonKind(r.targetKinds[i]) {
			out = append(out, queuedRow{targetID: id, targetName: r.targetNames[i], channel: deliveryFor(r.targetKinds[i]), status: status})
			continue
		}
		for _, p := range people[id] {
			if expandsToPeople(r.targetKinds[i]) && r.optedOut[p.id] {
				continue
			}
			for _, ch := range p.channels {
				if told[p.id+"/"+ch] {
					continue
				}
				told[p.id+"/"+ch] = true
				st := status
				if st == NotificationQueued && ch == DeliveryInbox {
					st = NotificationSent
				}
				pid, pname := p.id, p.name
				out = append(out, queuedRow{targetID: id, targetName: r.targetNames[i], channel: ch, status: st,
					recipientID: &pid, recipientName: &pname})
			}
		}
	}
	return out
}

// rulesOn reads the enabled rules on a transition with their templates and
// enabled targets; none (the usual case) costs one indexed statement.
//
// It takes the rule, type and target rows FOR KEY SHARE SKIP LOCKED, the lock
// the insert's foreign key checks would take anyway, so a row someone is
// deleting is passed over, not waited on (#1335): a rule mid-delete is
// skipped for this transition (as it would be a moment later, when it is
// gone), and a target mid-delete is dropped from its rule. Without it the
// insert's check waits behind a DELETE that itself waits on a notification
// row the tick holds across a slow send, and the transition waits up to the
// send timeout. A plain update of those rows takes a lock KEY SHARE does not
// conflict with, so only a delete or a key change skips anything. Without hold it
// takes no lock, for a caller that queues nothing.
func rulesOn(ctx context.Context, q querier, transition string, hold bool) ([]queuedRule, error) {
	holdRule, holdTarget := "for key share of r, t skip locked", "for key share skip locked"
	if !hold {
		holdRule, holdTarget = "", ""
	}
	rows, err := q.Query(ctx, `
		with lockable_rule as (
			select r.id from action_rule r
			join notification_type t on t.id = coalesce(r.notification_type_id, (select id from notification_type where namespace = 'builtin' and name = $2))
			where r.enabled and $1 = any(r.on_transitions)
			`+holdRule+`
		), lockable_target as (
			select nt.id from notification_target nt
			where nt.enabled and nt.id in (select art.target_id from action_rule_target art where art.rule_id in (select id from lockable_rule))
			`+holdTarget+`
		)
		select r.id::text, r.name, r.when_expr, t.id::text, t.name, t.subject, t.text,
			coalesce(array_agg(nt.id::text order by nt.name) filter (where nt.id is not null), '{}'),
			coalesce(array_agg(nt.name order by nt.name) filter (where nt.id is not null), '{}'),
			coalesce(array_agg(nt.kind order by nt.name) filter (where nt.id is not null), '{}'),
			coalesce(r.owner_user_id::text, ''), coalesce(oh.username, ''), r.channels, r.opt_out_allowed
		from action_rule r
		join notification_type t on t.id = coalesce(r.notification_type_id, (select id from notification_type where namespace = 'builtin' and name = $2))
		left join action_rule_target art on art.rule_id = r.id
		left join notification_target nt on nt.id = art.target_id and nt.enabled and nt.id in (select id from lockable_target)
		left join users op on op.id = r.owner_user_id
		left join person oh on oh.user_id = op.id
		where r.enabled and $1 = any(r.on_transitions) and r.id in (select id from lockable_rule)
		  and (r.owner_user_id is null or (op.active and op.archived_at is null and oh.user_id is not null))
		group by r.id, r.name, r.when_expr, t.id, t.name, t.subject, t.text, oh.username, r.opt_out_allowed
		order by r.name`, transition, officialTypeFor(transition))
	if err != nil {
		return nil, fmt.Errorf("storage: action rules on %s: %w", transition, err)
	}
	defer rows.Close()
	var out []queuedRule
	for rows.Next() {
		var r queuedRule
		if err := rows.Scan(&r.id, &r.name, &r.when, &r.typeID, &r.typeName, &r.subject, &r.text, &r.targetIDs, &r.targetNames, &r.targetKinds,
			&r.ownerID, &r.ownerName, &r.channels, &r.optOutAllowed); err != nil {
			return nil, fmt.Errorf("storage: scan action rule: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// platformOnly reports whether a rule's when is the platform flag alone, so
// it cannot hold on a component that is not one of Omniglass's own.
func platformOnly(when string) bool { return strings.TrimSpace(when) == "platform" }

// actionInput is the action site's input for a fact map: the facts in
// snake_case, the severity's rank, and whether the component is one of
// Omniglass's own (#1987), read by the caller.
func actionInput(ctx context.Context, q querier, platform bool, f sandbox.Data) (rules.ActionInput, error) {
	var rank int
	if err := q.QueryRow(ctx, `select coalesce((select rank from severity_level where name = $1), 0)`, f["Severity"]).Scan(&rank); err != nil {
		return rules.ActionInput{}, fmt.Errorf("storage: severity rank: %w", err)
	}
	return actionInputRanked(platform, f, rank), nil
}

// --- the drain: one row per transaction, its send inside it -----------------

// NotificationSend is what a send needs for one due notification: the
// envelope's content and the target's destination and credential.
type NotificationSend struct {
	ID, AlarmID, Type, Transition string
	Subject, Text                 string
	Facts                         map[string]string
	// Official is set when a shipped type rendered it: its text leaves the
	// alarm's times to the channel, where an operator's says what it says.
	Official bool
	// Channel is webhook or email; Target is a webhook's send, Email an
	// email's (#1317).
	Channel string
	Target  TargetSend
	Email   *EmailSend
	// Refused is set when there is no send to make (the target was deleted,
	// disabled, or its secret no longer unseals): the attempt fails with it.
	Refused string
}

// SendResult is what an attempt got back.
type SendResult struct {
	OK     bool
	Status int
	Reason string
}

// SendFunc makes one send; the storage layer never dials (the egress client
// lives outside the Storage Gateway).
type SendFunc func(context.Context, NotificationSend) SendResult

// DeliverNext delivers the next due notification, if any: it takes the
// oldest due row FOR UPDATE SKIP LOCKED (a row another replica holds is
// skipped, not waited on), sends it through send while holding that lock,
// and records the outcome in the same transaction: sent, or queued again
// after its backoff, or failed after the last attempt. It reports whether a
// row was taken. A send the caller's context cancels rolls back and leaves
// the row queued.
func (p *PG) DeliverNext(ctx context.Context, send SendFunc) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("storage: begin deliver notification: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var ns NotificationSend
	var targetID, recipientID, ruleID *string
	var targetName string
	var componentID, systemID string
	var createdAt time.Time
	var attempts int
	var factsRaw []byte
	err = tx.QueryRow(ctx, `select id::text, alarm_id::text, type_name, transition, subject, text, facts, target_id::text, attempts,
			channel, recipient_user_id::text, coalesce(component_id::text, ''), coalesce(system_id::text, ''), created_at, rule_id::text, target_name,
			coalesce((select t.official from notification_type t where t.id = notification.notification_type_id), false)
		from notification where status = 'queued' and next_attempt_at <= now()
		order by next_attempt_at, id for update skip locked limit 1`).
		Scan(&ns.ID, &ns.AlarmID, &ns.Type, &ns.Transition, &ns.Subject, &ns.Text, &factsRaw, &targetID, &attempts,
			&ns.Channel, &recipientID, &componentID, &systemID, &createdAt, &ruleID, &targetName, &ns.Official)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	owner := alarmOwner{kind: "component", id: componentID}
	if componentID == "" {
		owner = alarmOwner{kind: "system", id: systemID}
	}
	if err != nil {
		return false, fmt.Errorf("storage: take due notification: %w", err)
	}
	_ = json.Unmarshal(factsRaw, &ns.Facts)
	// The re-check where a row waits (#1318, the pattern of ADR-1341 point
	// 3): a row of an alarm snoozed since it was queued, a retry waiting
	// out its backoff included, is suppressed with the reason, not sent.
	// Read without the snooze lock: the send is already under way, and
	// holding the lock across it would make an operator's snooze wait out a
	// dead receiver's timeout.
	suppressed, err := alarmSnooze(ctx, tx, ns.AlarmID, false)
	if err != nil {
		return true, err
	}
	// A raise queued before its upstream's outage committed (two raises
	// racing, #3100) is judged again here, the alarm marked, and the row
	// suppressed as a caused alarm rather than sent.
	if suppressed == "" {
		// A system's alarm (#3204) is correlated by its standard rule's
		// declaration, never along a component's dependencies.
		if ns.Transition == TransitionRaised && owner.kind == "component" {
			roots, err := p.rootRoundTx(ctx, tx, []string{ns.AlarmID}, false)
			if err != nil {
				return true, err
			}
			root := roots[ns.AlarmID]
			// Its cause moved: marked for the sweep's recompute, not
			// recomputed under the notification's row lock (#3102).
			if root != "" {
				if err := markHealthDue(ctx, tx, map[string]bool{componentID: true}); err != nil {
					return true, err
				}
			}
		}
		// A clear is judged again too: its raise, queued ahead of it when
		// the clear was written, may have been suppressed since.
		var by string
		if suppressed, by, err = decideQueuedRow(ctx, tx, ns.AlarmID, ns.Transition, recipientID); err != nil {
			return true, err
		}
		// A raise sent past its cause names it, as one written that way does.
		if was := ns.Facts[causeFact]; by != "" && by != was {
			ns.Text = withCause(ns.Text, was, by)
			if ns.Facts == nil {
				ns.Facts = map[string]string{}
			}
			ns.Facts[causeFact] = by
			if _, err := tx.Exec(ctx, `update notification set text = $2, facts = facts || jsonb_build_object($3::text, $4::text) where id = $1`,
				ns.ID, ns.Text, causeFact, by); err != nil {
				return true, fmt.Errorf("storage: name the cause on notification %s: %w", ns.ID, err)
			}
		}
	}
	if suppressed != "" {
		if _, err := tx.Exec(ctx, `update notification set status = 'suppressed', last_error = $2, updated_at = now() where id = $1`,
			ns.ID, suppressed); err != nil {
			return true, fmt.Errorf("storage: suppress notification %s: %w", ns.ID, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return true, fmt.Errorf("storage: commit notification %s: %w", ns.ID, err)
		}
		return true, nil
	}
	switch {
	case ns.Channel == DeliveryEmail:
		var es *EmailSend
		var refused string
		if targetID == nil && targetName == "" {
			es, refused, err = p.personalEmailSend(ctx, tx, ruleID, recipientID, owner, createdAt)
		} else {
			es, refused, err = p.emailSend(ctx, tx, targetID, ruleID, recipientID, owner, createdAt)
		}
		if err != nil {
			return true, err
		}
		ns.Email, ns.Refused = es, refused
	case ns.Channel != DeliveryWebhook:
		ns.Refused = "an inbox entry is delivered by its own commit, never sent"
	case targetID == nil:
		ns.Refused = "the target was deleted"
	default:
		ts, err := p.targetSend(ctx, tx, *targetID)
		switch {
		case errors.Is(err, ErrNotificationTargetNotFound):
			ns.Refused = "the target was deleted"
		case err != nil:
			return true, err
		case !ts.Enabled:
			ns.Refused = "the target is disabled"
		case ts.CredentialMissing:
			ns.Refused = "the target's secret no longer unseals"
		default:
			ns.Target = *ts
		}
	}
	res := SendResult{Reason: ns.Refused}
	if ns.Refused == "" {
		res = send(ctx, ns)
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	attempts++
	switch {
	case res.OK:
		_, err = tx.Exec(ctx, `update notification set status = 'sent', attempts = $2, last_status = $3, last_error = null,
			sent_at = now(), updated_at = now() where id = $1`, ns.ID, attempts, res.Status)
	case attempts >= NotificationMaxAttempts || ns.Refused != "":
		_, err = tx.Exec(ctx, `update notification set status = 'failed', attempts = $2, last_status = nullif($3, 0), last_error = $4,
			updated_at = now() where id = $1`, ns.ID, attempts, res.Status, res.Reason)
	default:
		_, err = tx.Exec(ctx, `update notification set attempts = $2, last_status = nullif($3, 0), last_error = $4,
			next_attempt_at = now() + make_interval(secs => $5), updated_at = now() where id = $1`,
			ns.ID, attempts, res.Status, res.Reason, BackoffAfter(attempts).Seconds())
	}
	if err != nil {
		return true, fmt.Errorf("storage: record notification %s: %w", ns.ID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return true, fmt.Errorf("storage: commit notification %s: %w", ns.ID, err)
	}
	if !res.OK {
		slog.Info("notification attempt failed", "facility", "notify", "notification", ns.ID, "attempt", attempts, "status", res.Status, "reason", res.Reason)
	}
	return true, nil
}

// NotificationBacklog counts the queued notifications, due now or later.
func (p *PG) NotificationBacklog(ctx context.Context) (int, error) {
	var n int
	if err := p.pool.QueryRow(ctx, `select count(*) from notification where status = 'queued'`).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: notification backlog: %w", err)
	}
	return n, nil
}

// --- the reads: scoped to the alarm's component ------------------------------

// NotificationFilter narrows a list: by alarm, target and status, newest
// first, at most Limit rows (100 when zero, 500 at most).
type NotificationFilter struct {
	AlarmID string
	Target  string
	Status  string
	Limit   int
}

// notificationFilter is the read filter over a notification's owner arc
// (#3204): a component's alarm's row admitted by the component read, a
// system's by the system read, binding from $first.
type notificationFilter struct {
	With string
	Args []any
	cf   readFilter
	sf   readFilter
}

func newNotificationFilter(read, sysRead scope.Set, first int) notificationFilter {
	cf := newNamedReadFilter(componentTable, read, first, "vis_comp")
	sf := newNamedReadFilter(systemTable, sysRead, first+len(cf.Args), "vis_sys")
	return notificationFilter{With: joinReadFilters(cf, sf), Args: append(append([]any{}, cf.Args...), sf.Args...), cf: cf, sf: sf}
}

// Pred admits the notification n when its owner is in scope.
func (f notificationFilter) Pred() string {
	return `((n.component_id is not null and ` + f.cf.Pred("n.component_id") + `) or (n.system_id is not null and ` + f.sf.Pred("n.system_id") + `))`
}

// ListNotifications lists notifications about components the read scope
// admits, and about systems sysRead admits (#3204), newest first.
func (p *PG) ListNotifications(ctx context.Context, f NotificationFilter, read, sysRead scope.Set, view RecipientView) ([]Notification, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if f.AlarmID != "" && !isUUID(f.AlarmID) {
		return []Notification{}, nil
	}
	rf := newNotificationFilter(read, sysRead, 1)
	args := append(rf.Args, nullIfEmpty(f.AlarmID), nullIfEmpty(f.Target), nullIfEmpty(f.Status), limit)
	n := len(rf.Args)
	ph := func(i int) string { return "$" + strconv.Itoa(n+i) }
	rows, err := p.pool.Query(ctx, rf.With+`select `+notificationCols+` from notification n`+notificationRootJoin+`
		where `+rf.Pred()+`
		  and (`+ph(1)+`::uuid is null or n.alarm_id = `+ph(1)+`::uuid)
		  and (`+ph(2)+`::text is null or n.target_name = `+ph(2)+`)
		  and (`+ph(3)+`::text is null or n.status = `+ph(3)+`)
		order by n.created_at desc, n.id desc limit `+ph(4), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list notifications: %w", err)
	}
	defer rows.Close()
	out := []Notification{}
	for rows.Next() {
		x, err := scanNotification(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan notification: %w", err)
		}
		view.withhold(x)
		out = append(out, *x)
	}
	return out, rows.Err()
}

// GetNotification reads one notification by id; one about a component
// outside the read scope is the non-disclosing ErrNotificationNotFound.
func (p *PG) GetNotification(ctx context.Context, id string, read, sysRead scope.Set, view RecipientView) (*Notification, error) {
	n, err := getNotification(ctx, p.pool, id, read, sysRead, false)
	if err != nil {
		return nil, err
	}
	view.withhold(n)
	return n, nil
}

func getNotification(ctx context.Context, q querier, id string, read, sysRead scope.Set, forUpdate bool) (*Notification, error) {
	if !isUUID(id) {
		return nil, ErrNotificationNotFound
	}
	rf := newNotificationFilter(read, sysRead, 2)
	lock := ""
	if forUpdate {
		lock = " for update of n"
	}
	args := append([]any{id}, rf.Args...)
	x, err := scanNotification(q.QueryRow(ctx, rf.With+`select `+notificationCols+` from notification n`+notificationRootJoin+`
		where n.id = $1::uuid and `+rf.Pred()+lock, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotificationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get notification %s: %w", id, err)
	}
	return x, nil
}

// RetryNotification re-queues a failed notification for a fresh run of
// attempts, audited: one outside the read scope is not found, one inside it
// but outside the action scope (notification:retry, on the component tier)
// forbidden, one that has not failed not retryable.
func (p *PG) RetryNotification(ctx context.Context, actorID, id string, read, sysRead, action scope.Set, view RecipientView) (*Notification, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin retry notification: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before, err := getNotification(ctx, tx, id, read, sysRead, true)
	if err != nil {
		return nil, err
	}
	tier, owner := componentTable, before.ComponentID
	if owner == "" {
		tier, owner = systemTable, before.SystemID
	}
	if ok, err := inScopeTree(ctx, tx, tier, owner, action); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrNotificationForbidden
	}
	// Only a send that was attempted is retried: a row failed before any
	// attempt (its rule's when did not run, its type did not render) holds no
	// message, and sending it would page for an alarm nobody judged.
	if before.Status != NotificationFailed || before.Attempts == 0 {
		return nil, ErrNotificationNotRetryable
	}
	if _, err := tx.Exec(ctx, `update notification set status = 'queued', attempts = 0, next_attempt_at = now(), updated_at = now()
		where id = $1::uuid`, id); err != nil {
		return nil, fmt.Errorf("storage: retry notification %s: %w", id, err)
	}
	after, err := getNotification(ctx, tx, id, scope.Set{All: true}, scope.Set{All: true}, false)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "retry", "notification", after.ID,
		map[string]any{"status": before.Status, "attempts": before.Attempts, "last_error": before.LastError},
		map[string]any{"status": after.Status}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit retry notification: %w", err)
	}
	view.withhold(after)
	return after, nil
}

// --- the inbox: a person's own rows, scoped again at read (#1341) ----------

// InboxFilter narrows an inbox read: unread entries only, at most Limit
// (100 when zero, 500 at most), newest first.
type InboxFilter struct {
	Unread bool
	Limit  int
}

// Inbox is one person's inbox as it reads: the entries and the unread count,
// both over the same scope.
type Inbox struct {
	Notifications []Notification
	Unread        int
}

// inboxPred is the inbox's own predicate over the caller and a read filter
// whose roots bind from $2: the caller's delivered inbox rows about
// components their read scope admits now. A grant lost since the row was
// written makes the entry unreadable at once (the read-time recheck).
func inboxPred(rf notificationFilter) string {
	return `n.recipient_user_id = $1::uuid and n.channel = 'inbox' and n.status = 'sent' and ` + rf.Pred()
}

// ListInbox reads a person's inbox: their own delivered inbox rows, about
// components their component read scope admits now, newest first, with the
// unread count over the same set.
func (p *PG) ListInbox(ctx context.Context, userID string, f InboxFilter, read, sysRead scope.Set) (*Inbox, error) {
	out := &Inbox{Notifications: []Notification{}}
	if !isUUID(userID) {
		return out, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	rf := newNotificationFilter(read, sysRead, 2)
	args := append([]any{userID}, rf.Args...)
	n := len(args)
	rows, err := p.pool.Query(ctx, rf.With+`select `+notificationCols+` from notification n`+notificationRootJoin+`
		where `+inboxPred(rf)+` and (not $`+strconv.Itoa(n+1)+`::boolean or n.read_at is null)
		order by n.created_at desc, n.id desc limit $`+strconv.Itoa(n+2), append(args, f.Unread, limit)...)
	if err != nil {
		return nil, fmt.Errorf("storage: list inbox: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		x, err := scanNotification(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan inbox entry: %w", err)
		}
		out.Notifications = append(out.Notifications, *x)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list inbox: %w", err)
	}
	if err := p.pool.QueryRow(ctx, rf.With+`select count(*) from notification n where `+inboxPred(rf)+` and n.read_at is null`, args...).Scan(&out.Unread); err != nil {
		return nil, fmt.Errorf("storage: count unread inbox: %w", err)
	}
	return out, nil
}

// MarkInboxRead marks one of the caller's own inbox entries read, audited.
// An entry that is not theirs, not an inbox entry, or about a component they
// can no longer read is the non-disclosing ErrNotificationNotFound; marking
// one already read keeps its first read time.
func (p *PG) MarkInboxRead(ctx context.Context, actorID, userID, id string, read, sysRead scope.Set) (*Notification, error) {
	if !isUUID(id) || !isUUID(userID) {
		return nil, ErrNotificationNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin mark read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rf := newNotificationFilter(read, sysRead, 2)
	args := append([]any{userID}, rf.Args...)
	idArg := "$" + strconv.Itoa(len(args)+1)
	var before *time.Time
	err = tx.QueryRow(ctx, rf.With+`select n.read_at from notification n where n.id = `+idArg+`::uuid and `+inboxPred(rf)+` for update of n`,
		append(args, id)...).Scan(&before)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotificationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: mark read %s: %w", id, err)
	}
	if before == nil {
		if _, err := tx.Exec(ctx, `update notification set read_at = now(), updated_at = now() where id = $1::uuid`, id); err != nil {
			return nil, fmt.Errorf("storage: mark read %s: %w", id, err)
		}
	}
	after, err := getNotification(ctx, tx, id, scope.Set{All: true}, scope.Set{All: true}, false)
	if err != nil {
		return nil, err
	}
	if before == nil {
		if err := writeAuditRes(ctx, tx, actorID, "read", "notification", after.ID, map[string]any{"read": false}, map[string]any{"read": true}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit mark read: %w", err)
	}
	return after, nil
}

// MarkInboxAllRead marks every unread entry the caller can read in their
// inbox read, audited as one row on the caller, and reports how many.
func (p *PG) MarkInboxAllRead(ctx context.Context, actorID, userID string, read, sysRead scope.Set) (int, error) {
	if !isUUID(userID) {
		return 0, nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("storage: begin mark all read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rf := newNotificationFilter(read, sysRead, 2)
	args := append([]any{userID}, rf.Args...)
	tag, err := tx.Exec(ctx, rf.With+`update notification n set read_at = now(), updated_at = now()
		where `+inboxPred(rf)+` and n.read_at is null`, args...)
	if err != nil {
		return 0, fmt.Errorf("storage: mark all read: %w", err)
	}
	marked := int(tag.RowsAffected())
	if marked > 0 {
		if err := writeAuditRes(ctx, tx, actorID, "read_all", "user", userID, nil, map[string]any{"inbox_entries_read": marked}); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("storage: commit mark all read: %w", err)
	}
	return marked, nil
}
