package storage

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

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
// where the service is and by nothing it says: match_scope_holds is in the
// query that finds candidates, and again in the one that writes the link.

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
	// MatchNoLocation is a service inside another component, neither of them
	// with a location: it matches nothing.
	MatchNoLocation = "no_location"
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

// MatchResult is what one pass did: how many records it looked at and how
// many it linked.
type MatchResult struct{ Looked, Linked int }

// MatchRecords runs the matching pass until nothing is due.
func (p *PG) MatchRecords(ctx context.Context) (MatchResult, error) {
	var out MatchResult
	for range matchRoundsMost {
		r, more, err := p.matchRound(ctx)
		if err != nil {
			return out, err
		}
		out.Looked += r.Looked
		out.Linked += r.Linked
		if !more {
			break
		}
	}
	return out, nil
}

// matchRecord is one record being looked at.
type matchRecord struct {
	service, keyID, key, value string
	fields                     map[string]string
	lines                      []*match.Line
	manages                    bool
	// link is the record's live relationship, empty when it has none; by how
	// it was made and target what it leads to.
	link, by, target string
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
// one a person took this record off.
type matchCandidate struct {
	id, proof   string
	torn, ended bool
}

// matchRound reads a round of marks, looks at what they touch, and writes what
// it found, in one transaction with the marks' removal. more reports whether
// another round has anything to read.
func (p *PG) matchRound(ctx context.Context) (MatchResult, bool, error) {
	var res MatchResult
	// The idle pass costs this one read.
	var due bool
	if err := p.pool.QueryRow(ctx, `select exists (select 1 from match_due) or exists (select 1 from match_key where not refilled)`).Scan(&due); err != nil {
		return res, false, fmt.Errorf("storage: whether a record is due a match: %w", err)
	}
	if !due {
		return res, false, nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return res, false, fmt.Errorf("storage: begin the matching pass: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockAdvisory(ctx, tx, "match-pass"); err != nil {
		return res, false, err
	}
	if err := refillMatchValues(ctx, tx); err != nil {
		return res, false, err
	}
	marks, err := tx.Query(ctx, `select id from match_due order by id limit $1`, matchMarksAtOnce)
	if err != nil {
		return res, false, fmt.Errorf("storage: read what is due a match: %w", err)
	}
	ids, err := pgx.CollectRows(marks, pgx.RowTo[int64])
	if err != nil {
		return res, false, fmt.Errorf("storage: read what is due a match: %w", err)
	}
	drivers, err := matchDrivers(ctx, tx)
	if err != nil {
		return res, false, err
	}
	recs, err := dueRecords(ctx, tx, ids, drivers)
	if err != nil {
		return res, false, err
	}
	res.Looked = len(recs)
	if err := findCandidates(ctx, tx, recs); err != nil {
		return res, false, err
	}
	if res.Linked, err = writeMatches(ctx, tx, recs); err != nil {
		return res, false, err
	}
	if _, err := tx.Exec(ctx, `delete from match_due where id = any($1::bigint[])`, ids); err != nil {
		return res, false, fmt.Errorf("storage: let go of what was matched: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return res, false, fmt.Errorf("storage: commit the matching pass: %w", err)
	}
	return res, len(ids) > 0, nil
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
	manages := map[driverKey]bool{}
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
			lines[k], manages[k] = ls, d.spec.Manages(key)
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
			select m.component_id, null from due join system_member m on m.system_id = due.system_id),
		vals(cand, says) as materialized (
			select field_key_id, field_value from due where field_value is not null
			union select v.key_id, v.value from touched t join match_value v on v.component_id = t.component_id where v.value is not null
			union select v.key_id, v.value from touched t join match_value v on v.system_id = t.system_id where v.value is not null
			union select f.field_key_id, f.field_value from touched t
				join observation_relationship r on r.downstream_component_id = t.component_id and r.ended_at is null
				join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value
			union select f.field_key_id, f.field_value from touched t
				join observation_relationship r on r.downstream_system_id = t.system_id and r.ended_at is null
				join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value),
		rec(service_id, key_id, value) as (
			select service_id, key_id, value from due where service_id is not null and key_id is not null
			union select s.service_id, s.key_id, s.value from due join service_record s on s.service_id = due.service_id where due.key_id is null
			union select s.service_id, s.key_id, s.value from service_record s
				where exists (select 1 from due where due.service_id is null and due.component_id is null and due.system_id is null and due.field_key_id is null)
			union select f.service_id, f.key_id, f.value from vals join pairs on pairs.cand = vals.cand
				join service_record_field f on f.field_value = vals.says and f.field_key_id = pairs.rec)
		select s.service_id::text, s.key_id::text, t.name, s.value, svc.driver_id::text,
			coalesce(r.id::text, ''), coalesce(r.by, ''), coalesce(r.downstream_component_id, r.downstream_system_id)::text,
			c.parent_id is not null and component_chain_place(c.id) is null,
			array(select ft.name from service_record_field f join property_type ft on ft.id = f.field_key_id
				where f.service_id = s.service_id and f.key_id = s.key_id and f.value = s.value order by f.field_key_id),
			array(select f.field_value from service_record_field f
				where f.service_id = s.service_id and f.key_id = s.key_id and f.value = s.value order by f.field_key_id)
		from rec join service_record s using (service_id, key_id, value)
		join svc on svc.id = s.service_id
		join component c on c.id = s.service_id
		join property_type t on t.id = s.key_id
		join unnest($5::uuid[], $6::text[]) as m(driver_id, key) on m.driver_id = svc.driver_id and m.key = t.name
		left join observation_relationship r on r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value and r.ended_at is null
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
		if err := rows.Scan(&r.service, &r.keyID, &r.key, &r.value, &driverID, &r.link, &r.by, &target, &r.noPlace, &names, &says); err != nil {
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
		r.lines, r.manages = lines[k], manages[k]
		out = append(out, r)
	}
	return out, rows.Err()
}

// soundLinksSQL is a WITH body that reads, for the links of hits (a relation
// with a column rel), which of them are sound proof: a value a service sent
// counts only when following each link back to the one that proved it ends at
// a value the thing itself or a person gave, with every link on the way still
// live. sound(rel, through) lists the links each stands on, itself among
// them, so a caller can leave out those that stand on the record's own link.
const soundLinksSQL = `chain(rel, at, live, next, n) as (
		select h.rel, r.id, r.ended_at is null and (r.by <> 'match' or m.relationship_id is not null), m.proof_relationship_id, 1
		from (select distinct rel from hits where rel is not null) h join observation_relationship r on r.id = h.rel
		left join observation_match m on m.relationship_id = r.id
		union all
		select c.rel, r.id, r.ended_at is null and (r.by <> 'match' or m.relationship_id is not null), m.proof_relationship_id, c.n + 1
		from chain c join observation_relationship r on r.id = c.next left join observation_match m on m.relationship_id = r.id where c.n < 32
	), sound(rel, through) as (
		select rel, array_agg(at) from chain group by rel having bool_and(live) and bool_or(next is null)
	)`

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
		hits, err := lookupCandidates(ctx, tx, asks, n)
		if err != nil {
			return err
		}
		if hits, err = holdWholeLine(ctx, tx, asks, n, hits); err != nil {
			return err
		}
		for i, r := range asks {
			r.decide(r.lines[n], hits[i])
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
func (r *matchRecord) decide(line *match.Line, found []matchCandidate) {
	open := slices.DeleteFunc(slices.Clone(found), func(c matchCandidate) bool { return c.ended })
	switch {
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

// lookupCandidates finds, for each record, what carries the value its line
// looks up, in the service's match scope and nowhere else. A value the
// candidate says of itself, or a person typed on it, counts before one a
// service sent, and a value that stands on the record's own link counts for
// nothing.
func lookupCandidates(ctx context.Context, tx pgx.Tx, asks []*matchRecord, n int) ([][]matchCandidate, error) {
	var services, keyIDs, values, links, kinds, cands, says []string
	var members []bool
	for _, r := range asks {
		l := r.lines[n]
		services, keyIDs, values, links = append(services, r.service), append(keyIDs, r.keyID), append(values, r.value), append(links, r.link)
		kinds, cands, says = append(kinds, l.Kind), append(cands, l.Lookup.Candidate), append(says, r.fields[l.Lookup.Record])
		members = append(members, l.Members)
	}
	rows, err := tx.Query(ctx, `
		with recursive ask as materialized (
			select u.n, u.service, u.key_id, u.value, nullif(u.link, '')::uuid as link, u.kind, u.members, t.id as cand, u.says
			from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::text[], $6::bool[], $7::text[], $8::text[])
				with ordinality as u(service, key_id, value, link, kind, members, cand, says, n)
			join property_type_in_effect() t on t.name = u.cand
		), hits as materialized (
			-- Each hit carries what was asked, so nothing below joins back to ask:
			-- the planner cannot know how many there are, and compares each with each.
			select ask.*, v.component_id, v.system_id, null::uuid as rel
			from ask join match_value v on v.value = ask.says and v.key_id = ask.cand
			where (v.component_id is not null) = (ask.kind = 'component' or ask.members)
			union all
			select ask.*, r.downstream_component_id, r.downstream_system_id, r.id
			from ask join service_record_field f on f.field_value = ask.says and f.field_key_id = ask.cand
			join observation_relationship r on r.upstream_component_id = f.service_id and r.key_id = f.key_id and r.value = f.value and r.ended_at is null
			where (r.downstream_component_id is not null) = (ask.kind = 'component' or ask.members)
			  and not exists (select 1 from match_value v where v.owner_id = coalesce(r.downstream_component_id, r.downstream_system_id)
				and v.key_id = ask.cand and v.value is not null)
		), `+soundLinksSQL+`, good as materialized (
			select h.*,
				case when h.rel is null then exists (select 1 from match_value o
						where o.owner_id = coalesce(h.component_id, h.system_id) and o.key_id = h.cand and o.value <> h.says)
					else exists (select 1 from observation_relationship r
						join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value and f.field_key_id = h.cand
						where r.ended_at is null and f.field_value <> h.says and r.id is distinct from h.link
						  and (r.downstream_component_id = h.component_id or r.downstream_system_id = h.system_id)) end as torn
			from hits h left join sound on sound.rel = h.rel
			where h.rel is null or (sound.rel is not null and (h.link is null or not h.link = any(sound.through)))
		), aimed as (
			select n, service, key_id, value, component_id as component, null::uuid as system, rel, torn from good where kind = 'component'
			union all
			select n, service, key_id, value, null, system_id, rel, torn from good where kind = 'system' and not members
			union all
			select g.n, g.service, g.key_id, g.value, null, m.system_id, g.rel, g.torn from good g join system_member m on m.component_id = g.component_id where g.members
		)
		select a.n, coalesce(a.component, a.system)::text,
			coalesce((array_agg(a.rel::text order by a.rel) filter (where a.rel is not null))[1], ''),
			bool_or(a.rel is null), bool_and(a.torn),
			exists (select 1 from observation_relationship e where e.upstream_component_id = a.service and e.key_id = a.key_id and e.value = a.value
				and e.by = 'match' and e.ended_at is not null
				and (e.downstream_component_id = a.component or e.downstream_system_id = a.system))
		from aimed a
		where a.component is distinct from a.service and match_scope_holds(a.service, a.component, a.system)
		group by a.n, a.component, a.system, a.service, a.key_id, a.value
		order by 1, 2`, services, keyIDs, values, links, kinds, members, cands, says)
	if err != nil {
		return nil, fmt.Errorf("storage: look up what records match: %w", err)
	}
	defer rows.Close()
	out := make([][]matchCandidate, len(asks))
	for rows.Next() {
		var n int
		var c matchCandidate
		var own bool
		if err := rows.Scan(&n, &c.id, &c.proof, &own, &c.torn, &c.ended); err != nil {
			return nil, fmt.Errorf("storage: look up what records match: %w", err)
		}
		if own {
			c.proof = ""
		}
		out[n-1] = append(out[n-1], c)
	}
	return out, rows.Err()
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
			select u.n, nullif(u.link, '')::uuid, u.cand, m.component_id, true, t.id, t.name
			from unnest($1::bigint[], $2::text[], $3::uuid[], $4::text[], $5::text[]) as u(n, link, cand, kind, key) join property_type_in_effect() t on t.name = u.key
			join system_member m on m.system_id = u.cand where u.kind = 'system'
		), hits as materialized (
			select w.*, v.value as says, null::uuid as rel from want w join match_value v on v.owner_id = w.owner and v.key_id = w.key_id where v.value is not null
			union all
			select w.*, f.field_value, r.id from want w
			join observation_relationship r on (r.downstream_component_id = w.owner or r.downstream_system_id = w.owner) and r.ended_at is null
			join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value and f.field_key_id = w.key_id
			where not exists (select 1 from match_value v where v.owner_id = w.owner and v.key_id = w.key_id and v.value is not null)
		), `+soundLinksSQL+`
		select h.n, h.cand::text, h.owner::text, h.member, h.name, min(h.says)
		from hits h left join sound on sound.rel = h.rel
		where h.rel is null or (sound.rel is not null and (h.link is null or not h.link = any(sound.through)))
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
	for rows.Next() {
		var a ask
		var owner, key, says string
		var member bool
		if err := rows.Scan(&a.n, &a.cand, &owner, &member, &key, &says); err != nil {
			return nil, fmt.Errorf("storage: read what a match line asks of its candidates: %w", err)
		}
		if !member {
			if own[a] == nil {
				own[a] = map[string]string{}
			}
			own[a][key] = says
			continue
		}
		if members[a] == nil {
			members[a] = map[string]map[string]string{}
		}
		if members[a][owner] == nil {
			members[a][owner] = map[string]string{}
		}
		members[a][owner][key] = says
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
				// said of it whatever else the line asks.
				kept = append(kept, c)
				continue
			}
			a := ask{int64(i), c.id}
			in := match.Candidate{Own: own[a]}
			for _, m := range members[a] {
				in.Members = append(in.Members, m)
			}
			ok, err := l.Holds(r.fields, in)
			if err != nil {
				// A line that cannot be evaluated finds nothing, and fails no
				// other record.
				slog.Warn("a match line failed on a candidate", "facility", "match", "line", l.Source, "error", err.Error())
				continue
			}
			if ok {
				kept = append(kept, c)
			}
		}
		out[i] = kept
	}
	return out, nil
}

// writeMatches links each record one candidate was found for and that has no
// link yet, with its management relationship when the driver manages by the
// same record key, and keeps what was found for every record. A link a record
// already has is left where it is, whoever made it: what was found is kept
// beside it, so the link can say the match disagrees.
func writeMatches(ctx context.Context, tx pgx.Tx, recs []*matchRecord) (int, error) {
	if len(recs) == 0 {
		return 0, nil
	}
	linked, err := linkMatched(ctx, tx, recs)
	if err != nil {
		return 0, err
	}
	if err := manageMatched(ctx, tx, recs); err != nil {
		return 0, err
	}
	var services, keyIDs, values, outcomes, lines, fields, says, kinds, cands []string
	var found []int32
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
		services, keyIDs, values = append(services, r.service), append(keyIDs, r.keyID), append(values, r.value)
		outcomes, lines, fields, says = append(outcomes, r.outcome), append(lines, line), append(fields, field), append(says, r.fields[field])
		kinds, found, cands = append(kinds, kind), append(found, int32(len(r.found))), append(cands, pgTextArray(ids))
	}
	if _, err := tx.Exec(ctx, `
		update service_record s set outcome = u.outcome, line = nullif(u.line, ''), field_key_id = t.id, field_value = nullif(u.says, ''),
			target_kind = nullif(u.kind, ''), found = u.found, candidate_ids = u.cands::uuid[], decided_at = now()
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::int[], $10::text[])
			as u(service, key_id, value, outcome, line, field, says, kind, found, cands)
		left join property_type_in_effect() t on t.name = u.field
		where s.service_id = u.service and s.key_id = u.key_id and s.value = u.value`,
		services, keyIDs, values, outcomes, lines, fields, says, kinds, found, cands); err != nil {
		return 0, fmt.Errorf("storage: keep what the records matched: %w", err)
	}
	// A record that is neither linked nor unmatched is gone: its link ended and
	// the service has not named it since.
	if _, err := tx.Exec(ctx, `delete from service_record s using unnest($1::uuid[], $2::uuid[], $3::text[]) as u(service, key_id, value)
		where s.service_id = u.service and s.key_id = u.key_id and s.value = u.value
			and not exists (select 1 from observation_relationship r where r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value and r.ended_at is null)
			and not exists (select 1 from unmatched_record m where m.observed_by_id = s.service_id and m.key_id = s.key_id and m.value = s.value)`,
		services, keyIDs, values); err != nil {
		return 0, fmt.Errorf("storage: let go of records nothing names: %w", err)
	}
	return linked, nil
}

// linkMatched writes the observation relationship of every record that
// matched one thing and has none, and lets go of its unmatched record. The
// scope is asked again in the statement that writes, so a service or a
// candidate moved since the lookup is read where it is now. A match link
// whose proof has ended stands on the proof found now.
func linkMatched(ctx context.Context, tx pgx.Tx, recs []*matchRecord) (int, error) {
	var services, keyIDs, values, kinds, targets []string
	var again, onLines, onProofs []string
	byRecord := map[[3]string]*matchRecord{}
	for _, r := range recs {
		if r.outcome != MatchMatched {
			continue
		}
		c := r.found[0]
		if r.link != "" {
			if r.by == relationship.ByMatch && r.target == c.id {
				again, onLines, onProofs = append(again, r.link), append(onLines, r.line.Source), append(onProofs, c.proof)
			}
			continue
		}
		byRecord[[3]string{r.service, r.keyID, r.value}] = r
		services, keyIDs, values = append(services, r.service), append(keyIDs, r.keyID), append(values, r.value)
		kinds, targets = append(kinds, r.line.Kind), append(targets, c.id)
	}
	if len(again) > 0 {
		if _, err := tx.Exec(ctx, `
			update observation_match m set line = u.line, proof_relationship_id = nullif(u.proof, '')::uuid
			from unnest($1::uuid[], $2::text[], $3::text[]) as u(id, line, proof)
			where m.relationship_id = u.id and m.proof_relationship_id is not null
				and not exists (select 1 from observation_relationship p where p.id = m.proof_relationship_id and p.ended_at is null)`,
			again, onLines, onProofs); err != nil {
			return 0, fmt.Errorf("storage: stand a match on its proof again: %w", err)
		}
	}
	if len(services) == 0 {
		return 0, nil
	}
	rows, err := tx.Query(ctx, `
		insert into observation_relationship (upstream_component_id, upstream_instance, downstream_component_id, downstream_system_id, key_id, value, by)
		select u.service, u.value, t.component, t.system, u.key_id, u.value, '`+relationship.ByMatch+`'
		from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::uuid[]) as u(service, key_id, value, kind, target)
		cross join lateral (select case when u.kind = 'component' then u.target end as component, case when u.kind = 'system' then u.target end as system) t
		where match_scope_holds(u.service, t.component, t.system)
		order by u.service, u.key_id, u.value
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
	if _, err := tx.Exec(ctx, `insert into observation_match (relationship_id, line, proof_relationship_id)
		select u.id, u.line, nullif(u.proof, '')::uuid from unnest($1::uuid[], $2::text[], $3::text[]) as u(id, line, proof)`, ids, lines, proofs); err != nil {
		return 0, fmt.Errorf("storage: keep what the links stand on: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from unmatched_record m using observation_relationship r
		where r.id = any($1::uuid[]) and m.observed_by_id = r.upstream_component_id and m.key_id = r.key_id and m.value = r.value`, ids); err != nil {
		return 0, fmt.Errorf("storage: let go of the unmatched records: %w", err)
	}
	return len(ids), nil
}

// manageMatched makes the management relationship beside a match's own link,
// when the driver manages by the same record key. It hands out no right to
// send: a command through it takes command:issue on both components
// (chooseManager). One a person ended is not made again, and one that would
// have two components manage each other is not made.
func manageMatched(ctx context.Context, tx pgx.Tx, recs []*matchRecord) error {
	var links []string
	for _, r := range recs {
		if r.manages && r.by == relationship.ByMatch && r.outcome == MatchMatched && r.target == r.found[0].id {
			links = append(links, r.link)
		}
	}
	if len(links) == 0 {
		return nil
	}
	if err := lockAdvisory(ctx, tx, "relationship:"+relationship.TypeManagement); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		with recursive o as materialized (
			select * from observation_relationship where id = any($1::uuid[]) and downstream_component_id is not null
		), up(service, id) as (
			select distinct o.upstream_component_id, o.upstream_component_id from o
			union
			select up.service, m.upstream_component_id from up join management_relationship m on m.downstream_component_id = up.id and m.ended_at is null
		)
		insert into management_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
		select o.upstream_component_id, o.value, o.downstream_component_id, o.key_id, o.value, '`+relationship.ByMatch+`'
		from o
		where not exists (select 1 from up where up.service = o.upstream_component_id and up.id = o.downstream_component_id)
			and not exists (select 1 from management_relationship m where m.upstream_component_id = o.upstream_component_id and m.key_id = o.key_id
				and m.value = o.value and (m.ended_at is null or (m.by = 'match' and m.downstream_component_id = o.downstream_component_id)))
		order by o.upstream_component_id, o.value
		on conflict do nothing`, links); err != nil {
		return fmt.Errorf("storage: manage what matched: %w", err)
	}
	return nil
}
