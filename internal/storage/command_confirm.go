package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// What confirms a command (#4335, #4348). A reading confirms it only when it
// was taken after the command ran, and arrives inside its settle window. Two
// machines' clocks never decide the order. The outpost that ran the command
// sends, with each reading, the ids of the commands it had run before the
// reading started, so a reading of its own says which side of the run it is on.
// Any other reading (another outpost's, a push to the server, one from an
// outpost that sends no ids) counts once the run is reported: it must arrive
// after the report, by the server's clock.
//
// Nothing settles before the report. A listed reading that arrives first is
// kept on the command (confirmed_at), and the report settles it. A push or
// another outpost's reading cannot list the command, and may be sent only once,
// so one that arrives first is kept too (changed_by), but only when it changed
// the value to the intended one after the server handed the command out. A value
// that matched already says nothing. Those are the only writes a reading costs,
// at most once each for a command unless its value goes back and forth.

// commandReading is one observed value a batch carried, changed or not, as a
// command waiting on it is judged by.
type commandReading struct {
	ownerKind, arc, key, instance, source string
	metric                                bool
	value                                 json.RawMessage
	at                                    time.Time
	// outpost is the outpost that took it, empty for one pushed to the server.
	outpost string
	// ran is the commands that outpost had run before it took the reading.
	ran []int64
	// managedBy is the managing component that reported it, if one did.
	managedBy string
	// table says it is a row of a complete table read, the only read that
	// meets a settle delay.
	table bool
}

// openCommand is an issued command a reading may confirm.
type openCommand struct {
	id                          int64
	ownerKind, arc, key, series string
	metric                      bool
	issued                      time.Time
	window                      int
	gate                        settleGate
	sent                        *time.Time
	ran                         *time.Time
	listedBy                    string
	confirmed                   bool
	// dataType is the target property's, which its observed text is read by.
	dataType string
	intended json.RawMessage
}

// reads reports whether the command is judged on the reading's series
// (commandSeriesSQL). Pure.
func (c openCommand) reads(r commandReading) bool {
	if c.ownerKind != r.ownerKind || c.arc != r.arc || c.key != r.key || c.metric != r.metric {
		return false
	}
	if c.series == "" {
		return true
	}
	if via, instance, ok := routedSeries(c.series); ok {
		return r.instance == instance && (r.managedBy == "" || r.managedBy == via)
	}
	instance, source := observerSeries(c.series)
	return r.instance == instance && (source == "" || source == r.source)
}

// takenAfterRun reports whether the reading, arriving now, is known to have
// been taken after the command ran. Pure.
func (c openCommand) takenAfterRun(r commandReading, now time.Time) bool {
	if slices.Contains(r.ran, c.id) {
		return true
	}
	if c.ran == nil || c.ran.After(now) {
		return false
	}
	// The outpost that ran it would have listed it.
	return c.listedBy == "" || c.listedBy != r.outpost
}

// matchedBy reports whether the reading, arriving now, shows what the command
// asked for, whether or not it was taken after the run. Its through value is
// asked of the store (throughSeen). Pure.
func (c openCommand) matchedBy(r commandReading, now time.Time) bool {
	if !c.reads(r) || !sameValue(observedValue(r.value, c.dataType), c.intended) || !insideWindow(c.issued, c.window, now) {
		return false
	}
	if c.gate.After != nil && (!r.table || now.Before(c.issued.Add(time.Duration(*c.gate.After)*time.Second))) {
		return false
	}
	return true
}

// undone reports whether a later reading in the batch, of the series reading i
// is of, shows another value. A command with a through value (a reboot) is not
// done on it: the on of [on, off] was read before the outlet went off. Pure.
func (c openCommand) undone(readings []commandReading, i int) bool {
	return slices.ContainsFunc(readings[i+1:], func(r commandReading) bool {
		return c.reads(r) && r.instance == readings[i].instance && r.source == readings[i].source &&
			!sameValue(observedValue(r.value, c.dataType), c.intended)
	})
}

// confirming is the first reading that confirms the command, and the first that
// would but for the run not being reported before the batch began; -1 for
// none. Pure.
func (c openCommand) confirming(readings []commandReading, now time.Time) (confirmed, unreported int) {
	confirmed, unreported = -1, -1
	for i, r := range readings {
		if !c.matchedBy(r, now) || (c.gate.through() && c.undone(readings, i)) {
			continue
		}
		if c.takenAfterRun(r, now) {
			return i, unreported
		}
		if (c.ran == nil || c.ran.After(now)) && unreported < 0 {
			unreported = i
		}
	}
	return confirmed, unreported
}

// cycled reports whether reading i of a command with a through value (a reboot)
// follows, in its own batch, one of its series that showed another value. The
// value it comes back to is the one it had, so only the way there shows a
// change. Pure.
func (c openCommand) cycled(readings []commandReading, i int) bool {
	return c.gate.through() && slices.ContainsFunc(readings[:i], func(r commandReading) bool {
		return c.reads(r) && r.instance == readings[i].instance && r.source == readings[i].source &&
			!sameValue(observedValue(r.value, c.dataType), c.intended)
	})
}

// batchReadings is what a batch read of the keys commands target, taken before
// its rows are written, and which commands it changes the value of.
type batchReadings struct {
	readings []commandReading
	now      time.Time
	// changes is, by command, that the value it is judged on did not match
	// before this batch, though the server had handed the command out by then.
	changes map[int64]bool
	// waiting is whether any command was open. One issued since cannot have run
	// before these readings were sent.
	waiting bool
}

// readBeforeLanding reads the commands waiting on the batch's keys, and the
// value each is judged on, before the batch's rows replace it. The caller holds
// the locks its rows take, so no other batch changes a property in between.
func (p *PG) readBeforeLanding(ctx context.Context, q txQuerier, readings []commandReading) (batchReadings, error) {
	b := batchReadings{readings: readings, changes: map[int64]bool{}}
	if len(readings) == 0 {
		return b, nil
	}
	var err error
	if b.now, err = dbNow(ctx, q); err != nil {
		return b, err
	}
	open, err := openCommandsOn(ctx, q, readings)
	if err != nil {
		return b, err
	}
	b.waiting = len(open) > 0
	for _, c := range open {
		if _, unreported := c.confirming(readings, b.now); unreported < 0 || c.sent == nil || c.sent.After(b.now) {
			continue
		}
		held, err := p.judgedObservation(ctx, q, c.target(), c.ownerKind, c.arc, c.series, c.intent(), newObservationReads())
		if err != nil {
			return b, err
		}
		b.changes[c.id] = held == nil || !sameValue(held.Value, c.intended)
	}
	return b, nil
}

// target is the command's target, as the reads of it name one. Pure.
func (c openCommand) target() *CommandType {
	if c.metric {
		return &CommandType{TargetMetricType: c.key}
	}
	return &CommandType{TargetPropertyType: c.key}
}

// intent is the value the command asked for, when it was issued. Pure.
func (c openCommand) intent() *CurrentValue {
	return &CurrentValue{Value: c.intended, TS: c.issued}
}

func newObservationReads() *observationReads {
	return &observationReads{on: map[string]*CurrentValue{}}
}

// lockedRun is a command's report as its locked row holds it.
type lockedRun struct {
	reported bool
	// unlisted is a report by an outpost that sends no ids.
	unlisted bool
	listedBy string
}

// lockRun locks the command's row and reads its report, which may have
// committed since the batch began. That report could not see the value this
// batch was landing. If the report comes second it waits for the lock, and then
// sees the value.
func lockRun(ctx context.Context, q querier, id int64) (r lockedRun, open bool, err error) {
	err = q.QueryRow(ctx, `select executed_at is not null, executed_at is not null and run_listed_by is null, coalesce(run_listed_by, '')
		from command where id = $1 and status = 'issued' for update`, id).Scan(&r.reported, &r.unlisted, &r.listedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("storage: lock command %d: %w", id, err)
	}
	return r, true, nil
}

// observedValue reads an observed property's stored text as the typed value a
// command intends: observedValueExpr's rule, for a reading not yet stored. Pure.
func observedValue(stored json.RawMessage, dataType string) json.RawMessage {
	var text string
	if (dataType != "bool" && dataType != "json") || json.Unmarshal(stored, &text) != nil {
		return stored
	}
	typed := text == "true" || text == "false"
	if dataType == "json" {
		typed = text != "null" && json.Valid([]byte(text))
	}
	if !typed {
		return stored
	}
	return json.RawMessage(text)
}

// insideWindow reports whether at is before a settle window closes. Pure.
func insideWindow(issued time.Time, window int, at time.Time) bool {
	return at.Before(issued.Add(time.Duration(window) * time.Second))
}

// confirmCommands settles the issued commands the batch's readings confirm. It
// runs once a batch, after its rows and table reads are down, and only when a
// command was waiting on one of its keys (readBeforeLanding).
func (p *PG) confirmCommands(ctx context.Context, q txQuerier, b batchReadings) error {
	if !b.waiting {
		return nil
	}
	readings, now := b.readings, b.now
	open, err := openCommandsOn(ctx, q, readings)
	if err != nil {
		return err
	}
	for _, c := range open {
		if c.confirmed && c.ran == nil {
			continue
		}
		i, unreported := c.confirming(readings, now)
		early := false
		if i < 0 {
			if unreported < 0 {
				continue
			}
			i = unreported
			run, open, err := lockRun(ctx, q, c.id)
			if err != nil {
				return err
			}
			// An older outpost's report that came meanwhile settles on any
			// value that matches. Otherwise the reading must have changed the
			// value, and not come from the outpost that reported the run.
			if !open {
				continue
			}
			if !run.unlisted {
				changed, handedOut := b.changes[c.id]
				if !handedOut || (!changed && !c.cycled(readings, i)) || (run.reported && run.listedBy == readings[i].outpost) {
					continue
				}
				early = !run.reported
			}
		}
		if c.gate.through() && !c.metric {
			instance, _ := observerSeries(c.series)
			seen, err := throughSeen(ctx, q, &CommandType{TargetPropertyType: c.key}, c.ownerKind, c.arc, instance, c.gate.Through, c.id)
			if err != nil {
				return err
			}
			if !seen {
				continue
			}
		}
		if early {
			// Who changed it is kept, for the report to judge (settleOnReport):
			// which outpost ran the command is known only then.
			if _, err := q.Exec(ctx, `update command set changed_by = $2 where id = $1`, c.id, readings[i].outpost); err != nil {
				return fmt.Errorf("storage: keep the change to command %d's target: %w", c.id, err)
			}
			continue
		}
		// The row lock orders this against the report: whichever comes second
		// sees the other's stamp.
		at, err := p.confirmedTime(ctx, q, c, readings[i], now)
		if err != nil {
			return err
		}
		var ran *time.Time
		err = q.QueryRow(ctx, `update command set confirmed_at = $2 where id = $1 and status = 'issued' returning executed_at`, c.id, at).Scan(&ran)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("storage: confirm command %d: %w", c.id, err)
		}
		if ran == nil {
			continue
		}
		// A report that committed while this batch landed is dated after now,
		// and a command does not settle before it ran.
		settled := now
		if ran.After(settled) {
			settled = *ran
		}
		if err := recordOutcome(ctx, q, c.id, confirmedOutcome(c.intended, at), settled); err != nil {
			return err
		}
	}
	return nil
}

// confirmedTime is the time a command shows for the value that confirmed it:
// the stored row's by observedAsOf's rule (#4242), or the reading's own when a
// later one in its batch already replaced it.
func (p *PG) confirmedTime(ctx context.Context, q querier, c openCommand, r commandReading, now time.Time) (time.Time, error) {
	ct := c.target()
	stored, err := p.judgedObservation(ctx, q, ct, c.ownerKind, c.arc, c.series, c.intent(), newObservationReads())
	if err != nil {
		return time.Time{}, err
	}
	if stored == nil || !sameValue(stored.Value, c.intended) {
		if r.at.IsZero() || r.at.After(now) {
			return now, nil
		}
		return r.at, nil
	}
	if stored, err = observedAsOf(ctx, q, ct, c.ownerKind, c.arc, c.id, c.issued, now, stored); err != nil {
		return time.Time{}, err
	}
	return stored.TS, nil
}

// confirmedOutcome is a command settled by a reading of its intended value,
// shown at at (confirmedTime).
func confirmedOutcome(intended json.RawMessage, at time.Time) settlementOutcome {
	return settlementOutcome{status: "settled", by: SettledByObservation, observed: &CurrentValue{Value: intended, TS: at},
		reason: fmt.Sprintf("observed %s, the intended value", valueText(intended))}
}

// openCommandsSQL is the issued commands of the owners $1 that set one of the
// keys $2 and whose settle window is still open.
const openCommandsSQL = `select c.id, c.owner_kind, coalesce(case when c.relationship_type = 'connection' then c.via_component_id end,
			c.component_id, c.system_id, c.location_id, c.outpost_id)::text,
		coalesce(pt.name, mt.name), mt.id is not null, ` + commandSeriesSQL + `, c.ts, ct.settle_window_seconds,
		c.settle_after_seconds, c.settle_through, c.first_dispatched_at, c.executed_at, coalesce(c.run_listed_by, ''), c.confirmed_at is not null, coalesce(pt.data_type, ''),
		(select ` + declaredCurrentExpr + ` from property i where i.command_id = c.id order by i.id desc limit 1),
		(select d.value from metric_declared d where d.command_id = c.id order by d.id desc limit 1)
	from command c join command_type ct on ct.id = c.command_type_id
	left join property_type pt on pt.id = ct.target_property_type_id
	left join metric_type mt on mt.id = ct.target_metric_type_id
	where c.status = 'issued'
	  and (c.component_id = any($1::uuid[]) or c.system_id = any($1::uuid[]) or c.location_id = any($1::uuid[]) or c.outpost_id = any($1::uuid[])
		or (c.via_component_id = any($1::uuid[]) and c.relationship_type = 'connection'))
	  and coalesce(pt.name, mt.name) = any($2::text[])
	  and c.ts + make_interval(secs => ct.settle_window_seconds) > now()
	order by c.id`

func openCommandsOn(ctx context.Context, q querier, readings []commandReading) ([]openCommand, error) {
	var arcs, keys []string
	for _, r := range readings {
		arcs, keys = append(arcs, r.arc), append(keys, r.key)
	}
	slices.Sort(arcs)
	slices.Sort(keys)
	rows, err := q.Query(ctx, openCommandsSQL, slices.Compact(arcs), slices.Compact(keys))
	if err != nil {
		return nil, fmt.Errorf("storage: commands awaiting a reading: %w", err)
	}
	defer rows.Close()
	var out []openCommand
	for rows.Next() {
		var c openCommand
		var property []byte
		var metric *float64
		if err := rows.Scan(&c.id, &c.ownerKind, &c.arc, &c.key, &c.metric, &c.series, &c.issued, &c.window,
			&c.gate.After, &c.gate.Through, &c.sent, &c.ran, &c.listedBy, &c.confirmed, &c.dataType, &property, &metric); err != nil {
			return nil, fmt.Errorf("storage: commands awaiting a reading: %w", err)
		}
		switch {
		case metric != nil:
			c.intended = json.RawMessage(strconv.FormatFloat(*metric, 'g', -1, 64))
		case len(property) > 0:
			c.intended = copyRaw(property)
		default:
			continue // nothing to observe: its report decides it
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// readingsOf is the readings of one writer's rows whose key some command type
// targets; read holds what they share.
func (p *PG) readingsOf(ctx context.Context, q txQuerier, w KeyWriter, props []PropertySampleWrite, metrics []MetricSampleWrite, read commandReading, table *TableReadWrite) ([]commandReading, error) {
	if len(props)+len(metrics) == 0 {
		return nil, nil
	}
	targeted, err := commandTargetedProperties(ctx, q)
	if err != nil {
		return nil, err
	}
	read.managedBy = managedByID(w)
	var out []commandReading
	add := func(kind, owner, key, instance, source string, value json.RawMessage, ts time.Time, metric bool) error {
		if !targeted[key] || kind == ownerRecord {
			return nil
		}
		arc, err := p.ownerArcValue(ctx, q, kind, owner)
		if err != nil {
			return err
		}
		r := read
		r.ownerKind, r.arc, r.key, r.instance, r.source, r.value, r.at, r.metric = kind, arc, key, instance, source, value, ts, metric
		if table != nil && slices.Contains(table.Instances, instance) {
			r.table = true
			// A row's own time may be when its value last changed.
			if !table.ReadAt.IsZero() {
				r.at = table.ReadAt
			}
		}
		out = append(out, r)
		return nil
	}
	for _, s := range cleanPropertyWrites(props) {
		if s.judgedBare() {
			value, _ := json.Marshal(s.Value)
			if err := add(s.OwnerKind, s.OwnerID, s.Key, s.Instance, s.Source, value, s.TS, false); err != nil {
				return nil, err
			}
		}
	}
	for _, s := range cleanMetricWrites(metrics) {
		if s.judgedBare() {
			if err := add(s.OwnerKind, s.OwnerID, s.Key, s.Instance, s.Source, json.RawMessage(strconv.FormatFloat(s.Value, 'g', -1, 64)), s.TS, true); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// batchReadingsOf is readBeforeLanding over what an ingest batch is about to
// land: every group it admitted, and what its services reported about others.
func (p *PG) batchReadingsOf(ctx context.Context, bt *batchTx, outpost string, groups []landGroup) (batchReadings, error) {
	var all []commandReading
	for _, g := range groups {
		read := commandReading{outpost: outpost, ran: g.CommandsRun}
		own, err := p.readingsOf(ctx, bt, g.Writer, g.Properties, g.Metrics, read, g.TableRead)
		if err != nil {
			return batchReadings{}, err
		}
		all = append(all, own...)
		if f := g.Fanned; f != nil {
			fanned, err := p.readingsOf(ctx, bt, f.Writer, f.Properties, f.Metrics, read, nil)
			if err != nil {
				return batchReadings{}, err
			}
			all = append(all, fanned...)
		}
	}
	return p.readBeforeLanding(ctx, bt, all)
}

// confirmingWrite is one writer's rows written outside an ingest batch, and
// the commands they confirm.
func (p *PG) confirmingWrite(ctx context.Context, q txQuerier, w KeyWriter, props []PropertySampleWrite, metrics []MetricSampleWrite, write func() error) error {
	readings, err := p.readingsOf(ctx, q, w, props, metrics, commandReading{}, nil)
	if err != nil {
		return err
	}
	b, err := p.readBeforeLanding(ctx, q, readings)
	if err != nil {
		return err
	}
	if err := write(); err != nil {
		return err
	}
	return p.confirmCommands(ctx, q, b)
}
