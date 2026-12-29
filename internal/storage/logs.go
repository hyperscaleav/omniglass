package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/logline"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/tail"
	"github.com/jackc/pgx/v5"
)

// LogLineWrite is one raw log line to persist (ADR-0066): untyped arrival, about
// a component or, for a line a service reports, a system (#3772). The binding
// stays explicit (OwnerKind + OwnerID) so a caller that carries another owner
// is refused by name (reject-not-project) instead of silently projected onto
// one; an outpost's self-logs are OutpostLogWrite rows on outpost_log, not
// this. Severity and facility are the
// retention/routing axes (empty is stored as NULL so the partial indexes stay
// tight); Attributes and Labels are freeform jsonb, nil when absent. A log
// line is not an event: no catalog gate.
type LogLineWrite struct {
	OwnerKind     string
	OwnerID       string
	Instance      string
	Source        string
	Severity      string
	Facility      string
	Message       string
	Attributes    []byte
	Labels        []byte
	CorrelationID string
	TS            time.Time
	// UpstreamID is the component the line came through (#3739): set on a
	// line the ingest placed on what its record is about, empty on a line a
	// component reported itself. A system's line always names one.
	UpstreamID string
	// Record is the record of UpstreamID the line names, nil for none. With no
	// link the record is the line's owner (OwnerKind 'record').
	Record *RecordRef
}

// OutpostLogWrite is one of an outpost's own log lines to persist: the self-log lane
// (ADR-0066) after the #589 split gave it an origin-true table. Outpost addresses
// the emitting outpost by name (or user uuid); the payload columns mirror
// LogLineWrite, minus the arc a single-origin table does not need and minus
// Instance, which only a component's device output discriminates.
type OutpostLogWrite struct {
	Outpost       string
	Source        string
	Severity      string
	Facility      string
	Message       string
	Attributes    []byte
	Labels        []byte
	CorrelationID string
	TS            time.Time
}

// LogLine is a stored log row (read side), shared by the component and outpost
// reads: both lanes store the same payload shape, only the table differs.
// Severity, Facility, and CorrelationID come back "" when NULL; Instance stays
// "" on an outpost row (outpost_log has no instance column).
type LogLine struct {
	ID int64
	TS time.Time
	// Component is the writing component's NAME, populated by the
	// system-scoped read (#793) where one list mixes writers; the
	// single-component read leaves it empty.
	Component     string
	Instance      string
	Source        string
	Severity      string
	Facility      string
	Message       string
	Attributes    []byte
	Labels        []byte
	CorrelationID string
	// ReceivedAt is when the server received a component's line (#1145),
	// beside TS, the time the line claims; nil on an outpost row and on a line
	// stored before the column existed.
	ReceivedAt *time.Time
	// UpstreamID and Upstream name the component the line came through
	// (#3739): its id and its current name. Empty for a line its component
	// reported itself, and the name is empty for a component since deleted.
	// UpstreamThrough is how that component relates to the line's component
	// (manages, schedules), empty when no relationship holds the pair.
	UpstreamID      string
	Upstream        string
	UpstreamThrough string
	// ComponentID is the component the line is about, on the reads that mix
	// several (a managing component's reported lines).
	ComponentID string
	// SystemID is the system the line is about, on those reads: Component is
	// then the system's name and ComponentID is empty.
	SystemID string
}

// logUpstreamCols reads the component a line came through, the three
// trailing columns the log reads scan into LogLine.UpstreamID, Upstream and
// UpstreamThrough. The name is a lookup on the id, so a rename shows at once;
// the relationship is read only for a line that has an upstream component.
var logUpstreamCols = `coalesce(log_line.upstream_component_id::text, ''),
	coalesce((select c.name from component c where c.id = log_line.upstream_component_id), ''),
	case when log_line.upstream_component_id is null then '' else ` +
	upstreamThroughSQL("log_line.upstream_component_id", "log_line.component_id", "log_line.system_id") + ` end`

// logArrival is when a component's line arrived, the axis its reads window
// and order on (#1145): the time a line claims may come from its payload, so
// a component whose clock reset would otherwise log into the past, out of
// every window; a line stored before received_at was kept falls back to its
// own time. The expression matches the (component_id, arrival) index.
const logArrival = "coalesce(log_line.received_at, log_line.ts)"

// LogFilter narrows a component or system log read (#1145): Severity is a
// threshold on the canonical set (that level and every more severe one; a
// line with no severity is left out), Source an exact channel. Empty fields
// filter nothing.
type LogFilter struct {
	Severity string
	Source   string
	// Text is a case-insensitive substring of the message (#2437).
	Text string
	// Unlinked adds, on a service's own page, the lines it reported about
	// records with no link. They are what the unmatched list shows, so only for
	// someone who may update the service.
	Unlinked bool
}

// ErrUnknownSeverity is a filter naming a severity outside the canonical set.
var ErrUnknownSeverity = errors.New("storage: unknown severity")

// where renders the filter as SQL conditions over log_line, appending its
// arguments after args (the query's own).
func (f LogFilter) where(args []any) (string, []any, error) {
	cond := ""
	if f.Severity != "" {
		levels, ok := logline.AtLeast(f.Severity)
		if !ok {
			return "", nil, fmt.Errorf("%w %q: want one of %s", ErrUnknownSeverity, f.Severity, strings.Join(logline.Levels(), ", "))
		}
		args = append(args, levels)
		cond += fmt.Sprintf(" and log_line.severity = any($%d)", len(args))
	}
	if f.Source != "" {
		args = append(args, f.Source)
		cond += fmt.Sprintf(" and log_line.source = $%d", len(args))
	}
	if f.Text != "" {
		args = append(args, f.Text)
		cond += fmt.Sprintf(" and strpos(lower(log_line.message), lower($%d)) > 0", len(args))
	}
	return cond, args, nil
}

// InsertLogLines writes raw log rows in one transaction. A binding carrying
// any other owner is refused loudly (logLineOwner), and a named error here
// beats a NULL tripping the check opaquely.
// Mirrors InsertEvents, minus the event_type catalog lookup: the log lane is
// untyped.
func (p *PG) InsertLogLines(ctx context.Context, lines []LogLineWrite) error {
	if len(lines) == 0 {
		return nil
	}
	return p.sampleWrite(ctx, "insert log lines", func(ctx context.Context, tx pgx.Tx) error { return p.writeLogLines(ctx, tx, lines) })
}

// writeLogLines is the log-line write path, in the caller's
// transaction: InsertLogLines' own, or an ingest batch's (LandBatch). The
// lines land in one statement, in their order (#1582).
func (p *PG) writeLogLines(ctx context.Context, tx pgx.Tx, lines []LogLineWrite) error {
	if len(lines) == 0 {
		return nil
	}
	n := len(lines)
	clock := sampleClock{q: tx}
	ts := make([]time.Time, n)
	arcs, systems := make([]string, n), make([]string, n)
	owners := make([]string, n)
	instances := make([]string, n)
	sources := make([]string, n)
	messages := make([]string, n)
	upstreams, records := make([]string, n), make([]string, n)
	sevs, facs, attrs, labels, corrs := make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n)
	for i, l := range lines {
		upstreams[i], records[i] = l.UpstreamID, l.Record.id()
		if err := logLineOwner(l); err != nil {
			return err
		}
		ts[i] = l.TS
		if ts[i].IsZero() {
			ts[i] = time.Now().UTC()
		}
		if l.Record != nil {
			var err error
			if ts[i], err = clock.cap(ctx, "", l.Record, ts[i]); err != nil {
				return err
			}
		}
		arc, err := p.ownerArcValue(ctx, tx, l.OwnerKind, l.OwnerID)
		if err != nil {
			return fmt.Errorf("storage: log line %s: %w", l.OwnerID, err)
		}
		switch l.OwnerKind {
		case "component":
			arcs[i], owners[i] = arc, arc
		case "system":
			systems[i], owners[i] = arc, arc
		}
		// Every writer's line is held here to what the lane shares (#1145):
		// the severity on RFC 5424's canonical set (a word the table does not
		// know kept as severity_raw), the message and attributes within
		// their caps. The gateway is the one write path, so no writer can
		// land a stray word a retention window by severity would miss.
		// A NUL anywhere is replaced first: Postgres text and jsonb refuse it,
		// and one refused line would fail the batch it rode in.
		severity, attributes := logline.Normalize(logline.Clean(l.Severity), logline.CleanAttributes(l.Attributes))
		message, attributes := logline.Cap(logline.Clean(l.Message), attributes)
		sev, fac, corr, attr, label := nullableLogFields(severity, logline.Clean(l.Facility), logline.Clean(l.CorrelationID), attributes, logline.CleanAttributes(l.Labels))
		sevs[i], facs[i], corrs[i], attrs[i], labels[i] = textOrNull(sev), textOrNull(fac), textOrNull(corr), textOrNull(attr), textOrNull(label)
		instances[i], sources[i], messages[i] = logline.Clean(l.Instance), logline.Clean(l.Source), message
	}
	// Each row's id is drawn in its own CTE row beside its ordinal and the
	// insert writes that id, so the ids come back paired with the batch's
	// order by construction, not by trusting the sequence to follow the
	// insert's row order (the pattern InsertEvents uses).
	rows, err := tx.Query(ctx, `with u as (
			select * from unnest($1::timestamptz[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[], $10::text[], $11::text[], $12::text[], $13::text[])
				with ordinality as u(ts, arc, instance, source, severity, facility, message, attributes, labels, correlation_id, upstream, record, system, ord)
		), a as (
			select u.ord, nextval(pg_get_serial_sequence('log_line', 'id')) as id from u
		), ins as (
			insert into log_line (id, ts, component_id, instance, source, severity, facility, message, attributes, labels, correlation_id, upstream_component_id, record_id, system_id)
			overriding system value
			select a.id, u.ts, nullif(u.arc, '')::uuid, u.instance, u.source, u.severity, u.facility, u.message, u.attributes::jsonb, u.labels::jsonb, u.correlation_id,
				nullif(u.upstream, '')::uuid, nullif(u.record, '')::uuid, nullif(u.system, '')::uuid
			from u join a on a.ord = u.ord
			returning id, received_at
		)
		select a.id, ins.received_at from a join ins on ins.id = a.id order by a.ord`,
		ts, arcs, instances, sources, sevs, facs, messages, attrs, labels, corrs, upstreams, records, systems)
	type landedLine struct {
		id       int64
		received time.Time
	}
	var landed []landedLine
	if err == nil {
		landed, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (landedLine, error) {
			var l landedLine
			return l, r.Scan(&l.id, &l.received)
		})
	}
	if err != nil {
		return fmt.Errorf("storage: insert log lines %s: %w", logOwners(lines), err)
	}
	if len(landed) != n {
		return fmt.Errorf("storage: insert log lines: %d rows landed for a batch of %d", len(landed), n)
	}
	for i, l := range landed {
		landedRows(ctx, tail.Row{Lane: tail.LaneLog, OwnerKind: lines[i].OwnerKind, OwnerID: owners[i], Instance: instances[i], TS: ts[i],
			ID: l.id, ReceivedAt: l.received, Message: messages[i], Severity: nullText(sevs[i]), Facility: nullText(facs[i]), Channel: sources[i],
			Attributes: nullJSON(attrs[i]), UpstreamID: upstreams[i]})
	}
	return nil
}

// logLineOwner refuses a line about something that keeps no log: anything but
// a component, a record, or a system a service reported on.
func logLineOwner(l LogLineWrite) error {
	if l.OwnerKind == "component" || l.OwnerKind == ownerRecord || (l.OwnerKind == "system" && l.UpstreamID != "") {
		return nil
	}
	return fmt.Errorf("storage: log line %s: a log line is about a component or, when a service reports it, a system (#3772), refusing owner_kind %q (an outpost's self-logs land in outpost_log)", l.OwnerID, l.OwnerKind)
}

// nullText is a nullable text column's value, "" for NULL.
func nullText(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// nullJSON is a nullable jsonb column's value, nil for NULL.
func nullJSON(s *string) []byte {
	if s == nil {
		return nil
	}
	return []byte(*s)
}

// logOwners names the distinct owners of lines, in their order, for an
// error.
func logOwners(lines []LogLineWrite) string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lines {
		if !seen[l.OwnerID] {
			seen[l.OwnerID] = true
			out = append(out, l.OwnerID)
		}
	}
	return strings.Join(out, ", ")
}

// textOrNull is a nullableLogFields value as a text array element: nil is
// SQL NULL.
func textOrNull(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}

// InsertOutpostLogs writes an outpost's own log rows in one transaction: the self-log
// sink (ADR-0066) on outpost_log. Mirrors InsertLogLines minus the arc; the outpost
// is resolved to its user_id so an unknown outpost is a named error rather
// than an FK violation.
func (p *PG) InsertOutpostLogs(ctx context.Context, lines []OutpostLogWrite) error {
	if len(lines) == 0 {
		return nil
	}
	return p.sampleWrite(ctx, "insert outpost logs", func(ctx context.Context, tx pgx.Tx) error { return p.writeOutpostLogs(ctx, tx, lines) })
}

// writeOutpostLogs is the outpost self-log write path, in the caller's
// transaction: InsertOutpostLogs' own, or an ingest batch's (LandBatch). The
// lines land in one statement, in their order.
func (p *PG) writeOutpostLogs(ctx context.Context, tx pgx.Tx, lines []OutpostLogWrite) error {
	lines = cleanOutpostLogWrites(lines)
	if len(lines) == 0 {
		return nil
	}
	n := len(lines)
	ts := make([]time.Time, n)
	pids := make([]string, n)
	sources := make([]string, n)
	messages := make([]string, n)
	sevs, facs, attrs, labels, corrs := make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n)
	var outposts []string
	for i, l := range lines {
		ts[i] = l.TS
		if ts[i].IsZero() {
			ts[i] = time.Now().UTC()
		}
		pid, err := p.ownerArcValue(ctx, tx, "outpost", l.Outpost)
		if err != nil {
			return fmt.Errorf("storage: outpost log %s: %w", l.Outpost, err)
		}
		pids[i] = pid
		if len(outposts) == 0 || outposts[len(outposts)-1] != l.Outpost {
			outposts = append(outposts, l.Outpost)
		}
		// The severity on the canonical set, as a component's line is (#417): a
		// word the table does not know is kept as severity_raw, so a retention
		// window by severity never meets a stray word.
		severity, attributes := logline.Normalize(l.Severity, l.Attributes)
		sev, fac, corr, attr, label := nullableLogFields(severity, l.Facility, l.CorrelationID, attributes, l.Labels)
		sevs[i], facs[i], corrs[i], attrs[i], labels[i] = textOrNull(sev), textOrNull(fac), textOrNull(corr), textOrNull(attr), textOrNull(label)
		sources[i], messages[i] = l.Source, l.Message
	}
	if _, err := tx.Exec(ctx, `insert into outpost_log (ts, outpost_id, source, severity, facility, message, attributes, labels, correlation_id)
		select u.ts, u.outpost_id::uuid, u.source, u.severity, u.facility, u.message, u.attributes::jsonb, u.labels::jsonb, u.correlation_id
		from unnest($1::timestamptz[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[])
			with ordinality as u(ts, outpost_id, source, severity, facility, message, attributes, labels, correlation_id, ord)
		order by u.ord`,
		ts, pids, sources, sevs, facs, messages, attrs, labels, corrs); err != nil {
		return fmt.Errorf("storage: insert outpost logs %s: %w", strings.Join(outposts, ", "), err)
	}
	return nil
}

// nullableLogFields maps the empty-means-absent log columns to their stored
// form: "" becomes NULL (the partial indexes only cover set rows) and the
// jsonb payloads ride as raw JSON text so pgx does not encode a []byte as
// bytea. Shared by both log sinks so the two lanes cannot drift.
func nullableLogFields(severity, facility, correlationID string, attributes, labelsIn []byte) (sev, fac, corr, attrs, labels any) {
	if severity != "" {
		sev = severity
	}
	if facility != "" {
		fac = facility
	}
	if correlationID != "" {
		corr = correlationID
	}
	if len(attributes) > 0 {
		attrs = string(attributes)
	}
	if len(labelsIn) > 0 {
		labels = string(labelsIn)
	}
	return sev, fac, corr, attrs, labels
}

// ownLinesSQL is the log lines on a component's own page ($1): those about it,
// and with unlinked those it reported about a record with no subject, which
// have no other page to show on (LogFilter.Unlinked).
//
// Each is a range of an index of its own, newest first. rest is what follows
// each one's where, so a page puts its order and its limit there: read as one
// list, all of both would be sorted to show the first few.
func ownLinesSQL(unlinked bool, rest string) string {
	about := `(select * from log_line where component_id = $1::uuid` + rest + `)`
	if !unlinked {
		return about
	}
	return `(` + about + `
		union all (select * from log_line where upstream_component_id = $1::uuid and num_nonnulls(component_id, system_id) = 0` + rest + `))`
}

// ListComponentLogs returns a component's raw log lines newest-first, inside
// window (counted back from the DATABASE's clock, tsSince, #719), capped at
// limit and narrowed by filter (#1145). Mirrors ListComponentEvents.
// componentRef is resolved once (name or uuid, ADR-0062); an unknown component
// folds into the same nil-no-error empty result the old inline subquery's
// silent no-match gave.
func (p *PG) ListComponentLogs(ctx context.Context, componentRef string, rng HistoryRange, limit int, filter LogFilter) ([]LogLine, error) {
	c, err := scopedByName(ctx, p.pool, componentConfig, componentRef)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	bound, args := rng.predicate(logArrival, c.ID, limit)
	cond, args, err := filter.where(args)
	if err != nil {
		return nil, err
	}
	page := ` order by ` + logArrival + ` desc, id desc limit $2`
	rows, err := p.pool.Query(ctx, `
		select id, ts, instance, source,
			coalesce(severity, ''), coalesce(facility, ''), message, attributes, labels, coalesce(correlation_id, ''), received_at, `+logUpstreamCols+`
		from `+ownLinesSQL(filter.Unlinked, " and "+bound+cond+page)+` log_line`+page, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list logs %s: %w", componentRef, err)
	}
	defer rows.Close()

	var out []LogLine
	for rows.Next() {
		var l LogLine
		if err := rows.Scan(&l.ID, &l.TS, &l.Instance, &l.Source, &l.Severity, &l.Facility, &l.Message, &l.Attributes, &l.Labels, &l.CorrelationID, &l.ReceivedAt, &l.UpstreamID, &l.Upstream, &l.UpstreamThrough); err != nil {
			return nil, fmt.Errorf("storage: scan log %s: %w", componentRef, err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate logs %s: %w", componentRef, err)
	}
	return out, nil
}

// ListComponentLogSources lists the channels a component's lines inside
// window arrived on (#1145), the source filter's facet, sorted. unlinked is
// LogFilter's.
func (p *PG) ListComponentLogSources(ctx context.Context, componentRef string, rng HistoryRange, unlinked bool) ([]string, error) {
	c, err := scopedByName(ctx, p.pool, componentConfig, componentRef)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	bound, args := rng.predicate(logArrival, c.ID)
	return p.logSources(ctx, `
		select distinct source from `+ownLinesSQL(unlinked, " and source <> '' and "+bound)+` log_line
		order by source limit 50`, args)
}

// logSources reads a distinct-source query.
func (p *PG) logSources(ctx context.Context, sql string, args []any) ([]string, error) {
	rows, err := p.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list log sources: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// ListOutpostLogs returns an outpost's own log lines newest-first, inside window
// (counted back from the DATABASE's clock, tsSince, #719), capped at limit: the self-logs an outpost ships back over the ingest lane (ADR-0066),
// read from outpost_log since the #589 split. Instance stays "" (an outpost log has
// none); the row shape is otherwise the component read's, which is what lets
// the API serve both panels through one body mapper.
func (p *PG) ListOutpostLogs(ctx context.Context, outpostName string, rng HistoryRange, limit int) ([]LogLine, error) {
	bound, args := rng.predicate("ts", outpostName, limit)
	rows, err := p.pool.Query(ctx, fmt.Sprintf(`
		select id, ts, '' as instance, source,
			coalesce(severity, ''), coalesce(facility, ''), message, attributes, labels, coalesce(correlation_id, '')
		from outpost_log
		where outpost_id = (select user_id from outpost where name = $1) and %s
		order by ts desc
		limit $2`, bound), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list outpost logs %s: %w", outpostName, err)
	}
	defer rows.Close()

	var out []LogLine
	for rows.Next() {
		var l LogLine
		if err := rows.Scan(&l.ID, &l.TS, &l.Instance, &l.Source, &l.Severity, &l.Facility, &l.Message, &l.Attributes, &l.Labels, &l.CorrelationID); err != nil {
			return nil, fmt.Errorf("storage: scan outpost log %s: %w", outpostName, err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate outpost logs %s: %w", outpostName, err)
	}
	return out, nil
}

// systemLinesSQL is the log lines on a system's page ($1): those about it, and
// those about the members pred admits (#793).
//
// Each is a range of an index of its own, newest first, as ownLinesSQL's are.
// rest is what follows each one's where.
func systemLinesSQL(pred, rest string) string {
	return `((select * from log_line where system_id = $1::uuid` + rest + `)
		union all (select * from log_line where log_line.component_id in (select m.upstream_component_id from membership_relationship m
			where m.downstream_system_id = $1::uuid and m.upstream_component_id is not null) and ` + pred + rest + `))`
}

// ListSystemLogs returns the system's own lines and its members' raw lines
// merged newest first (#793, #3772), each member's line naming the component
// that wrote it: the system's own name no component. compRead, the caller's
// component:read set, decides which members' lines it names (#3040), injected
// into the query as ListSystemEvents does.
func (p *PG) ListSystemLogs(ctx context.Context, systemID string, rng HistoryRange, limit int, filter LogFilter, compRead scope.Set) ([]LogLine, error) {
	if err := checkScopeWiring(compRead, "component"); err != nil {
		return nil, err
	}
	bound, args := rng.predicate(logArrival, systemID, limit)
	cond, args, err := filter.where(args)
	if err != nil {
		return nil, err
	}
	f := newReadFilter(componentTable, compRead, len(args)+1)
	args = append(args, f.Args...)
	page := ` order by ` + logArrival + ` desc, id desc limit $2`
	rows, err := p.pool.Query(ctx, f.With+`
		select log_line.id, ts,
			coalesce((select c.name from component c where c.id = log_line.component_id), ''),
			instance, source,
			coalesce(severity, ''), coalesce(facility, ''), message, attributes, labels, coalesce(correlation_id, ''), received_at, `+logUpstreamCols+`
		from `+systemLinesSQL(f.Pred("log_line.component_id"), " and "+bound+cond+page)+` log_line`+page, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list system logs %s: %w", systemID, err)
	}
	defer rows.Close()
	var out []LogLine
	for rows.Next() {
		var l LogLine
		if err := rows.Scan(&l.ID, &l.TS, &l.Component, &l.Instance, &l.Source, &l.Severity, &l.Facility, &l.Message, &l.Attributes, &l.Labels, &l.CorrelationID, &l.ReceivedAt, &l.UpstreamID, &l.Upstream, &l.UpstreamThrough); err != nil {
			return nil, fmt.Errorf("storage: scan system log line: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ListSystemLogSources lists the channels the lines ListSystemLogs would show
// inside window arrived on (#1145), sorted, so a member outside the caller's
// component:read does not show its channel names (#3040).
func (p *PG) ListSystemLogSources(ctx context.Context, systemID string, rng HistoryRange, compRead scope.Set) ([]string, error) {
	if err := checkScopeWiring(compRead, "component"); err != nil {
		return nil, err
	}
	bound, args := rng.predicate(logArrival, systemID)
	f := newReadFilter(componentTable, compRead, len(args)+1)
	args = append(args, f.Args...)
	return p.logSources(ctx, f.With+`
		select distinct source from `+systemLinesSQL(f.Pred("log_line.component_id"), " and source <> '' and "+bound)+` log_line
		order by source limit 50`, args)
}
