package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Writing a batch's transitions set-based (#3351, ADR-3359). A set-based
// evaluation batch decides every transition in Go, from what it read once, and
// holds them (transitionBuffer) until the batch writes them: one statement per
// table however many there are (firings, alarms with their slots, events), the
// health of every owner they moved recomputed once, and each queued
// notification only where an action rule watches the transition. What a
// per-transition path wrote one at a time (a firing, then its alarm, health,
// notifications and event) is the same rows here; only the number of
// statements differs.
//
// What is kept: a transition's alarm dedups as it did (a raise landing on an
// open alarm of its key writes nothing and the event names the open one);
// the clear event is written only when a firing row was deleted; an event of
// a type the writer ruling now refuses is skipped for a clear and an error
// for a fire; the evaluator's transitions write no audit row (#3357); and
// the locks are the batch's: the series' or system's evaluating locks taken
// before it evaluated, then the alarm rows, then the health locks in recompute
// order (recomputeChain), once for the whole batch: the batch defers every
// recompute its writes ask for (deferHealth) and runs one at its end (#3489).
//
// A round's raised component alarms are rooted together, in sets, by the one
// root chooser (rootRoundTx, #3632): one statement reads what it decides from
// (the dependency edges above the round's components and the open alarms on
// them), and what the raises explain is adopted in one write, before the
// notifications the roots suppress. A system fire of a rule another rule
// explains is written set-based, its root found for its round in one
// statement (flushSystemTransitions, #3447).
// A series evaluated more than once in a batch (a landing that carried several
// samples) writes its transitions in rounds, one of each series a round.

type transitionsKey struct{}

// transitionBuffer holds a batch's transitions until it writes them.
type transitionBuffer struct {
	comp []compTransition
	sys  []sysTransition
	// sets are the changes to the managers a firing already in the database
	// names (#3633), the newest of each series, written once with the batch.
	sets []managerChange
	// sysSets are the same for system firings, keyed by rule, system and
	// identity.
	sysSets []managerChange
}

// managerChange is a new set of managing components for one firing.
type managerChange struct {
	rule, owner, instance string
	managers              []string
}

// setComp records a component firing's new managers. A firing the batch
// opens (its newest buffered transition is a fire) takes them there, so
// the row is written once with them; one already in the database is updated
// once at the batch's flush, however many times its managers moved.
func (b *transitionBuffer) setComp(rule, comp, instance string, managers []string) {
	for i := len(b.comp) - 1; i >= 0; i-- {
		if e := &b.comp[i]; e.r.ID == rule && e.compID == comp && e.instance == instance {
			if e.fire {
				e.s.managers = managers
				return
			}
			break
		}
	}
	for i := range b.sets {
		if c := &b.sets[i]; c.rule == rule && c.owner == comp && c.instance == instance {
			c.managers = managers
			return
		}
	}
	b.sets = append(b.sets, managerChange{rule, comp, instance, managers})
}

// setSys is setComp for a system firing.
func (b *transitionBuffer) setSys(rule, system, identity string, managers []string) {
	for i := len(b.sys) - 1; i >= 0; i-- {
		if e := &b.sys[i]; e.r.ID == rule && e.sys == system && e.identity == identity {
			if e.fire {
				e.managers = managers
				return
			}
			break
		}
	}
	for i := range b.sysSets {
		if c := &b.sysSets[i]; c.rule == rule && c.owner == system && c.instance == identity {
			c.managers = managers
			return
		}
	}
	b.sysSets = append(b.sysSets, managerChange{rule, system, identity, managers})
}

// managerArray is a list of ids as the text of a uuid array, for a statement
// that writes one array a row from a text array.
func managerArray(ids []string) string {
	return "{" + strings.Join(ids, ",") + "}"
}

// managerArrays is managerArray of each list.
func managerArrays(lists [][]string) []string {
	out := make([]string, len(lists))
	for i, l := range lists {
		out[i] = managerArray(l)
	}
	return out
}

// setFiringManagers records a component firing's new managers: with the
// batch's other writes when the transitions are held, else at once, on the
// firing and on its open alarm's copy.
func (p *PG) setFiringManagers(ctx context.Context, tx pgx.Tx, r EventRule, comp *Component, instance string, managers []string) error {
	if tb := transitionsFrom(ctx); tb != nil {
		tb.setComp(r.ID, comp.ID, instance, managers)
		return nil
	}
	return writeComponentManagers(ctx, tx, []managerChange{{r.ID, comp.ID, instance, managers}})
}

// writeComponentManagers writes new managers on component firings and the
// open alarms they hold, one statement each however many there are; a row
// whose managers are already those is not written.
func writeComponentManagers(ctx context.Context, tx pgx.Tx, changes []managerChange) error {
	if len(changes) == 0 {
		return nil
	}
	rs, cs, is, os := make([]string, len(changes)), make([]string, len(changes)), make([]string, len(changes)), make([]string, len(changes))
	for i, c := range changes {
		rs[i], cs[i], is[i], os[i] = c.rule, c.owner, c.instance, managerArray(c.managers)
	}
	if _, err := tx.Exec(ctx, `update component_event_rule_firing f set upstream_component_ids = t.o::uuid[]
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[]) as t(r, c, i, o)
		where f.rule_id = t.r and f.component_id = t.c and f.instance = t.i and f.upstream_component_ids is distinct from t.o::uuid[]`, rs, cs, is, os); err != nil {
		return fmt.Errorf("storage: write the managers of %d rule firings: %w", len(changes), err)
	}
	if _, err := tx.Exec(ctx, `update alarm a set upstream_component_ids = t.o::uuid[]
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[]) as t(r, c, i, o)
		where a.component_id = t.c and a.cleared_at is null and `+ruleAlarmOn("t.r", "t.i")+` and a.upstream_component_ids is distinct from t.o::uuid[]`, rs, cs, is, os); err != nil {
		return fmt.Errorf("storage: write the managers of %d rule alarms: %w", len(changes), err)
	}
	return nil
}

// transitionsFrom is the batch's buffer, nil when a transition writes at once.
func transitionsFrom(ctx context.Context) *transitionBuffer {
	b, _ := ctx.Value(transitionsKey{}).(*transitionBuffer)
	return b
}

// withTransitions puts a buffer on ctx.
func withTransitions(ctx context.Context) (context.Context, *transitionBuffer) {
	b := &transitionBuffer{}
	return context.WithValue(ctx, transitionsKey{}, b), b
}

func immediate(ctx context.Context) context.Context {
	return context.WithValue(ctx, transitionsKey{}, (*transitionBuffer)(nil))
}

// compTransition is a component rule's transition on one series.
type compTransition struct {
	fire         bool
	r            EventRule
	compID, name string
	instance     string
	s            transitionSample
	cause        clearCause
}

// sysTransition is a system rule's transition on one fill.
type sysTransition struct {
	fire     bool
	r        *SystemEventRule
	sys      string
	identity string
	// fire
	slots []AlarmSlot
	// at is the newest input change the fire read, zero for none known: its
	// alarm opens then, never before its root (#3656).
	at time.Time
	// end
	alarmID string
	firing  bool
	reason  string
	why     string
	// members is the fill's member names by slot, nil for a release.
	members map[string]string
	// managers are the managing components behind the values a fire read
	// (#3633).
	managers []string
}

func (e compTransition) series() string {
	return e.r.ID + "/" + e.compID + "/" + e.instance
}

// rounds splits transitions so a series appears at most once in a round, in order.
func compRounds(transitions []compTransition) [][]compTransition {
	var out [][]compTransition
	seen := map[string]int{}
	for _, e := range transitions {
		k := e.series()
		n := seen[k]
		seen[k] = n + 1
		for len(out) <= n {
			out = append(out, nil)
		}
		out[n] = append(out[n], e)
	}
	return out
}

// queueBatchNotifications queues the notifications of a batch's alarm
// transitions, raises then clears, each transition's in one batch
// (queueNotificationsMany) under a savepoint: whatever goes wrong in it rolls
// back to there, and the transitions are queued again one at a time,
// each under its own savepoint, so one alarm's failure never takes another's
// notifications with it, nor the transition that caused them.
func (p *PG) queueBatchNotifications(ctx context.Context, tx pgx.Tx, kind string, ns []alarmNotice) error {
	ctx = context.WithValue(ctx, outboxWriteKey{}, true)
	for _, transition := range []string{TransitionRaised, TransitionCleared} {
		var asks []notifyAsk
		for _, n := range ns {
			if n.transition == transition {
				asks = append(asks, notifyAsk{owner: n.owner, alarm: n.alarm})
			}
		}
		if len(asks) == 0 {
			continue
		}
		if _, err := tx.Exec(ctx, `savepoint notify_batch`); err != nil {
			return fmt.Errorf("storage: notification savepoint: %w", err)
		}
		err := p.queueNotificationsMany(ctx, tx, kind, transition, asks)
		if err == nil {
			if _, err := tx.Exec(ctx, `release savepoint notify_batch`); err != nil {
				return fmt.Errorf("storage: release the notification savepoint: %w", err)
			}
			continue
		}
		if _, rerr := tx.Exec(ctx, `rollback to savepoint notify_batch`); rerr != nil {
			return fmt.Errorf("storage: roll back the notification savepoint: %w (after %v)", rerr, err)
		}
		for _, a := range asks {
			if err := p.queueOwnerNotificationsTx(ctx, tx, alarmOwner{kind: kind, id: a.owner}, a.alarm, transition); err != nil {
				return err
			}
		}
	}
	return nil
}

// alarmNotice is one alarm transition of a batch to be announced.
type alarmNotice struct{ owner, alarm, transition string }

// admitEventTypes is the keyed writes of a set of event types, each once.
func admitEventTypes(types []string) []keyedWrite {
	var rows []keyedWrite
	seen := map[string]bool{}
	for _, t := range types {
		if !seen[t] {
			seen[t] = true
			rows = append(rows, keyedWrite{key: t})
		}
	}
	return rows
}

func alarmSeverityErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "alarm_severity_fkey" {
		return ErrAlarmSeverity
	}
	return err
}

// ---- the component tier ----

// flushComponentTransitions writes the batch's component transitions.
func (p *PG) flushComponentTransitions(ctx context.Context, tx pgx.Tx, tb *transitionBuffer) error {
	transitions := tb.comp
	// The firings already there that changed managers, before any round ends
	// one: an update of a firing that ends is no write.
	if err := writeComponentManagers(ctx, tx, tb.sets); err != nil {
		return err
	}
	if len(transitions) == 0 {
		return nil
	}
	for _, round := range compRounds(transitions) {
		if err := p.writeComponentRound(ctx, tx, round); err != nil {
			return err
		}
	}
	return nil
}

type compEvent struct {
	r        EventRule
	typ      string
	compID   string
	instance string
	alarmID  string
	s        transitionSample
	cause    clearCause
	clearing bool
	id       int64 // drawn with the firing it starts, 0 to draw one
}

func (p *PG) writeComponentRound(ctx context.Context, tx pgx.Tx, round []compTransition) error {
	var fires, ends []compTransition
	for _, e := range round {
		if e.fire {
			fires = append(fires, e)
		} else {
			ends = append(ends, e)
		}
	}
	var events []compEvent
	healthComps := refSet{}
	var notices []alarmNotice
	var opened []string // alarm ids this round opened, in raise order

	// Fires: the firings, then the alarms they raise.
	if len(fires) > 0 {
		rs, cs, is, obs := make([]string, len(fires)), make([]string, len(fires)), make([]string, len(fires)), make([]string, len(fires))
		for i, e := range fires {
			rs[i], cs[i], is[i], obs[i] = e.r.ID, e.compID, e.instance, managerArray(e.s.managers)
		}
		// Each firing draws the id of its fire event, which its alarm names
		// before the event is written (#4196).
		rows, err := tx.Query(ctx, `insert into component_event_rule_firing (rule_id, component_id, instance, since, upstream_component_ids, fire_event_id)
			select t.r, t.c, t.i, now(), t.o::uuid[], `+nextEventIDSQL+` from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[]) as t(r, c, i, o)
			on conflict (rule_id, component_id, instance) do nothing
			returning rule_id::text, component_id::text, instance, fire_event_id`, rs, cs, is, obs)
		if err != nil {
			return fmt.Errorf("storage: record %d rule firings: %w", len(fires), err)
		}
		fireEvent := map[string]int64{} // series -> its fire event's id
		for rows.Next() {
			var r, c, i string
			var id int64
			if err := rows.Scan(&r, &c, &i, &id); err != nil {
				rows.Close()
				return err
			}
			fireEvent[r+"/"+c+"/"+i] = id
			evalTransitioned(ctx)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var raising []compTransition
		for _, e := range fires {
			if _, ok := fireEvent[e.series()]; ok {
				raising = append(raising, e)
			}
		}
		alarms := map[string]string{} // component/dedup key -> alarm id
		var newAlarms []string        // "component/dedup" of those this round opened
		var rc, rsev, rmsg, rkey, rrule, robs []string
		var rev []int64
		for _, e := range raising {
			if e.r.Severity == "" {
				continue
			}
			rc, rsev, rmsg = append(rc, e.compID), append(rsev, e.r.Severity), append(rmsg, ruleMessage(e.r))
			rkey, rrule, robs = append(rkey, ruleDedupKey(e.r.ID, e.instance)), append(rrule, e.r.ID), append(robs, managerArray(e.s.managers))
			rev = append(rev, fireEvent[e.series()])
		}
		if len(rc) > 0 {
			rows, err := tx.Query(ctx, `insert into alarm (component_id, severity, message, dedup_key, raised_by_rule_id, upstream_component_ids, opening_event_id, correlation_version)
				select t.c, t.sev, t.msg, t.k, t.r, t.o::uuid[], t.ev, $8::bigint from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::uuid[], $6::text[], $7::bigint[]) as t(c, sev, msg, k, r, o, ev)
				on conflict (component_id, dedup_key) where cleared_at is null do nothing
				returning id::text, component_id::text, dedup_key`, rc, rsev, rmsg, rkey, rrule, robs, rev, p.rulesVersion())
			if err != nil {
				return alarmSeverityErr(fmt.Errorf("storage: raise %d rule alarms: %w", len(rc), err))
			}
			for rows.Next() {
				var id, c, k string
				if err := rows.Scan(&id, &c, &k); err != nil {
					rows.Close()
					return err
				}
				alarms[c+"/"+k] = id
				newAlarms = append(newAlarms, c+"/"+k)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return alarmSeverityErr(err)
			}
			if len(alarms) < len(rc) {
				// A raise that landed on an open alarm of its key: that one is the event's.
				rows, err := tx.Query(ctx, `select a.id::text, a.component_id::text, a.dedup_key from alarm a
					join unnest($1::uuid[], $2::text[]) as t(c, k) on a.component_id = t.c and a.dedup_key = t.k where a.cleared_at is null`, rc, rkey)
				if err != nil {
					return fmt.Errorf("storage: read the open alarms of %d raises: %w", len(rc), err)
				}
				for rows.Next() {
					var id, c, k string
					if err := rows.Scan(&id, &c, &k); err != nil {
						rows.Close()
						return err
					}
					if _, ok := alarms[c+"/"+k]; !ok {
						alarms[c+"/"+k] = id
					}
				}
				rows.Close()
				if err := rows.Err(); err != nil {
					return err
				}
			}
		}
		// The alarms this round opened, in the order the round raised them:
		// the one chooser judges them in that order once the ends are cleared.
		isNew := make(map[string]bool, len(newAlarms))
		for _, k := range newAlarms {
			isNew[k] = true
		}
		for _, e := range raising {
			k := e.compID + "/" + ruleDedupKey(e.r.ID, e.instance)
			if e.r.Severity == "" || !isNew[k] {
				continue
			}
			isNew[k] = false
			healthComps.add(ownerRef{ID: e.compID})
			notices = append(notices, alarmNotice{e.compID, alarms[k], TransitionRaised})
			opened = append(opened, alarms[k])
		}
		for _, e := range raising {
			alarmID := ""
			if e.r.Severity != "" {
				alarmID = alarms[e.compID+"/"+ruleDedupKey(e.r.ID, e.instance)]
			}
			events = append(events, compEvent{r: e.r, typ: e.r.FireEventType, compID: e.compID, instance: e.instance, alarmID: alarmID, s: e.s, id: fireEvent[e.series()]})
		}
	}

	// Ends: the firings deleted, the alarms the rules hold on them cleared.
	if len(ends) > 0 {
		rs, cs, is, why := make([]string, len(ends)), make([]string, len(ends)), make([]string, len(ends)), make([]string, len(ends))
		for i, e := range ends {
			rs[i], cs[i], is[i], why[i] = e.r.ID, e.compID, e.instance, e.cause.reason
		}
		rows, err := tx.Query(ctx, `delete from component_event_rule_firing f using unnest($1::uuid[], $2::uuid[], $3::text[]) as t(r, c, i)
			where f.rule_id = t.r and f.component_id = t.c and f.instance = t.i
			returning t.r::text, t.c::text, t.i`, rs, cs, is)
		if err != nil {
			return fmt.Errorf("storage: end %d rule firings: %w", len(ends), err)
		}
		deleted := map[string]bool{}
		for rows.Next() {
			var r, c, i string
			if err := rows.Scan(&r, &c, &i); err != nil {
				rows.Close()
				return err
			}
			deleted[r+"/"+c+"/"+i] = true
			evalTransitioned(ctx)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		type cleared struct {
			id, key string
			raised  string
		}
		clearedBy := map[string][]cleared{}
		rows, err = tx.Query(ctx, `update alarm a set cleared_at = now(), updated_at = now(), cleared_reason = nullif(t.reason, '')
			from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[]) as t(r, c, i, reason)
			where a.component_id = t.c and a.cleared_at is null and `+ruleAlarmOn("t.r", "t.i")+`
			returning a.id::text, a.dedup_key, t.r::text, t.c::text, t.i, a.raised_at::text`, rs, cs, is, why)
		if err != nil {
			return fmt.Errorf("storage: clear the alarms of %d rule series: %w", len(ends), err)
		}
		for rows.Next() {
			var c cleared
			var r, comp, i string
			if err := rows.Scan(&c.id, &c.key, &r, &comp, &i, &c.raised); err != nil {
				rows.Close()
				return err
			}
			k := r + "/" + comp + "/" + i
			clearedBy[k] = append(clearedBy[k], c)
			healthComps.add(ownerRef{ID: comp})
			notices = append(notices, alarmNotice{comp, c.id, TransitionCleared})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, e := range ends {
			cs := clearedBy[e.series()]
			// The alarm the clear event names: the uuid key's, else the earliest.
			slices.SortStableFunc(cs, func(a, b cleared) int {
				ak, bk := a.key == ruleDedupKey(e.r.ID, e.instance), b.key == ruleDedupKey(e.r.ID, e.instance)
				switch {
				case ak && !bk:
					return -1
				case bk && !ak:
					return 1
				}
				return compareStrings(a.raised, b.raised)
			})
			alarmID := ""
			if len(cs) > 0 {
				alarmID = cs[0].id
			}
			if deleted[e.series()] && e.r.ClearEventType != "" {
				events = append(events, compEvent{r: e.r, typ: e.r.ClearEventType, compID: e.compID, instance: e.instance, alarmID: alarmID, s: e.s, cause: e.cause, clearing: true})
			}
		}
	}

	// The events, before a cause is chosen, so choosing one can read them
	// (#4196).
	if err := writeRuleEvents(ctx, tx, events); err != nil {
		return err
	}
	// The round's raises are rooted together, and what they explain adopted,
	// by the one chooser (rootRoundTx): after the round's ends are cleared, so
	// an alarm that ends in the same round roots nothing, and before the
	// health recompute and the notifications, which read the roots.
	if _, err := p.rootRoundTx(ctx, tx, opened, true); err != nil {
		return err
	}
	if len(healthComps) > 0 {
		if err := p.recomputeChain(ctx, tx, healthComps.sorted(), nil, nil); err != nil {
			return err
		}
	}
	return p.queueBatchNotifications(ctx, tx, "component", notices)
}

// writeRuleEvents writes the round's events in one statement. A fire's
// type the writer ruling refuses is an error; a clear's is skipped.
func writeRuleEvents(ctx context.Context, tx pgx.Tx, events []compEvent) error {
	if len(events) == 0 {
		return nil
	}
	// Every row is held to its event type's writer class in one read. A type
	// the ruling refuses is an error for a fire; for a clear the firing and
	// its alarm still end, writing no event, so a rule stored with a clear
	// type the ruling now refuses can still be released or deleted.
	var all []string
	for _, e := range events {
		all = append(all, e.typ)
	}
	refused := map[string]bool{}
	if err := admitWrites(ctx, tx, writeEvent, gatewayWriter(writerclass.EventRule), admitEventTypes(all)); err != nil {
		if !errors.Is(err, ErrKeyWriterRefused) {
			return err
		}
		for _, t := range all {
			if _, done := refused[t]; done {
				continue
			}
			err := admitWrites(ctx, tx, writeEvent, gatewayWriter(writerclass.EventRule), admitEventTypes([]string{t}))
			if errors.Is(err, ErrKeyWriterRefused) {
				refused[t] = true
			} else if err != nil {
				return err
			}
		}
		for _, e := range events {
			if refused[e.typ] && !e.clearing {
				return ErrKeyWriterRefused
			}
		}
	}
	var types, insts, msgs, attrs, names, ids, alarms, comps []string
	var vers []int32
	var eids []int64
	for _, e := range events {
		if e.clearing && refused[e.typ] {
			continue
		}
		a := map[string]any{"rule": e.r.Name, "key": e.r.SampleKey}
		if e.s.ok {
			a["value"] = e.s.value
		}
		msg := ruleMessage(e.r)
		if e.cause.reason != "" {
			a["reason"], msg = e.cause.reason, e.cause.message
		}
		raw, err := json.Marshal(a)
		if err != nil {
			return fmt.Errorf("storage: rule %s event attributes: %w", e.r.Name, err)
		}
		comps, types, insts, msgs = append(comps, e.compID), append(types, e.typ), append(insts, e.instance), append(msgs, msg)
		attrs, names, ids, alarms = append(attrs, string(raw)), append(names, e.r.Name), append(ids, e.r.ID), append(alarms, e.alarmID)
		vers, eids = append(vers, int32(e.r.Version)), append(eids, e.id)
	}
	if len(types) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `insert into event (id, owner_kind, component_id, event_type_id, instance, origin, message, attributes,
			provenance, source, source_rule, source_rule_version, derived_by_rule_id, alarm_id)
		overriding system value
		select coalesce(nullif(x.eid, 0), `+nextEventIDSQL+`), 'component', x.c::uuid, et.id, x.inst, 'derived', x.msg, x.attrs::jsonb, 'observed', 'rule', x.rname, x.ver, x.rid::uuid, nullif(x.alarm, '')::uuid
		from unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::int[], $8::text[], $9::text[], $10::bigint[])
			with ordinality as x(c, etype, inst, msg, attrs, rname, ver, rid, alarm, eid, ord)
		left join (select id, name from event_type_in_effect() event_type) et on et.name = x.etype
		order by x.ord`, comps, types, insts, msgs, attrs, names, vers, ids, alarms, eids); err != nil {
		return fmt.Errorf("storage: write %d rule events: %w", len(types), err)
	}
	return nil
}

// ---- the system tier ----

// flushSystemTransitions writes the batch's system transitions set-based, a
// statement a table a round (#3447). A fire of a rule another rule explains is
// raised under its root (an open alarm of an explaining rule on a slot and
// member both name), found for the whole round in one statement, so its
// notifications are written suppressed; it sees what its system stepped
// before it, as the per-transition path did, because it opens a round of its
// own (sysRounds). A batch with no such fire is one round.
func (p *PG) flushSystemTransitions(ctx context.Context, tx pgx.Tx, tb *transitionBuffer) error {
	transitions := tb.sys
	// The firings already there that changed managers, before any round ends
	// one (#3633).
	if err := writeSystemManagers(ctx, tx, tb.sysSets); err != nil {
		return err
	}
	if len(transitions) == 0 {
		return nil
	}
	// The names some rule explains, read once for the batch and only when it
	// raises an alarm: the raises that look for a root.
	var explained map[string]bool
	for _, e := range transitions {
		if e.fire && e.r.Severity != "" {
			var err error
			if explained, err = explainedRuleNames(ctx, tx); err != nil {
				return err
			}
			break
		}
	}
	healthSys := refSet{}
	var notices []alarmNotice
	for _, round := range sysRounds(transitions, explained) {
		if err := p.writeSystemRound(ctx, tx, round, explained, healthSys, &notices); err != nil {
			return err
		}
	}
	// The health of the systems moved, once for the batch, then the
	// notifications, which read the alarms as the batch left them.
	if len(healthSys) > 0 {
		if err := p.recomputeChain(ctx, tx, nil, healthSys.sorted(), nil); err != nil {
			return err
		}
	}
	return p.queueBatchNotifications(ctx, tx, "system", notices)
}

// sysRounds splits transitions into the rounds they are written in. A raise that
// looks for its root (its rule is in explained) must see every transition its
// system stepped before it, so it opens a new round of its system's transitions,
// unless it is the system's first; every other transition goes in its system's
// current round. Round k is each system's k-th, so a batch with no such raise
// is one round.
func sysRounds(transitions []sysTransition, explained map[string]bool) [][]sysTransition {
	var out [][]sysTransition
	round := map[string]int{}
	seen := map[string]bool{}
	for _, e := range transitions {
		n := round[e.sys]
		if seen[e.sys] && e.fire && e.r.Severity != "" && explained[e.r.Name] {
			n++
			round[e.sys] = n
		}
		seen[e.sys] = true
		for len(out) <= n {
			out = append(out, nil)
		}
		out[n] = append(out[n], e)
	}
	return out
}

// rootAsk is one alarm looking for its root: on a system, of a rule (by
// name), with its identity there, naming these slots and members. fire is the
// criteria the rule fires on there.
type rootAsk struct {
	system, rule, identity, fire string
	slots                        []AlarmSlot
}

// whole is whether the alarm is about the system as a whole, not one member
// its rule read: its members' faults at any effect explain it.
func (a rootAsk) whole() bool { return a.identity == "" }

// systemAlarmRoots is the root of each ask, in one statement a kind, by the
// one chooser (correlate.ChooseSystem, #3656): its failing members' roots
// first, then the open alarms of the rules that explain its rule, on a slot
// and member both name. "" for none. Each ask is answered from the rows as
// they stand, so a set of asks never names one another's roots as an ask at
// a time would; a caller writing them is lifted after
// (correlateSystemAlarmsMany), or asks for one alarm a system (a round).
// opened are the alarms the asker has just opened, which it asks for (#4196):
// they stand in the table already and none is another's cause, as when an alarm
// was opened after its root was chosen.
func systemAlarmRoots(ctx context.Context, q querier, asks []rootAsk, opened []string) ([]string, error) {
	roots := make([]string, len(asks))
	if len(asks) == 0 {
		return roots, nil
	}
	members, err := failingMemberRoots(ctx, q, asks, textArray(opened))
	if err != nil {
		return nil, err
	}
	offered, err := explainingOffers(ctx, q, asks, textArray(opened))
	if err != nil {
		return nil, err
	}
	for i := range asks {
		roots[i], _ = correlate.ChooseSystem(members[i], offered[i])
	}
	return roots, nil
}

// askArgs spreads asks over the arrays the root reads bind: one row an ask
// (its index, system, rule and whether it is about the whole system), and one row a slot it names (its index,
// slot and member, "" for none).
func askArgs(asks []rootAsk) (fi []int32, fs, fn []string, fw []bool, si []int32, sn, sc []string) {
	fi, fs, fn, fw = make([]int32, len(asks)), make([]string, len(asks)), make([]string, len(asks)), make([]bool, len(asks))
	for i, a := range asks {
		fi[i], fs[i], fn[i], fw[i] = int32(i), a.system, a.rule, a.whole()
		for _, sl := range a.slots {
			si, sn, sc = append(si, int32(i)), append(sn, sl.Slot), append(sc, sl.member())
		}
	}
	return fi, fs, fn, fw, si, sn, sc
}

// failingMemberRoots is, for each ask, the roots of its failing members
// (#3656): each member it names offers the root each alarm behind its fault
// stands under while it is an unpromoted caused alarm, or the alarm itself,
// with whether that root is outside the ask's system. For an alarm about the
// whole system those are the member's open alarms at its strongest health
// effect (#3696), so a degraded member explains a degraded system; for a rule
// that read the member on its own, its outage-level alarms alone. A root that has cleared is still
// offered until the member's alarm is promoted, as the member's own health
// still names it (componentHealthCauses), so the two read one cause. Outside is not on the
// system, a member of it (in a slot or not), a system inside it at any
// depth, or a member of one of those. An alarm in opened offers nothing.
func failingMemberRoots(ctx context.Context, q querier, asks []rootAsk, opened []string) ([][]correlate.MemberRoot, error) {
	out := make([][]correlate.MemberRoot, len(asks))
	fi, fs, _, fw, si, _, sc := askArgs(asks)
	// A member's alarm is not why a service lists the system no more
	// (rules.FiresOnListing), so those asks offer no member.
	for i, a := range asks {
		if rules.FiresOnListing(a.fire) {
			for j, n := range si {
				if n == int32(i) {
					sc[j] = ""
				}
			}
		}
	}
	if !slices.ContainsFunc(sc, func(c string) bool { return c != "" }) {
		return out, nil
	}
	rows, err := q.Query(ctx, `with recursive ask as (select * from unnest($1::int[], $2::uuid[], $5::boolean[]) as f(i, s, whole)),
		inside(i, id) as (
			select i, s from ask
			union
			select inside.i, c.id from inside join system c on c.parent_id = inside.id
		),
		member as (select distinct t.i, t.comp::uuid as comp, ask.whole from unnest($3::int[], $4::text[]) as t(i, comp) join ask on ask.i = t.i where t.comp <> '')
		select distinct m.i, ro.id::text, ro.raised_at,
			not exists (select 1 from inside where inside.i = m.i and (ro.system_id = inside.id
				or ro.component_id in (select sm.upstream_component_id from membership_relationship sm
					where sm.downstream_system_id = inside.id and sm.upstream_component_id is not null)))
		from member m
		-- a component's alarm, or a child system's (#3657)
		join alarm a on (a.component_id = m.comp or a.system_id = m.comp) and a.cleared_at is null and a.id <> all($6::uuid[])
		join severity_level l on l.name = a.severity and (l.health_effect = 'outage'
			or (m.whole and l.health_effect = 'degraded' and not exists (select 1 from alarm o
				join severity_level ol on ol.name = o.severity and ol.health_effect = 'outage'
				where (o.component_id = m.comp or o.system_id = m.comp) and o.cleared_at is null and o.id <> all($6::uuid[]))))
		left join alarm r on r.id = a.root_alarm_id and a.promoted_at is null
		join alarm ro on ro.id = coalesce(r.id, a.id)`, fi, fs, si, sc, fw, opened)
	if err != nil {
		return nil, fmt.Errorf("storage: failing member roots of %d alarms: %w", len(asks), err)
	}
	defer rows.Close()
	for rows.Next() {
		var i int32
		var m correlate.MemberRoot
		if err := rows.Scan(&i, &m.ID, &m.Since, &m.Outside); err != nil {
			return nil, err
		}
		out[i] = append(out[i], m)
	}
	return out, rows.Err()
}

// explainingOffers is, for each ask, the open alarms of the rules that
// explain its rule, on a slot and member both name, each with its own root
// while that root is open and it is unpromoted. An alarm in opened offers nothing.
func explainingOffers(ctx context.Context, q querier, asks []rootAsk, opened []string) ([][]correlate.Alarm, error) {
	offered := make([][]correlate.Alarm, len(asks))
	fi, fs, fn, _, si, sn, sc := askArgs(asks)
	rows, err := q.Query(ctx, `select distinct f.i, a.id::text, a.raised_at,
			coalesce(case when a.promoted_at is null and ra.cleared_at is null then ra.id::text end, '')
		from unnest($1::int[], $2::uuid[], $3::text[]) as f(i, s, n)
		join alarm a on a.system_id = f.s and a.cleared_at is null and a.id <> all($7::uuid[])
		left join alarm ra on ra.id = a.root_alarm_id
		join system_event_rule sr on sr.id = a.system_event_rule_id and f.n = any(sr.explains)
		join alarm_slot x on x.alarm_id = a.id
		join unnest($4::int[], $5::text[], $6::text[]) as t(i, slot, comp) on t.i = f.i and t.slot = x.slot_name and nullif(t.comp, '')::uuid = coalesce(x.component_id, x.child_system_id)`,
		fi, fs, fn, si, sn, sc, opened)
	if err != nil {
		return nil, fmt.Errorf("storage: explaining roots of %d alarms: %w", len(asks), err)
	}
	defer rows.Close()
	for rows.Next() {
		var i int32
		var a correlate.Alarm
		if err := rows.Scan(&i, &a.ID, &a.Since, &a.Root); err != nil {
			return nil, err
		}
		offered[i] = append(offered[i], a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: explaining roots of %d alarms: %w", len(asks), err)
	}
	return offered, nil
}

// systemAlarmOpensSQL is when a system rule's alarm opens, over a row t
// with its system s and input time at (#3656): at the newest input
// change its rule read, capped at the wall clock (clock_timestamp, not the
// transaction's start, which a batch that waited on a lock is long past).
// The floor applies after the cap, so it never opens before
// the system's last alarm change, or the newest change on the
// system that made its rules read something new: its creation, a component
// joining it, a slot assignment, an override, a declaration of one of its
// slots, a member's alarm clearing (which can move a choice's active
// alternate), or someone's write that took one of those away or changed what
// its rules ask (recordSystemChanges, #3697).
// With no input time known it opens now. Its root is chosen after it is
// written, and rootOpenedSystemAlarms holds it to open no earlier than that.
const systemAlarmOpensSQL = `greatest(least(clock_timestamp(), coalesce(t.at, clock_timestamp())),
		(select max(greatest(o.raised_at, o.cleared_at)) from alarm o where o.system_id = t.s),
		(select greatest(sy.created_at,
			(select max(sm.created_at) from membership_relationship sm where sm.downstream_system_id = sy.id and sm.upstream_component_id is not null),
			(select max(sa.created_at) from slot_fill sa where sa.system_id = sy.id),
			(select max(so.updated_at) from system_slot_override so where so.system_id = sy.id),
			(select max(sl.updated_at) from system_slot sl where sl.system_id = sy.id or sl.standard_id = sy.standard_id),
			(select max(ma.cleared_at) from membership_relationship sm join alarm ma on ma.component_id = sm.upstream_component_id
				where sm.downstream_system_id = sy.id and sm.upstream_component_id is not null),
			(select ch.changed_at from system_event_rule_change ch where ch.system_id = sy.id))
		 from system sy where sy.id = t.s))`

// inputTime is a fire's input time for systemAlarmOpensSQL, nil when none
// is known.
func inputTime(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}

// writeSystemRound writes one round of system transitions, a statement a
// table: the firings, the alarms and their slots, their fire events, the root
// of each explained raise (chosen once its event is written, #4196), then the
// ended firings, the cleared alarms and their clear events. It adds
// the systems whose alarms moved to healthSys, and their transitions to
// notices, for the batch to recompute and announce.
func (p *PG) writeSystemRound(ctx context.Context, tx pgx.Tx, transitions []sysTransition, explained map[string]bool, healthSys refSet, notices *[]alarmNotice) error {
	var fires []sysTransition
	for _, e := range transitions {
		if e.fire && e.r.Severity != "" {
			fires = append(fires, e)
		}
	}
	var events []sysEvent

	var all []sysTransition
	for _, e := range transitions {
		if e.fire {
			all = append(all, e)
		}
	}
	if len(all) > 0 {
		rs, ss, is, obs := make([]string, len(all)), make([]string, len(all)), make([]string, len(all)), make([]string, len(all))
		for i, e := range all {
			rs[i], ss[i], is[i], obs[i] = e.r.ID, e.sys, e.identity, managerArray(e.managers)
		}
		// Each firing draws the id of its fire event, which its alarm names
		// before the event is written (#4196).
		rows, err := tx.Query(ctx, `insert into system_event_rule_firing (rule_id, system_id, identity, upstream_component_ids, fire_event_id)
			select t.r, t.s, t.i, t.o::uuid[], `+nextEventIDSQL+` from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[]) as t(r, s, i, o)
			on conflict do nothing
			returning rule_id::text, system_id::text, identity, fire_event_id`, rs, ss, is, obs)
		if err != nil {
			return fmt.Errorf("storage: record %d rule firings: %w", len(all), err)
		}
		fireEvent := map[string]int64{} // system/dedup -> its fire event's id
		for rows.Next() {
			var r, s, i string
			var id int64
			if err := rows.Scan(&r, &s, &i, &id); err != nil {
				rows.Close()
				return err
			}
			fireEvent[s+"/"+standardRuleDedup(r, i)] = id
			evalTransitioned(ctx)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("storage: record %d rule firings: %w", len(all), err)
		}
		alarms := map[string]string{}  // system/dedup -> alarm id
		openedBy := map[string]int64{} // alarm id -> its opening event's id
		var sc, ssev, smsg, skey, srule, sobs []string
		var sat []*time.Time
		var sev []int64
		slotOf := map[string][]AlarmSlot{}
		for _, e := range fires {
			key := standardRuleDedup(e.r.ID, e.identity)
			sc, ssev, smsg, skey, srule = append(sc, e.sys), append(ssev, e.r.Severity), append(smsg, standardRuleMessage(*e.r)), append(skey, key), append(srule, e.r.ID)
			sat = append(sat, inputTime(e.at))
			sobs = append(sobs, managerArray(e.managers))
			sev = append(sev, fireEvent[e.sys+"/"+key])
			slotOf[e.sys+"/"+key] = e.slots
		}
		if len(sc) > 0 {
			rows, err := tx.Query(ctx, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, system_event_rule_id, raised_at, upstream_component_ids, opening_event_id)
				select 'system', t.s, t.sev, t.msg, t.k, t.r, `+systemAlarmOpensSQL+`, t.o::uuid[], coalesce(nullif(t.ev, 0), `+nextEventIDSQL+`)
				from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::uuid[], $6::timestamptz[], $7::text[], $8::bigint[]) as t(s, sev, msg, k, r, at, o, ev)
				on conflict (system_id, dedup_key) where cleared_at is null and system_id is not null do nothing
				returning id::text, system_id::text, dedup_key, opening_event_id`, sc, ssev, smsg, skey, srule, sat, sobs, sev)
			if err != nil {
				return alarmSeverityErr(fmt.Errorf("storage: raise %d system alarms: %w", len(sc), err))
			}
			var sa, sn, sco []string
			var sk []bool
			for rows.Next() {
				var id, s, k string
				var ev int64
				if err := rows.Scan(&id, &s, &k, &ev); err != nil {
					rows.Close()
					return err
				}
				alarms[s+"/"+k], openedBy[id] = id, ev
				a, n, c, kc := alarmSlotArgs(id, slotOf[s+"/"+k])
				sa, sn, sco, sk = append(sa, a...), append(sn, n...), append(sco, c...), append(sk, kc...)
				healthSys.add(ownerRef{ID: s})
				*notices = append(*notices, alarmNotice{s, id, TransitionRaised})
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return alarmSeverityErr(err)
			}
			if len(alarms) < len(sc) {
				rows, err := tx.Query(ctx, `select a.id::text, a.system_id::text, a.dedup_key from alarm a
					join unnest($1::uuid[], $2::text[]) as t(s, k) on a.system_id = t.s and a.dedup_key = t.k where a.cleared_at is null`, sc, skey)
				if err != nil {
					return fmt.Errorf("storage: read the open alarms of %d raises: %w", len(sc), err)
				}
				for rows.Next() {
					var id, s, k string
					if err := rows.Scan(&id, &s, &k); err != nil {
						rows.Close()
						return err
					}
					if _, ok := alarms[s+"/"+k]; !ok {
						alarms[s+"/"+k] = id
					}
				}
				rows.Close()
				if err := rows.Err(); err != nil {
					return err
				}
			}
			if len(sa) > 0 {
				if _, err := tx.Exec(ctx, insertAlarmSlotsSQL, sa, sn, sco, sk); err != nil {
					return fmt.Errorf("storage: name the slots of %d alarms: %w", len(sa), err)
				}
			}
		}
		for _, e := range all {
			k := e.sys + "/" + standardRuleDedup(e.r.ID, e.identity)
			ev := sysEvent{r: e.r, typ: e.r.FireEventType, sys: e.sys, members: e.members, id: fireEvent[k]}
			if e.r.Severity != "" {
				ev.alarmID = alarms[k]
				if id, ok := openedBy[ev.alarmID]; ok {
					ev.id, ev.opens = id, true
				}
			}
			events = append(events, ev)
		}
		// The fire events, then the causes: choosing one can read them (#4196).
		if err := writeSystemRuleEvents(ctx, tx, events); err != nil {
			return err
		}
		events = nil
		// The raises look for their roots, one statement a kind for the
		// round (a round names each system once): a failing member's root,
		// then an explaining rule's alarm (#3656). Only an alarm this round
		// opened asks: one already open keeps its own.
		var asks []rootAsk
		var opened []string
		for _, e := range fires {
			id := alarms[e.sys+"/"+standardRuleDedup(e.r.ID, e.identity)]
			if _, ok := openedBy[id]; ok {
				asks, opened = append(asks, rootAsk{e.sys, e.r.Name, e.identity, e.r.FireCriteria, e.slots}), append(opened, id)
			}
		}
		roots, err := systemAlarmRoots(ctx, tx, asks, opened)
		if err != nil {
			return err
		}
		if err := rootOpenedSystemAlarms(ctx, tx, opened, roots); err != nil {
			return err
		}
	}

	var ends []sysTransition
	for _, e := range transitions {
		if !e.fire {
			ends = append(ends, e)
		}
	}
	if len(ends) > 0 {
		var dr, ds, di []string
		for _, e := range ends {
			if e.firing {
				dr, ds, di = append(dr, e.r.ID), append(ds, e.sys), append(di, e.identity)
			}
		}
		fromAlarm := map[string]bool{}
		deleted := map[string]bool{}
		if len(dr) > 0 {
			rows, err := tx.Query(ctx, `delete from system_event_rule_firing f using unnest($1::uuid[], $2::uuid[], $3::text[]) as t(r, s, i)
				where f.rule_id = t.r and f.system_id = t.s and f.identity = t.i
				returning t.r::text, t.s::text, t.i, f.from_alarm`, dr, ds, di)
			if err != nil {
				return fmt.Errorf("storage: end %d rule firings: %w", len(dr), err)
			}
			for rows.Next() {
				var r, s, i string
				var from bool
				if err := rows.Scan(&r, &s, &i, &from); err != nil {
					rows.Close()
					return err
				}
				deleted[r+"/"+s+"/"+i], fromAlarm[r+"/"+s+"/"+i] = true, from
				evalTransitioned(ctx)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		var ca, creason []string
		sysOf := map[string]string{}
		for _, e := range ends {
			if e.alarmID != "" {
				ca, creason = append(ca, e.alarmID), append(creason, e.reason)
				sysOf[e.alarmID] = e.sys
			}
		}
		if len(ca) > 0 {
			rows, err := tx.Query(ctx, `update alarm a set cleared_at = now(), updated_at = now(), cleared_reason = nullif(t.reason, '')
				from unnest($1::uuid[], $2::text[]) as t(id, reason)
				where a.id = t.id and a.cleared_at is null
				returning a.id::text, a.system_id::text`, ca, creason)
			if err != nil {
				return fmt.Errorf("storage: clear %d system alarms: %w", len(ca), err)
			}
			for rows.Next() {
				var id, s string
				if err := rows.Scan(&id, &s); err != nil {
					rows.Close()
					return err
				}
				healthSys.add(ownerRef{ID: s})
				*notices = append(*notices, alarmNotice{s, id, TransitionCleared})
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		for _, e := range ends {
			k := e.r.ID + "/" + e.sys + "/" + e.identity
			if !e.firing || !deleted[k] || fromAlarm[k] || e.r.ClearEventType == "" {
				continue
			}
			reason := e.reason
			if reason == ClearReasonResolved {
				reason = ""
			}
			events = append(events, sysEvent{r: e.r, typ: e.r.ClearEventType, sys: e.sys, alarmID: e.alarmID, members: e.members, reason: reason})
		}
	}

	return writeSystemRuleEvents(ctx, tx, events)
}

// sysEvent is a system rule's event to write.
type sysEvent struct {
	r       *SystemEventRule
	typ     string
	sys     string
	alarmID string
	members map[string]string
	reason  string
	// strict makes a type the writer ruling refuses an error; a batch's events
	// are not (admittedEvent): the firing and the alarm still move.
	strict bool
	// opens is a fire event that opens alarmID: a type the ruling refuses is
	// then written as rule-fired, since the alarm has an event all the same.
	opens bool
	id    int64 // drawn with the firing it starts, 0 to draw one
}

// rootOpenedSystemAlarms points each alarm just opened at the root chosen for
// it ("" for none), and has it open no earlier than its root did. It writes
// nothing when nothing roots any of them.
func rootOpenedSystemAlarms(ctx context.Context, tx pgx.Tx, opened, roots []string) error {
	var ids, to []string
	for i, root := range roots {
		if root != "" {
			ids, to = append(ids, opened[i]), append(to, root)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `update alarm a set root_alarm_id = r.id, raised_at = greatest(a.raised_at, r.raised_at)
		from unnest($1::uuid[], $2::uuid[]) as t(id, root) join alarm r on r.id = t.root where a.id = t.id`, ids, to); err != nil {
		return fmt.Errorf("storage: root %d system alarms: %w", len(ids), err)
	}
	return nil
}

// writeSystemRuleEvents writes system rule events in one statement, each
// held to its event type's writer class.
func writeSystemRuleEvents(ctx context.Context, tx pgx.Tx, events []sysEvent) error {
	if len(events) == 0 {
		return nil
	}
	var all []string
	for _, e := range events {
		all = append(all, e.typ)
	}
	refused := map[string]bool{}
	if err := admitWrites(ctx, tx, writeEvent, gatewayWriter(writerclass.EventRule), admitEventTypes(all)); err != nil {
		if !errors.Is(err, ErrKeyWriterRefused) {
			return err
		}
		for _, t := range all {
			if _, done := refused[t]; done {
				continue
			}
			err := admitWrites(ctx, tx, writeEvent, gatewayWriter(writerclass.EventRule), admitEventTypes([]string{t}))
			if errors.Is(err, ErrKeyWriterRefused) {
				refused[t] = true
			} else if err != nil {
				return err
			}
		}
		for _, e := range events {
			if refused[e.typ] && e.strict {
				return ErrKeyWriterRefused
			}
		}
	}
	var ss, ts, ms, as, alarms, rnames []string
	var eids []int64
	for _, e := range events {
		if refused[e.typ] {
			if !e.opens {
				continue
			}
			e.typ = genericFireEvent
		}
		a := map[string]any{"rule": e.r.Name, "rule_id": e.r.ID}
		if e.members != nil {
			a["slots"] = e.members
		}
		if e.reason != "" {
			a["reason"] = e.reason
		}
		raw, err := json.Marshal(a)
		if err != nil {
			return fmt.Errorf("storage: rule %s event attributes: %w", e.r.Name, err)
		}
		ss, ts, ms, as = append(ss, e.sys), append(ts, e.typ), append(ms, standardRuleMessage(*e.r)), append(as, string(raw))
		rnames, alarms, eids = append(rnames, e.r.Name), append(alarms, e.alarmID), append(eids, e.id)
	}
	if len(ts) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `insert into event (id, owner_kind, system_id, event_type_id, instance, origin, message, attributes,
			provenance, source, source_rule, alarm_id)
		overriding system value
		select coalesce(nullif(x.eid, 0), `+nextEventIDSQL+`), 'system', x.s::uuid, et.id, '', 'derived', x.msg, x.attrs::jsonb, 'observed', 'rule', x.rname, nullif(x.alarm, '')::uuid
		from unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::bigint[]) with ordinality as x(s, etype, msg, attrs, rname, alarm, eid, ord)
		left join (select id, name from event_type_in_effect() event_type) et on et.name = x.etype
		order by x.ord`, ss, ts, ms, as, rnames, alarms, eids); err != nil {
		return fmt.Errorf("storage: write %d rule events: %w", len(ts), err)
	}
	return nil
}
