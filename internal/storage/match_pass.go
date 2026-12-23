package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"

	"github.com/hyperscaleav/omniglass/internal/match"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/jackc/pgx/v5"
)

// The matching pass (#3760): it links each record a service reports to the
// component or system its driver's match lines say it is. It runs after the
// landing and never inside it, over what changed since it last ran
// (match_due), in sets and by value: a record is never compared with every
// component. A match writes no audit row, since no person made it; the
// relationship says it was made by match, and by which line.
//
// The match scope is the safety line. Whoever holds a service's token chooses
// every field of the records it sends, so where they may land is decided by
// where the service is and by nothing it says: inMatchScopeSQL is in the
// query that finds candidates, and again in the one that writes the link.
//
// The pass reads by key. Where it joins the rows it has to a table that grows
// with the fleet, or with the links the pass itself makes, it joins a lateral
// subquery that cannot be merged into the join (one with offset 0, or one that
// locks its rows), so Postgres can only look each row up by its index. Left
// to choose, it may scan the whole table instead, from statistics that a pass
// making thousands of links leaves out of date, and a pass of many rounds
// would then read the table once a round: more each round as the list grows.

// What the pass found for a record.
const (
	// MatchMatched is a record linked to what its driver's match says it is.
	MatchMatched = "matched"
	// MatchNoField is a record that says none of the fields a line compares.
	MatchNoField = "no_field"
	// MatchNone is nothing in scope with the record's value.
	MatchNone = "none"
	// MatchSeveral is more than one: never guessed between.
	MatchSeveral = "several"
	// MatchDisagrees is one, which says two different values of itself.
	MatchDisagrees = "disagrees"
	// MatchUnlinked is one, which a person took this record off.
	MatchUnlinked = "unlinked"
	// MatchShared is one, which another record of the same service also
	// matches or is linked to: several records, so neither links.
	MatchShared = "shared"
	// MatchNoLocation is a service inside another component, neither of them
	// with a location: it matches nothing.
	MatchNoLocation = "no_location"
	// MatchLoop is one component, which already manages the service through
	// some chain: managing it back would close a loop, which a person is
	// refused too.
	MatchLoop = "loop"
	// MatchTyped is one, found only by a value someone typed or pushed, or
	// read through an endpoint someone set up, who is not known to be able to
	// make the link by hand (#3889): it waits for someone who can.
	MatchTyped = "typed"
)

const (
	// matchMarksAtOnce is how many marks one round reads.
	matchMarksAtOnce = 1000
	// matchRoundsMost bounds the rounds of one pass: a device that links lets
	// its system link in the next round, and no chain is near this long.
	matchRoundsMost = 50
	// matchCandidatesKept is how many candidates a record remembers; it counts
	// them all.
	matchCandidatesKept = 20
)

// matchRoundFault, when set, fails each round that reads records of the
// services it returns an error for. Only a test sets it.
var matchRoundFault atomic.Pointer[func(services []string) error]

// MatchResult is what one pass did: how many records it looked at and how
// many it linked.
type MatchResult struct{ Looked, Linked, SetAside int }

// MatchRecords runs the matching pass until nothing is due. It reads the
// marks no round has failed on first, then one round of those set aside whose
// time has come, so a mark that fails never holds up the rest.
func (p *PG) MatchRecords(ctx context.Context) (MatchResult, error) {
	var out MatchResult
	for range matchRoundsMost {
		ids, err := p.nextMarks(ctx)
		if err != nil {
			return out, err
		}
		if len(ids) == 0 {
			break
		}
		if err := p.matchMarks(ctx, ids, &out); err != nil {
			return out, err
		}
	}
	return out, nil
}

// nextMarks is the next round's marks: those no round has failed on, else
// the set-aside ones whose time has come, fewer at a time the more often
// they failed. None is nothing due.
func (p *PG) nextMarks(ctx context.Context) ([]int64, error) {
	read := func(sql string, args ...any) ([]int64, error) {
		rows, err := p.pool.Query(ctx, sql, args...)
		if err != nil {
			return nil, fmt.Errorf("storage: read what is due a match: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return nil, fmt.Errorf("storage: read what is due a match: %w", err)
		}
		return ids, nil
	}
	if err := p.splitBroadMarks(ctx); err != nil {
		return nil, err
	}
	ids, err := read(`select id from match_due where tries = 0 order by id limit $1`, matchMarksAtOnce)
	if err != nil || len(ids) > 0 {
		return ids, err
	}
	var tries *int
	var refill bool
	if err := p.pool.QueryRow(ctx, `select (select min(tries) from match_due where tries > 0 and held_until <= now()),
		exists (select 1 from match_key where not refilled)`).Scan(&tries, &refill); err != nil {
		return nil, fmt.Errorf("storage: whether a record is due a match: %w", err)
	}
	if tries != nil {
		return read(`select id from match_due where tries = $1 and held_until <= now() order by id limit $2`, *tries, max(1, matchMarksAtOnce>>min(*tries, 30)))
	}
	if refill {
		// A driver saved a moment ago still has values to read.
		_, _, err := p.matchRound(ctx, nil)
		return nil, err
	}
	return nil, nil
}

// splitBroadMarks splits each mark that names every service (a location
// moved), or every record of one service (it moved, or its driver changed),
// into a mark for each record it covers. Such a mark is one mark however many
// records it covers, so a round that could not finish it could never be split
// smaller, and would be set aside again and again. What else a mark names, a
// component, a system or a value, is kept as a mark of its own.
func (p *PG) splitBroadMarks(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, `
		with broad as materialized (
			delete from match_due where key_id is null and (service_id is not null
				or (component_id is null and system_id is null and field_key_id is null))
			returning service_id, component_id, system_id, field_key_id, said_value
		), rest as (
			insert into match_due (component_id, system_id, field_key_id, said_value)
			select component_id, system_id, field_key_id, said_value from broad
			where component_id is not null or system_id is not null or field_key_id is not null
		)
		insert into match_due (service_id, key_id, value)
		select s.service_id, s.key_id, s.value from service_record s
		where s.service_id in (select service_id from broad where service_id is not null)
			or exists (select 1 from broad where service_id is null and component_id is null and system_id is null and field_key_id is null)
		order by 1, 2, 3`); err != nil {
		return fmt.Errorf("storage: split what is due a match by record: %w", err)
	}
	return nil
}

// matchMarks runs one round over marks. A round that fails is split in two
// and each half run again, until the marks that fail it are found; those are
// set aside, said in the log, and tried again later in smaller rounds. A pass
// out of time stops, leaving its marks as they were.
func (p *PG) matchMarks(ctx context.Context, marks []int64, out *MatchResult) error {
	r, roundErr := p.matchRoundRetried(ctx, marks)
	if roundErr == nil {
		out.Looked += r.Looked
		out.Linked += r.Linked
		return nil
	}
	if ctx.Err() != nil {
		return roundErr
	}
	if len(marks) > 1 {
		half := len(marks) / 2
		if err := p.matchMarks(ctx, marks[:half], out); err != nil {
			return err
		}
		return p.matchMarks(ctx, marks[half:], out)
	}
	var tries int
	if err := p.pool.QueryRow(ctx, `update match_due set tries = tries + 1, held_until = now() + make_interval(mins => least(tries + 1, 60))
		where id = $1 returning tries`, marks[0]).Scan(&tries); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("storage: set aside what the match failed on: %w", err)
	}
	out.SetAside++
	slog.Warn("a record could not be matched; it is set aside and tried again later", "facility", "match", "mark", marks[0], "tries", tries, "error", roundErr.Error())
	return nil
}

// matchRoundRetried is matchRound, run again when it lost a deadlock.
func (p *PG) matchRoundRetried(ctx context.Context, marks []int64) (MatchResult, error) {
	for attempt := 0; ; attempt++ {
		r, _, err := p.matchRound(ctx, marks)
		if err == nil || attempt >= 2 || !isDeadlock(err) {
			return r, err
		}
	}
}

// matchRoundStatementTimeout bounds each statement of a round, so a round
// that takes too long fails, and is split, inside the pass's own time.
const matchRoundStatementTimeout = "10s"

// matchRound looks at what the marks touch and writes what it found, in one
// transaction with the marks' removal. No marks only reads the values of the
// fields compared since a moment ago.
func (p *PG) matchRound(ctx context.Context, ids []int64) (MatchResult, bool, error) {
	var res MatchResult
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return res, false, fmt.Errorf("storage: begin the matching pass: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `set local statement_timeout = '`+matchRoundStatementTimeout+`'`); err != nil {
		return res, false, fmt.Errorf("storage: bound the matching pass: %w", err)
	}
	if err := lockAdvisory(ctx, tx, "match-pass"); err != nil {
		return res, false, err
	}
	if err := refillMatchValues(ctx, tx); err != nil {
		return res, false, err
	}
	drivers, err := matchDrivers(ctx, tx)
	if err != nil {
		return res, false, err
	}
	recs, err := dueRecords(ctx, tx, ids, drivers)
	if err != nil {
		return res, false, err
	}
	if f := matchRoundFault.Load(); f != nil {
		var services []string
		for _, r := range recs {
			services = append(services, r.service)
		}
		if err := (*f)(services); err != nil {
			return res, false, err
		}
	}
	res.Looked = len(recs)
	if err := findCandidates(ctx, tx, recs); err != nil {
		return res, false, err
	}
	if err := markShared(ctx, tx, recs); err != nil {
		return res, false, err
	}
	if res.Linked, err = writeMatches(ctx, tx, recs); err != nil {
		return res, false, err
	}
	if len(ids) > 0 {
		if _, err := tx.Exec(ctx, `delete from match_due where id = any($1::bigint[])`, ids); err != nil {
			return res, false, fmt.Errorf("storage: let go of what was matched: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return res, false, fmt.Errorf("storage: commit the matching pass: %w", err)
	}
	return res, len(ids) > 0, nil
}

// matchRecord is one record being looked at.
type matchRecord struct {
	service, keyID, key, value string
	fields                     map[string]string
	lines                      []*match.Line
	// link is the record's live relationship, empty when it has none; by how
	// it was made, target what it leads to and trusted what its match says of
	// it (manages_match).
	link, by, target string
	trusted          bool
	// noPlace is a service that matches nothing for want of a location.
	noPlace bool

	// What was found.
	done    bool
	outcome string
	line    *match.Line
	found   []matchCandidate
}

// matchCandidate is one component or system the record's value was found on.
// proof is the link the value came through, empty when the candidate or a
// person said it. torn is a candidate that also says another value, and ended
// one a person took this record off. words is whose word the values are that
// nothing proves (#3889): one entry for each, with the people who typed it, or
// nobody for one that was pushed or whose typist is not known. A link on the
// candidate stands when, for each of them, someone who typed it could make the
// link by hand; one with no words stands on proof alone.
type matchCandidate struct {
	id, proof   string
	torn, ended bool
	words       [][]string
}

// proven is a candidate every value of which an outpost read, from it or from
// a service over a link to it that a match made and trusts (provingLinkSQL).
func (c matchCandidate) proven() bool { return len(c.words) == 0 }

// steeredBySQL is who set up the endpoints of the component a match value v
// is on, when an outpost read it (#3889): those who did when it was read
// (polled_through) and those who do now, null when nobody known did either,
// so the reading is the component's own word. Whoever may edit an endpoint can
// aim it at a host that answers with another device's values, so a reading
// through it is that person's word, and stays so after the endpoint goes or is
// set up again, until the outpost reads the value again.
func steeredBySQL(v string) string {
	return `select array_agg(distinct s.by) as by from (
			select unnest(` + v + `.polled_through)
			union all
			select e.set_by from endpoint e where e.component = ` + v + `.component_id and e.set_by is not null) s(by)
		where not ` + v + `.declared and ` + v + `.polled`
}

// vouchers is whose word a value is, as the entries of a candidate's words: a
// value someone typed vouches for itself when one of its typists could make
// the link by hand, and a reading through endpoints people set up when each
// of them could. When a value is both, either does, so each setter makes an
// entry with the typists beside them. It asks for every setter of any endpoint
// the value was read through, which may ask more than one reading stood on;
// asking more only sends the record to a person. Pure.
func vouchers(typists, steered []string) [][]string {
	if len(steered) == 0 {
		return [][]string{typists}
	}
	out := make([][]string, 0, len(steered))
	for _, b := range steered {
		out = append(out, append(slices.Clip(typists), b))
	}
	return out
}

// dueRecords reads the records the marks touch, each with its fields, its live
// link and its driver's lines: a marked record, every record of a marked
// service, and each record with a field equal to a value that a marked
// component or system has, or had. Only a service whose driver matches
// records has any.
func dueRecords(ctx context.Context, tx pgx.Tx, marks []int64, drivers []matchDriver) ([]*matchRecord, error) {
	if len(marks) == 0 || len(drivers) == 0 {
		return nil, nil
	}
	type driverKey struct{ driver, key string }
	lines := map[driverKey][]*match.Line{}
	var driverIDs, pairRec, pairCand, onDriver, onKey []string
	seen := map[match.Equal]bool{}
	for _, d := range drivers {
		driverIDs = append(driverIDs, d.id)
		for _, key := range d.spec.MatchRecordKeys() {
			ls, err := d.spec.MatchLines(key)
			if err != nil {
				return nil, err
			}
			k := driverKey{d.id, key}
			lines[k] = ls
			onDriver, onKey = append(onDriver, d.id), append(onKey, key)
			for _, l := range ls {
				if !seen[l.Lookup] {
					seen[l.Lookup] = true
					pairRec, pairCand = append(pairRec, l.Lookup.Record), append(pairCand, l.Lookup.Candidate)
				}
			}
		}
	}
	rows, err := tx.Query(ctx, `
		with due as materialized (select * from match_due where id = any($1::bigint[])),
		pairs as materialized (
			select r.id as rec, c.id as cand from unnest($2::text[], $3::text[]) as u(rec, cand)
			join property_type_in_effect() r on r.name = u.rec join property_type_in_effect() c on c.name = u.cand),
		svc as materialized (
			select c.id, p.driver_id from component c join product p on p.id = c.product_id where p.driver_id = any($4::uuid[])),
		-- A component brings its own values and those services sent of it; a
		-- system its own, those sent of it, and its components'.
		touched(component_id, system_id) as materialized (
			select component_id, system_id from due where component_id is not null or system_id is not null
			union
			select m.upstream_component_id, null from due
			join membership_relationship m on m.downstream_system_id = due.system_id and m.upstream_component_id is not null),
		vals(cand, says) as materialized (
			select field_key_id, said_value from due where said_value is not null
			union select v.key_id, v.value from touched t join match_value v on v.component_id = t.component_id where v.value is not null
			union select v.key_id, v.value from touched t join match_value v on v.system_id = t.system_id where v.value is not null
			union select f.field_key_id, f.said_value from touched t
				join manages_relationship r on r.downstream_component_id = t.component_id and r.ended_at is null
				join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value and f.compared
			union select f.field_key_id, f.said_value from touched t
				join manages_relationship r on r.downstream_system_id = t.system_id and r.ended_at is null
				join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value and f.compared),
		rec(service_id, key_id, value) as (
			select service_id, key_id, value from due where service_id is not null and key_id is not null
			union select s.service_id, s.key_id, s.value from due join service_record s on s.service_id = due.service_id where due.key_id is null
			union select s.service_id, s.key_id, s.value from service_record s
				where exists (select 1 from due where due.service_id is null and due.component_id is null and due.system_id is null and due.field_key_id is null)
			union select f.service_id, f.key_id, f.value from vals join pairs on pairs.cand = vals.cand
				join service_record_field f on f.said_value = vals.says and f.field_key_id = pairs.rec and f.compared)
		select s.service_id::text, s.key_id::text, t.name, s.value, svc.driver_id::text,
			coalesce(r.id::text, ''), coalesce(r.by, ''), coalesce(r.downstream_component_id, r.downstream_system_id)::text, coalesce(mm.trusted, false),
			c.parent_id is not null and component_chain_place(c.id) is null,
			array(select ft.name from service_record_field f join property_type ft on ft.id = f.property_type_id
				where f.service_id = s.service_id and f.key_id = s.key_id and f.value = s.value and f.compared order by f.field_key_id),
			array(select f.said_value from service_record_field f
				where f.service_id = s.service_id and f.key_id = s.key_id and f.value = s.value and f.compared order by f.field_key_id)
		from rec join service_record s using (service_id, key_id, value)
		join svc on svc.id = s.service_id
		join component c on c.id = s.service_id
		join property_type t on t.id = s.key_id
		join unnest($5::uuid[], $6::text[]) as m(driver_id, key) on m.driver_id = svc.driver_id and m.key = t.name
		left join manages_relationship r on r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value and r.ended_at is null
		left join manages_match mm on mm.relationship_id = r.id
		order by s.service_id, s.key_id, s.value`, marks, pairRec, pairCand, driverIDs, onDriver, onKey)
	if err != nil {
		return nil, fmt.Errorf("storage: read the records due a match: %w", err)
	}
	defer rows.Close()
	var out []*matchRecord
	for rows.Next() {
		r := &matchRecord{fields: map[string]string{}}
		var driverID string
		var target *string
		var names, says []string
		if err := rows.Scan(&r.service, &r.keyID, &r.key, &r.value, &driverID, &r.link, &r.by, &target, &r.trusted, &r.noPlace, &names, &says); err != nil {
			return nil, fmt.Errorf("storage: read the records due a match: %w", err)
		}
		if target != nil {
			r.target = *target
		}
		for i := range names {
			r.fields[names[i]] = says[i]
		}
		// The record's key is a field of it too.
		r.fields[r.key] = r.value
		k := driverKey{driverID, r.key}
		r.lines = lines[k]
		out = append(out, r)
	}
	return out, rows.Err()
}

// soundThrough is a scalar subquery that reads, for the link rel names,
// the links it stands on, itself among them, when it is sound proof, and null
// when it is not: a value a service sent counts only when following each link
// back to the one that proved it ends at a value the thing itself or a person
// gave, with every link on the way still live. It follows that one link's
// chain by key, so it costs the same however many links there are, and a
// caller can leave out a link that stands on the record's own.
func soundThrough(rel string) string {
	return `(with recursive chain(at, live, next, n) as (
		select r.id, r.ended_at is null and (r.by <> 'match' or m.relationship_id is not null), m.proof_relationship_id, 1
		from manages_relationship r left join manages_match m on m.relationship_id = r.id where r.id = ` + rel + `
		union all
		select r.id, r.ended_at is null and (r.by <> 'match' or m.relationship_id is not null), m.proof_relationship_id, c.n + 1
		from chain c join manages_relationship r on r.id = c.next left join manages_match m on m.relationship_id = r.id where c.n < 32
	) select array_agg(at) from chain having bool_and(live) and bool_or(next is null))`
}

// trustedLinkSQL is whether the live link rel names is trusted (#3889): a
// person made or approved it, or its match says so.
func trustedLinkSQL(rel string) string {
	return `not exists (select 1 from manages_match mm where mm.relationship_id = ` + rel + ` and not mm.trusted)`
}

// provingLinkSQL is whether a value an outpost read from a service, over the
// live link rel names, proves what the link leads to (#3889): a match made the
// link and trusts it, or the lab seed did. A link a person made or approved is
// trusted for what they may do with it, but it is their word, not proof: they
// could link a display they may edit to a record that says another device's
// serial number. Nothing keeps who made it, so it vouches for nobody.
func provingLinkSQL(rel string) string {
	return `(exists (select 1 from manages_match mm where mm.relationship_id = ` + rel + ` and mm.trusted)
		or exists (select 1 from manages_relationship pr where pr.id = ` + rel + ` and pr.by = '` + relationship.BySeed + `'))`
}

// findCandidates tries each record's lines in order, all records at once: the
// first line that finds anything decides. A line with a field the record does
// not say is skipped.
func findCandidates(ctx context.Context, tx pgx.Tx, recs []*matchRecord) error {
	most := 0
	for _, r := range recs {
		most = max(most, len(r.lines))
		if r.noPlace {
			r.done, r.outcome = true, MatchNoLocation
		}
	}
	for n := range most {
		var asks []*matchRecord
		for _, r := range recs {
			if r.done || n >= len(r.lines) || !r.lines[n].Reads(r.fields) {
				continue
			}
			if r.line == nil {
				r.line = r.lines[n]
			}
			asks = append(asks, r)
		}
		if len(asks) == 0 {
			continue
		}
		hits, crowded, err := lookupCandidates(ctx, tx, asks, n)
		if err != nil {
			return err
		}
		if hits, err = holdWholeLine(ctx, tx, asks, n, hits); err != nil {
			return err
		}
		for i, r := range asks {
			r.decide(r.lines[n], hits[i], crowded[i])
		}
	}
	for _, r := range recs {
		if r.outcome == "" {
			r.outcome = MatchNone
			if r.line == nil {
				r.outcome = MatchNoField
			}
		}
	}
	return nil
}

// decide takes what one line found. A candidate a person took the record off
// is no candidate; it is the reason given only when no line finds another.
// crowded is a lookup that stopped counting: more were found than it kept,
// so it is several whatever is left of them.
func (r *matchRecord) decide(line *match.Line, found []matchCandidate, crowded bool) {
	open := slices.DeleteFunc(slices.Clone(found), func(c matchCandidate) bool { return c.ended })
	switch {
	case crowded:
		r.outcome = MatchSeveral
	case len(open) == 0 && len(found) == 0:
		return
	case len(open) == 0:
		if r.outcome == "" {
			r.outcome, r.line, r.found = MatchUnlinked, line, found
		}
		return
	case len(open) > 1:
		r.outcome = MatchSeveral
	case open[0].torn:
		r.outcome = MatchDisagrees
	default:
		r.outcome = MatchMatched
	}
	r.done, r.line, r.found = true, line, open
}

// matchCountedMost is how many candidates a lookup counts before it stops:
// as many as a record keeps, so whoever approves sees every one
// (#3761); one past it is more than that. A record a person took off some of
// them counts that many more.
const matchCountedMost = matchCandidatesKept

// inMatchScopeSQL is a WITH body that keeps, of a relation aimed with columns
// service, component and system, the rows whose component or system is in
// the service's match scope (#3760). It works out each service's place once,
// and each candidate's place by walking up from it, then joins the candidate's
// place to the locations the service reaches: no function runs per row.
// A service with no location and nothing above it reaches everything; one
// inside a component with no location reaches nothing; a component is never
// its own match. It ends in scoped, aimed's own columns and place.
const inMatchScopeSQL = `svc_place as materialized (
		select s.service, component_chain_place(s.service) as place, c.parent_id is null as top
		from (select distinct service from aimed) s join component c on c.id = s.service
	), reach(service, loc) as (
		select service, place from svc_place where place is not null
		union
		select r.service, l.id from reach r join location l on l.parent_id = r.loc
	), cup(target, parent_id, location_id, n) as (
		select c.id, c.parent_id, c.location_id, 1 from (select distinct component from aimed where component is not null) a join component c on c.id = a.component
		union all
		select cup.target, c.parent_id, c.location_id, cup.n + 1 from cup join component c on c.id = cup.parent_id where cup.location_id is null and cup.n < 64
	), cplace as materialized (
		select distinct on (target) target, location_id from cup where location_id is not null order by target, n
	), sysneed as materialized (
		select distinct system as id from aimed where system is not null
		union
		select m.downstream_system_id from (select distinct component from aimed where component is not null) a
		join membership_relationship m on m.upstream_component_id = a.component and m.is_primary
		where not exists (select 1 from cplace where cplace.target = a.component)
	), sup(target, parent_id, location_id, n) as (
		select s.id, s.parent_id, s.location_id, 1 from sysneed x join system s on s.id = x.id
		union all
		select sup.target, s.parent_id, s.location_id, sup.n + 1 from sup join system s on s.id = sup.parent_id where sup.location_id is null and sup.n < 64
	), splace as materialized (
		select distinct on (target) target, location_id from sup where location_id is not null order by target, n
	), placed as materialized (
		select a.*, case when a.component is not null then coalesce(cp.location_id,
				(select sp.location_id from membership_relationship m join splace sp on sp.target = m.downstream_system_id where m.upstream_component_id = a.component and m.is_primary limit 1))
			else sp.location_id end as place
		from aimed a left join cplace cp on cp.target = a.component left join splace sp on sp.target = a.system
	), scoped as materialized (
		select p.* from placed p join svc_place v on v.service = p.service and v.place is null and v.top
		where p.component is distinct from p.service
		union all
		select p.* from placed p join reach on reach.service = p.service and reach.loc = p.place
		where p.component is distinct from p.service
	)`

// lookupCandidates finds, for each record, what carries the value its line
// looks up, in the service's match scope and nowhere else. It asks each
// question once however many records ask it, a value such as N/A that
// hundreds share among them, and stops counting at matchCountedMost: crowded
// reports, for each record, a lookup that found more than it kept. A value
// the candidate says of itself, or a person typed on it, counts before one a
// service sent, and a value that stands on the record's own link counts for
// nothing.
//
// The statement works on the questions alone and the records take their
// answers here, so no step of it joins every record to every answer.
func lookupCandidates(ctx context.Context, tx pgx.Tx, asks []*matchRecord, n int) ([][]matchCandidate, []bool, error) {
	ended, err := endedTargets(ctx, tx, asks)
	if err != nil {
		return nil, nil, err
	}
	type question struct {
		service, kind, cand, says string
		members                   bool
	}
	asked := map[question]int{}
	of := make([]int, len(asks))
	var services, kinds, cands, says []string
	var members []bool
	var most []int32
	for i, r := range asks {
		l := r.lines[n]
		q := question{r.service, l.Kind, l.Lookup.Candidate, r.fields[l.Lookup.Record], l.Members}
		k, ok := asked[q]
		if !ok {
			k = len(services)
			asked[q] = k
			services, kinds, cands, says = append(services, q.service), append(kinds, q.kind), append(cands, q.cand), append(says, q.says)
			members, most = append(members, q.members), append(most, 0)
		}
		of[i] = k
		// A record a person took off some candidates counts that many more.
		most[k] = max(most[k], int32(matchCountedMost+1+len(ended[i])))
	}
	rows, err := tx.Query(ctx, `
		with recursive q as materialized (
			select u.qn, u.service, u.kind, u.members, t.id as cand, u.says, u.most
			from unnest($1::uuid[], $2::text[], $3::bool[], $4::text[], $5::text[], $6::int[])
				with ordinality as u(service, kind, members, cand, says, most, qn)
			join property_type_in_effect() t on t.name = u.cand
		), hits as materialized (
			select q.qn, q.most, q.service, q.kind, q.members, q.cand, q.says, v.component_id, v.system_id, null::uuid as rel,
				not v.declared and v.polled and st.by is null as proven, v.declared_by as typist, st.by as steered
			from q join match_value v on v.value = q.says and v.key_id = q.cand
			cross join lateral (`+steeredBySQL("v")+`) st
			where (v.component_id is not null) = (q.kind = 'component' or q.members)
			union all
			select q.qn, q.most, q.service, q.kind, q.members, q.cand, q.says, r.downstream_component_id, r.downstream_system_id, r.id,
				f.polled and `+provingLinkSQL("r.id")+`, null::uuid, null::uuid[]
			from q cross join lateral (
				select f.service_id, f.key_id, f.value, f.polled from service_record_field f
				where f.said_value = q.says and f.field_key_id = q.cand and f.compared offset 0) f
			cross join lateral (
				select r.id, r.downstream_component_id, r.downstream_system_id from manages_relationship r
				where r.upstream_component_id = f.service_id and r.key_id = f.key_id and r.value = f.value and r.ended_at is null offset 0) r
			where (r.downstream_component_id is not null) = (q.kind = 'component' or q.members)
			  and not exists (select 1 from match_value v where v.owner_id = coalesce(r.downstream_component_id, r.downstream_system_id)
				and v.key_id = q.cand and v.value is not null)
		), aimed as materialized (
			-- owner is what carries the value: the candidate, or a member of it.
			select h.qn, h.most, h.service, h.cand, h.says, h.rel, h.proven, h.typist, h.steered,
				coalesce(h.component_id, h.system_id) as owner, h.component_id as component, null::uuid as system
			from hits h where h.kind = 'component'
			union all
			select h.qn, h.most, h.service, h.cand, h.says, h.rel, h.proven, h.typist, h.steered, h.system_id, null, h.system_id
			from hits h where h.kind = 'system' and not h.members
			union all
			select h.qn, h.most, h.service, h.cand, h.says, h.rel, h.proven, h.typist, h.steered, h.component_id, null, m.downstream_system_id
			from hits h join membership_relationship m on m.upstream_component_id = h.component_id where h.members
		), `+inMatchScopeSQL+`, ranked as materialized (
			select s.*, coalesce(s.component, s.system) as target, dense_rank() over (partition by s.qn order by coalesce(s.component, s.system)) as k
			from scoped s
		)
		-- What each question kept: the candidate, the link its value came
		-- through, the links that stands on, whether it says another value
		-- of itself, the other links that say another value of it, whether
		-- the value is proven, who typed it, and who set up the endpoints it
		-- was read through.
		select k.qn, k.target::text, coalesce(k.rel::text, ''),
			case when k.rel is not null then `+soundThrough("k.rel")+`::text[] end,
			k.rel is null and exists (select 1 from match_value o where o.owner_id = k.owner and o.key_id = k.cand and o.value <> k.says),
			case when k.rel is null then '{}'::text[] else array(select r.id::text from manages_relationship r
				join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value
					and f.field_key_id = k.cand and f.compared
				where r.ended_at is null and f.said_value <> k.says
				  and (r.downstream_component_id = k.owner or r.downstream_system_id = k.owner)) end,
			k.proven, coalesce(k.typist::text, ''), coalesce(k.steered::text[], '{}'), false
		from ranked k where k.k <= k.most
		union all
		select qn, '', '', null, false, '{}', false, '', '{}', true from ranked group by qn having max(k) > max(most)`,
		services, kinds, members, cands, says, most)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: look up what records match: %w", err)
	}
	defer rows.Close()
	answers := make([][]matchAnswer, len(services))
	crowdedQ := make([]bool, len(services))
	for rows.Next() {
		var qn int64
		var a matchAnswer
		var more bool
		if err := rows.Scan(&qn, &a.target, &a.rel, &a.through, &a.ownTorn, &a.tornBy, &a.proven, &a.typist, &a.steered, &more); err != nil {
			return nil, nil, fmt.Errorf("storage: look up what records match: %w", err)
		}
		if more {
			crowdedQ[qn-1] = true
			continue
		}
		answers[qn-1] = append(answers[qn-1], a)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("storage: look up what records match: %w", err)
	}
	out, crowded := make([][]matchCandidate, len(asks)), make([]bool, len(asks))
	for i, r := range asks {
		crowded[i] = crowdedQ[of[i]]
		out[i] = answerRecord(r.link, answers[of[i]], ended[i])
	}
	return out, crowded, nil
}

// matchAnswer is one candidate a question kept: the component or system, the
// link its value came through (empty when the candidate says the value
// itself), the links that link stands on (nil when it is not sound proof),
// whether the candidate says another value of itself, and the other live
// links that say another value of it. proven is a value an outpost read, from
// the candidate or from a service over a link that proves (#3889); of any
// other, typist is who typed it, when that is known, and steered who set up
// the endpoints of the candidate an outpost read it through.
type matchAnswer struct {
	target, rel string
	through     []string
	ownTorn     bool
	tornBy      []string
	proven      bool
	typist      string
	steered     []string
}

// answerRecord is what a record whose live link is link takes of its
// question's answers: each candidate once, in order, with the first link its
// value came through, or none when the candidate says it itself. A link that
// is not sound proof, or stands on the record's own link, is no answer for
// it; a candidate says two values when every answer for it does, and another
// link's value counts only when that link is not the record's own. ended is
// the candidates a person took the record off.
func answerRecord(link string, answers []matchAnswer, ended map[string]bool) []matchCandidate {
	type found struct {
		proof     string
		own, torn bool
		// Whether an answer proves it, whether proof itself does, and who
		// typed it or set up the endpoints it was read through where none
		// does.
		proven, proofProven bool
		typists, steered    []string
	}
	byTarget := map[string]*found{}
	var targets []string
	for _, a := range answers {
		if a.rel != "" && (a.through == nil || (link != "" && slices.Contains(a.through, link))) {
			continue
		}
		torn := a.ownTorn
		if a.rel != "" {
			torn = slices.ContainsFunc(a.tornBy, func(id string) bool { return id != link })
		}
		f, ok := byTarget[a.target]
		if !ok {
			f = &found{torn: true}
			byTarget[a.target] = f
			targets = append(targets, a.target)
		}
		f.proven = f.proven || a.proven
		switch {
		case a.rel == "":
			f.own = true
			if a.typist != "" && !slices.Contains(f.typists, a.typist) {
				f.typists = append(f.typists, a.typist)
			}
			for _, b := range a.steered {
				if !slices.Contains(f.steered, b) {
					f.steered = append(f.steered, b)
				}
			}
		case f.proof == "" || (a.proven && !f.proofProven) || (a.proven == f.proofProven && a.rel < f.proof):
			// A link that proves it comes before one that does not, then the
			// first by id.
			f.proof, f.proofProven = a.rel, a.proven
		}
		f.torn = f.torn && torn
	}
	if len(targets) == 0 {
		return nil
	}
	slices.Sort(targets)
	out := make([]matchCandidate, 0, len(targets))
	for _, t := range targets {
		f := byTarget[t]
		c := matchCandidate{id: t, proof: f.proof, torn: f.torn, ended: ended[t]}
		if !f.proven {
			c.words = vouchers(f.typists, f.steered)
		}
		if f.own {
			c.proof = ""
		}
		out = append(out, c)
	}
	return out
}

// endedTargets reads, for each record, the candidates a person took it off.
func endedTargets(ctx context.Context, tx pgx.Tx, recs []*matchRecord) ([]map[string]bool, error) {
	var services, keyIDs, values []string
	for _, r := range recs {
		services, keyIDs, values = append(services, r.service), append(keyIDs, r.keyID), append(values, r.value)
	}
	rows, err := tx.Query(ctx, `
		select u.n, e.target_id::text
		from unnest($1::uuid[], $2::uuid[], $3::text[]) with ordinality as u(service, key_id, value, n)
		join match_ended e on e.service_id = u.service and e.key_id = u.key_id and e.value = u.value`,
		services, keyIDs, values)
	if err != nil {
		return nil, fmt.Errorf("storage: read what a person took the records off: %w", err)
	}
	out := make([]map[string]bool, len(recs))
	var n int64
	var target string
	if _, err := pgx.ForEachRow(rows, []any{&n, &target}, func() error {
		if out[n-1] == nil {
			out[n-1] = map[string]bool{}
		}
		out[n-1][target] = true
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read what a person took the records off: %w", err)
	}
	return out, nil
}

// holdWholeLine evaluates the whole of each line that asks more than its
// lookup, on the few candidates the lookup found.
func holdWholeLine(ctx context.Context, tx pgx.Tx, asks []*matchRecord, n int, hits [][]matchCandidate) ([][]matchCandidate, error) {
	var at []int64
	var links, cands, kinds, keys []string
	for i, r := range asks {
		l := r.lines[n]
		if l.Whole {
			continue
		}
		for _, c := range hits[i] {
			for _, k := range l.CandidateKeys {
				at, links, cands, kinds, keys = append(at, int64(i)), append(links, r.link), append(cands, c.id), append(kinds, l.Kind), append(keys, k)
			}
		}
	}
	if len(at) == 0 {
		return hits, nil
	}
	rows, err := tx.Query(ctx, `
		with recursive want as materialized (
			select u.n, nullif(u.link, '')::uuid as link, u.cand, u.cand as owner, false as member, t.id as key_id, t.name
			from unnest($1::bigint[], $2::text[], $3::uuid[], $5::text[]) as u(n, link, cand, key) join property_type_in_effect() t on t.name = u.key
			union all
			select u.n, nullif(u.link, '')::uuid, u.cand, m.upstream_component_id, true, t.id, t.name
			from unnest($1::bigint[], $2::text[], $3::uuid[], $4::text[], $5::text[]) as u(n, link, cand, kind, key) join property_type_in_effect() t on t.name = u.key
			join membership_relationship m on m.downstream_system_id = u.cand and m.upstream_component_id is not null where u.kind = 'system'
		), hits as materialized (
			select w.*, v.value as says, null::uuid as rel, not v.declared and v.polled and st.by is null as proven, v.declared_by as typist, st.by as steered
			from want w join match_value v on v.owner_id = w.owner and v.key_id = w.key_id cross join lateral (`+steeredBySQL("v")+`) st where v.value is not null
			union all
			select w.*, r.said_value, r.id, r.polled and `+provingLinkSQL("r.id")+`, null::uuid, null::uuid[] from want w
			cross join lateral (
				select r.id, f.said_value, f.polled from manages_relationship r
				join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value and f.field_key_id = w.key_id and f.compared
				where r.downstream_component_id = w.owner and r.ended_at is null
				union all
				select r.id, f.said_value, f.polled from manages_relationship r
				join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value and f.field_key_id = w.key_id and f.compared
				where r.downstream_system_id = w.owner and r.ended_at is null
				offset 0) r
			where not exists (select 1 from match_value v where v.owner_id = w.owner and v.key_id = w.key_id and v.value is not null)
		)
		select h.n, h.cand::text, h.owner::text, h.member, h.name, min(h.says), bool_or(h.proven),
			coalesce(array_agg(distinct h.typist::text) filter (where h.typist is not null), '{}'),
			coalesce(array_agg(distinct b::text) filter (where b is not null), '{}')
		from hits h left join lateral unnest(h.steered) b on true cross join lateral (select case when h.rel is not null then `+soundThrough("h.rel")+` end as through) s
		where h.rel is null or (s.through is not null and (h.link is null or not h.link = any(s.through)))
		group by h.n, h.cand, h.owner, h.member, h.name having count(distinct h.says) = 1`, at, links, cands, kinds, keys)
	if err != nil {
		return nil, fmt.Errorf("storage: read what a match line asks of its candidates: %w", err)
	}
	defer rows.Close()
	type ask struct {
		n    int64
		cand string
	}
	own, members := map[ask]map[string]string{}, map[ask]map[string]map[string]string{}
	// The same with only what is proven, and who typed each of the rest.
	ownProven, membersProven, words := map[ask]map[string]string{}, map[ask]map[string]map[string]string{}, map[ask][][]string{}
	for rows.Next() {
		var a ask
		var owner, key, says string
		var member, proven bool
		var typists, steered []string
		if err := rows.Scan(&a.n, &a.cand, &owner, &member, &key, &says, &proven, &typists, &steered); err != nil {
			return nil, fmt.Errorf("storage: read what a match line asks of its candidates: %w", err)
		}
		into := []map[ask]map[string]map[string]string{members}
		ownInto := []map[ask]map[string]string{own}
		if proven {
			into, ownInto = append(into, membersProven), append(ownInto, ownProven)
		} else {
			words[a] = append(words[a], vouchers(typists, steered)...)
		}
		if !member {
			for _, m := range ownInto {
				if m[a] == nil {
					m[a] = map[string]string{}
				}
				m[a][key] = says
			}
			continue
		}
		for _, m := range into {
			if m[a] == nil {
				m[a] = map[string]map[string]string{}
			}
			if m[a][owner] == nil {
				m[a][owner] = map[string]string{}
			}
			m[a][owner][key] = says
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: read what a match line asks of its candidates: %w", err)
	}
	out := slices.Clone(hits)
	for i, r := range asks {
		l := r.lines[n]
		if l.Whole {
			continue
		}
		var kept []matchCandidate
		for _, c := range hits[i] {
			if c.torn {
				// It says two values of the field looked up, which is what is
				// said of it whatever else the line asks. The rest of the line
				// is not evaluated, so nothing proves it.
				c.words = append(slices.Clip(c.words), nil)
				kept = append(kept, c)
				continue
			}
			a := ask{int64(i), c.id}
			ok, err := l.Holds(r.fields, candidateSays(own[a], members[a]))
			if err != nil {
				// A line that cannot be evaluated finds nothing, and fails no
				// other record.
				slog.Warn("a match line failed on a candidate", "facility", "match", "line", l.Source, "error", err.Error())
				continue
			}
			if !ok {
				continue
			}
			// The line holds. When it does not hold on what is proven alone,
			// it stands on each other value it read too, so each needs someone
			// who could make the link by hand (#3889). For a system that is
			// every such value on its components, whichever one the line held
			// on: asking for more than it stood on only sends it to a person.
			if len(words[a]) > 0 {
				if alone, err := l.Holds(r.fields, candidateSays(ownProven[a], membersProven[a])); err != nil || !alone {
					c.words = slices.Concat(c.words, words[a])
				}
			}
			kept = append(kept, c)
		}
		out[i] = kept
	}
	return out, nil
}

// candidateSays is a candidate as a line reads it, from its own values and
// those of each of its components.
func candidateSays(own map[string]string, members map[string]map[string]string) match.Candidate {
	in := match.Candidate{Own: own}
	for _, m := range members {
		in.Members = append(in.Members, m)
	}
	return in
}

// markShared makes several of the records of one service that would link to
// one component or system: two of them that match it here, or one that does
// while another record of the service is linked to it or was found to match
// it. Neither links, so the component's values never come from two records
// by turns. Another record that has not been told so yet is looked at again,
// so a link it already has says the match now differs and is left in place.
func markShared(ctx context.Context, tx pgx.Tx, recs []*matchRecord) error {
	type at struct{ service, target string }
	count := map[at]int{}
	var services, targets []string
	for _, r := range recs {
		if r.outcome != MatchMatched {
			continue
		}
		k := at{r.service, r.found[0].id}
		if count[k] == 0 {
			services, targets = append(services, k.service), append(targets, k.target)
		}
		count[k]++
	}
	if len(services) == 0 {
		return nil
	}
	// Each is looked up by the thing it is on, as the note at the top of this
	// file says: a component's links, a system's links, and the records found
	// to match it, each by its own index. The service is asked of a link
	// outside its lookup, so that lookup is by the thing alone and never walks
	// every link of a service that reports thousands.
	rows, err := tx.Query(ctx, `
		with u as materialized (select * from unnest($1::uuid[], $2::uuid[]) as u(service, target))
		select u.service::text, u.target::text, r.key_id::text, r.value, coalesce((select s.outcome from service_record s
				where s.service_id = u.service and s.key_id = r.key_id and s.value = r.value), ''), true
		from u cross join lateral (
			select r.upstream_component_id, r.key_id, r.value from manages_relationship r
			where r.downstream_component_id = u.target and r.ended_at is null
			union all
			select r.upstream_component_id, r.key_id, r.value from manages_relationship r
			where r.downstream_system_id = u.target and r.ended_at is null
			offset 0) r
		where r.upstream_component_id = u.service
		union
		select u.service::text, u.target::text, s.key_id::text, s.value, s.outcome, false
		from u cross join lateral (
			select s.key_id, s.value, s.outcome from service_record s
			where s.service_id = u.service and s.candidate_ids[1] = u.target and s.outcome in ('matched', 'shared') offset 0) s`, services, targets)
	if err != nil {
		return fmt.Errorf("storage: read what else of the service is on the same thing: %w", err)
	}
	// linked is another record's live link; one that is not is what the pass
	// found for it before, which a record in this round has just been found
	// again for.
	type other struct {
		keyID, value, outcome string
		linked                bool
	}
	inRound := map[[3]string]bool{}
	for _, r := range recs {
		inRound[[3]string{r.service, r.keyID, r.value}] = true
	}
	others := map[at][]other{}
	var service, target string
	var o other
	if _, err := pgx.ForEachRow(rows, []any{&service, &target, &o.keyID, &o.value, &o.outcome, &o.linked}, func() error {
		k := at{service, target}
		others[k] = append(others[k], o)
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read what else of the service is on the same thing: %w", err)
	}
	var tellService, tellKey, tellValue []string
	told := map[[3]string]bool{}
	for _, r := range recs {
		if r.outcome != MatchMatched {
			continue
		}
		k := at{r.service, r.found[0].id}
		shared := count[k] > 1
		for _, x := range others[k] {
			if (x.keyID == r.keyID && x.value == r.value) || (!x.linked && inRound[[3]string{r.service, x.keyID, x.value}]) {
				continue
			}
			shared = true
			if x.outcome != MatchShared && !told[[3]string{r.service, x.keyID, x.value}] {
				told[[3]string{r.service, x.keyID, x.value}] = true
				tellService, tellKey, tellValue = append(tellService, r.service), append(tellKey, x.keyID), append(tellValue, x.value)
			}
		}
		if shared {
			r.outcome = MatchShared
		}
	}
	if len(tellService) > 0 {
		if _, err := tx.Exec(ctx, `insert into match_due (service_id, key_id, value) select * from unnest($1::uuid[], $2::uuid[], $3::text[])`,
			tellService, tellKey, tellValue); err != nil {
			return fmt.Errorf("storage: look again at what else of the service is on the same thing: %w", err)
		}
	}
	return nil
}

// writeMatches links each record one candidate was found for and that has no
// link yet, by a manages relationship (the only type a match makes), and keeps
// what was found for every record. A link a record
// already has is left where it is, whoever made it: what was found is kept
// beside it, so the link can say the match disagrees. The one exception is a
// link of the match's own that now stands only on someone's word (restandLinks).
func writeMatches(ctx context.Context, tx pgx.Tx, recs []*matchRecord) (int, error) {
	if len(recs) == 0 {
		return 0, nil
	}
	// The rows a landing writes too, taken in the landing's order: the
	// unmatched records of those it links (the only ones it lets go), then
	// every record, each sorted. One statement holds both, as union all reads
	// its parts in turn. Each row is found by its key, one lookup per record
	// in that order (a lateral, as the note at the top of this file says), so
	// holding a round's records reads those records and not the whole table.
	var services, keyIDs, values, linkServices, linkKeyIDs, linkValues []string
	for _, r := range recs {
		services, keyIDs, values = append(services, r.service), append(keyIDs, r.keyID), append(values, r.value)
		if r.outcome == MatchMatched && r.link == "" {
			linkServices, linkKeyIDs, linkValues = append(linkServices, r.service), append(linkKeyIDs, r.keyID), append(linkValues, r.value)
		}
	}
	if _, err := tx.Exec(ctx, `
		select 1 from (select * from unnest($1::uuid[], $2::uuid[], $3::text[]) as u(service, key_id, value) order by 1, 2, 3) u
		cross join lateral (select from unmatched_record m
			where m.upstream_component_id = u.service and m.key_id = u.key_id and m.value = u.value for update) m
		union all
		select 1 from (select * from unnest($4::uuid[], $5::uuid[], $6::text[]) as u(service, key_id, value) order by 1, 2, 3) u
		cross join lateral (select from service_record m
			where m.service_id = u.service and m.key_id = u.key_id and m.value = u.value for update) m`,
		linkServices, linkKeyIDs, linkValues, services, keyIDs, values); err != nil {
		return 0, fmt.Errorf("storage: hold the records the pass writes: %w", err)
	}
	linked, err := linkMatched(ctx, tx, recs)
	if err != nil {
		return 0, err
	}
	var outcomes, lines, fields, says, kinds, cands []string
	var found []int32
	var moved []bool
	for _, r := range recs {
		line, field, kind := "", "", ""
		if r.line != nil {
			line, field, kind = r.line.Source, r.line.Lookup.Record, r.line.Kind
		} else if len(r.lines) > 0 {
			kind = r.lines[0].Kind
		}
		ids := make([]string, 0, min(len(r.found), matchCandidatesKept))
		for _, c := range r.found[:min(len(r.found), matchCandidatesKept)] {
			ids = append(ids, c.id)
		}
		// Counting stops one past what is kept.
		counted := min(len(r.found), matchCountedMost+1)
		outcomes, lines, fields, says = append(outcomes, r.outcome), append(lines, line), append(fields, field), append(says, r.fields[field])
		kinds, found, cands = append(kinds, kind), append(found, int32(counted)), append(cands, pgTextArray(ids))
		// A move waits for an approver: the match finds one target and the live
		// link leads to another.
		moved = append(moved, r.outcome == MatchMatched && r.link != "" && r.target != r.found[0].id)
	}
	// A rejection answers one finding (#3761): where the finding changes, it
	// goes, so the same finding coming back later waits again. The delete reads
	// the records as they were before this update, the same snapshot.
	if _, err := tx.Exec(ctx, `
		with changed as (
			select s.service_id, s.key_id, s.value from service_record s
			join unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::text[]) as u(service, key_id, value, outcome, cands)
				on s.service_id = u.service and s.key_id = u.key_id and s.value = u.value
			where s.outcome is distinct from u.outcome or s.candidate_ids is distinct from u.cands::uuid[]
		)
		delete from approval_rejection j using changed c
		where j.service_id = c.service_id and j.key_id = c.key_id and j.value = c.value`,
		services, keyIDs, values, outcomes, cands); err != nil {
		return 0, fmt.Errorf("storage: end the rejections of changed findings: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		update service_record s set outcome = u.outcome, line = nullif(u.line, ''), field_key_id = t.id, said_value = nullif(u.says, ''),
			target_kind = nullif(u.kind, ''), found = u.found, candidate_ids = u.cands::uuid[], moved = u.moved,
			-- When the finding last changed, so an approval waits since it first stood (#3761).
			decided_at = case when s.outcome is distinct from u.outcome or s.candidate_ids is distinct from u.cands::uuid[]
				then now() else s.decided_at end
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::int[], $10::text[], $11::bool[])
			as u(service, key_id, value, outcome, line, field, says, kind, found, cands, moved)
		left join property_type_in_effect() t on t.name = u.field
		where s.service_id = u.service and s.key_id = u.key_id and s.value = u.value`,
		services, keyIDs, values, outcomes, lines, fields, says, kinds, found, cands, moved); err != nil {
		return 0, fmt.Errorf("storage: keep what the records matched: %w", err)
	}
	return linked, nil
}

// leaveLoops takes out of the links about to be made each one to a component
// that already manages the service, through any chain (#3760): that would close
// a loop, which a person is refused too. Its record says so (MatchLoop). It
// returns the rest, in the same order.
func leaveLoops(ctx context.Context, tx pgx.Tx, byRecord map[[3]string]*matchRecord, services, keyIDs, values, kinds, targets []string) ([]string, []string, []string, []string, []string, error) {
	rows, err := tx.Query(ctx, `
		with recursive managers(service, id) as (
			select distinct u.service, u.service from unnest($1::uuid[], $2::text[]) as u(service, kind) where u.kind = 'component'
			union
			select m.service, r.upstream_component_id from managers m
			join manages_relationship r on r.downstream_component_id = m.id and r.ended_at is null
		)
		select service::text, id::text from managers where id <> service`, services, kinds)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("storage: read what manages each service: %w", err)
	}
	loops := map[[2]string]bool{}
	for rows.Next() {
		var service, id string
		if err := rows.Scan(&service, &id); err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("storage: read what manages each service: %w", err)
		}
		loops[[2]string{service, id}] = true
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("storage: read what manages each service: %w", err)
	}
	var s, k, v, kn, t []string
	for i := range services {
		if kinds[i] == relationship.KindComponent && loops[[2]string{services[i], targets[i]}] {
			byRecord[[3]string{services[i], keyIDs[i], values[i]}].outcome = MatchLoop
			continue
		}
		s, k, v, kn, t = append(s, services[i]), append(k, keyIDs[i]), append(v, values[i]), append(kn, kinds[i]), append(t, targets[i])
	}
	return s, k, v, kn, t, nil
}

// linkMatched writes the manages relationship of every record that matched
// one thing and has none, and lets go of its unmatched record. The scope is
// asked again in the statement that writes, so a service or a candidate moved
// since the lookup is read where it is now. A component that already manages
// the service, through any chain, is not made managed by it: that would close
// a loop, which a person is refused too. The links there already are held to
// what they stand on now first (restandLinks). A match to a system makes the
// relationship and nothing more: putting the service in one of its slots is a
// person's.
func linkMatched(ctx context.Context, tx pgx.Tx, recs []*matchRecord) (int, error) {
	var services, keyIDs, values, kinds, targets []string
	if err := restandLinks(ctx, tx, recs); err != nil {
		return 0, err
	}
	byRecord := map[[3]string]*matchRecord{}
	for _, r := range recs {
		if r.outcome != MatchMatched {
			continue
		}
		c := r.found[0]
		if r.link != "" {
			continue
		}
		byRecord[[3]string{r.service, r.keyID, r.value}] = r
		services, keyIDs, values = append(services, r.service), append(keyIDs, r.keyID), append(values, r.value)
		kinds, targets = append(kinds, r.line.Kind), append(targets, c.id)
	}
	if len(services) == 0 {
		return 0, nil
	}
	// The lock a person's manages relationship to a component takes too, so
	// the loop check reads a settled set.
	if slices.Contains(kinds, relationship.KindComponent) {
		if err := lockAdvisory(ctx, tx, "relationship:"+relationship.TypeManages); err != nil {
			return 0, err
		}
		var err error
		services, keyIDs, values, kinds, targets, err = leaveLoops(ctx, tx, byRecord, services, keyIDs, values, kinds, targets)
		if err != nil {
			return 0, err
		}
		if len(services) == 0 {
			return 0, nil
		}
	}
	services, keyIDs, values, kinds, targets, err := leaveTyped(ctx, tx, byRecord, services, keyIDs, values, kinds, targets)
	if err != nil {
		return 0, err
	}
	if len(services) == 0 {
		return 0, nil
	}
	rows, err := tx.Query(ctx, `
		with recursive aimed as materialized (
			select u.service, u.key_id, u.value, t.component, t.system
			from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::uuid[]) as u(service, key_id, value, kind, target)
			cross join lateral (select case when u.kind = 'component' then u.target end as component, case when u.kind = 'system' then u.target end as system) t
		), `+inMatchScopeSQL+`
		insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, downstream_system_id, key_id, value, by)
		select service, value, component, system, key_id, value, '`+relationship.ByMatch+`'
		from scoped
		order by service, key_id, value
		on conflict do nothing
		returning id::text, upstream_component_id::text, key_id::text, value`,
		services, keyIDs, values, kinds, targets)
	if err != nil {
		return 0, fmt.Errorf("storage: link what matched: %w", err)
	}
	defer rows.Close()
	var ids, lines, proofs []string
	for rows.Next() {
		var id, service, keyID, value string
		if err := rows.Scan(&id, &service, &keyID, &value); err != nil {
			return 0, fmt.Errorf("storage: link what matched: %w", err)
		}
		r := byRecord[[3]string{service, keyID, value}]
		r.link, r.by, r.target = id, relationship.ByMatch, r.found[0].id
		ids, lines, proofs = append(ids, id), append(lines, r.line.Source), append(proofs, r.found[0].proof)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("storage: link what matched: %w", err)
	}
	rows.Close()
	// Every link the pass makes is trusted: one that would not be waits in
	// Approvals instead (leaveTyped).
	if _, err := tx.Exec(ctx, `insert into manages_match (relationship_id, line, proof_relationship_id, trusted)
		select u.id, u.line, nullif(u.proof, '')::uuid, true from unnest($1::uuid[], $2::text[], $3::text[]) as u(id, line, proof)`, ids, lines, proofs); err != nil {
		return 0, fmt.Errorf("storage: keep what the links stand on: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from unmatched_record m using manages_relationship r
		where r.id = any($1::uuid[]) and m.upstream_component_id = r.upstream_component_id and m.key_id = r.key_id and m.value = r.value`, ids); err != nil {
		return 0, fmt.Errorf("storage: let go of the unmatched records: %w", err)
	}
	// Its values land on what it is linked to now, so those it kept for a
	// person to read go.
	if _, err := tx.Exec(ctx, `delete from service_record_field f using manages_relationship r
		where r.id = any($1::uuid[]) and f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value and not f.compared`, ids); err != nil {
		return 0, fmt.Errorf("storage: let go of the values kept to read: %w", err)
	}
	return len(ids), nil
}
