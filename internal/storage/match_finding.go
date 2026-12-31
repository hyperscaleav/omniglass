package storage

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/match"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// What the matching pass found, as a person reads it (#3760). The pass keeps
// its answer with each record (service_record), so reading it evaluates
// nothing. It is facts and no sentence: what was looked up, what came of it, and
// the other things involved, so the API, the CLI and the console say the same. A
// component or system the caller may not view is counted and never named.

// MatchFinding is what the driver's match found for a record.
type MatchFinding struct {
	// Outcome is the pass's answer, one of the Match constants.
	Outcome string
	// Line is the match line that decided, or the first one tried.
	Line string
	// MatchedOn is what that line looks things up by. When the service said none
	// of what its driver compares (MatchNoField), it is every field the driver
	// would take and no value.
	MatchedOn LookedUp
	// Found counts what the line found, and Candidates names those of them
	// the caller may view.
	Found      int
	Candidates []MatchedThing
	// DiffersFromLink is a live link the match now says something else of:
	// another component or system, or none, or more than one.
	DiffersFromLink bool
	// AlsoOn names the first few other records of the same service that are on
	// the one thing a shared record fits, and AlsoOnCount counts them all. One
	// linked to something the caller may not view is not named: AlsoOnHidden
	// counts those.
	AlsoOn       []string
	AlsoOnCount  int
	AlsoOnHidden int
	// Pending is a proposal that waits in Approvals, and Rejected one a person
	// rejected there.
	Pending, Rejected bool
}

// LookedUp is a field, as an operator reads it ("Serial number"), and its value.
type LookedUp struct{ Field, Value string }

// alsoOnKept is how many other records a finding names.
const alsoOnKept = 5

// MatchedThing is one component or system a match found.
type MatchedThing struct{ Kind, ID, Name, Label string }

// RecordField is one thing a service says of what a record is about.
type RecordField struct{ Key, Label, Value string }

// recordAsk is a record to read the finding of. Its key is a property
// type's name, read as the one in effect, or a uuid, read as that row: a
// record kept under a key since shadowed by another of its name is still
// its own record.
type recordAsk struct{ service, key, value string }

// recordFinding is what is kept for a record: the finding, what the service
// says of it, and every target found, those the caller may not view too.
type recordFinding struct {
	MatchFinding
	says    []RecordField
	targets []string
}

// readFindings reads what is kept for each record, in the order asked, nil for
// one the service has said no compared field of. A service whose driver
// matches nothing any more has its fields, with no outcome.
func readFindings(ctx context.Context, q querier, asks []recordAsk, components, systems scope.Set) ([]*recordFinding, error) {
	out := make([]*recordFinding, len(asks))
	if len(asks) == 0 {
		return out, nil
	}
	var services, keys, values []string
	for _, a := range asks {
		services, keys, values = append(services, a.service), append(keys, a.key), append(values, a.value)
	}
	cf := newNamedReadFilter(componentTable, components, 4, "vis_comp")
	sf := newNamedReadFilter(systemTable, systems, 4+len(cf.Args), "vis_sys")
	args := append(append([]any{services, keys, values}, cf.Args...), sf.Args...)
	// What a record is on is shared by the whole service, so each such thing's
	// records are read once, not once for each record on it. They are what the
	// pass calls shared (markShared), read by the same two indexes. One is named
	// when it has no link, since the service's own list shows it, or when the
	// caller may view what it is linked to, as the relationship list shows it.
	with := joinReadFilters(cf, sf)
	if with == "" {
		with = "with "
	} else {
		with += ", "
	}
	rows, err := q.Query(ctx, with+`ask as materialized (
			select u.n, u.service, coalesce(p.id, e.id) as key_id, u.value
			from unnest($1::uuid[], $2::text[], $3::text[]) with ordinality as u(service, key, value, n)
			left join property_type p on p.id = case when u.key ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' then u.key::uuid end
			left join property_type_in_effect() e on e.name = u.key
			where coalesce(p.id, e.id) is not null
		), svc as materialized (
			select s.service as id,
				exists (select 1 from component c join product p on p.id = c.product_id join driver d on d.id = p.driver_id
					where c.id = s.service and d.spec @? '$.provides[*].match[*]') as matches
			from (select distinct service from ask) s
		), one as materialized (
			select distinct s.service_id, s.candidate_ids[1] as target from ask
			join service_record s on s.service_id = ask.service and s.key_id = ask.key_id and s.value = ask.value and s.outcome = 'shared'
		), alike as materialized (
			select one.service_id, one.target, (array_agg(v.value order by v.value) filter (where v.shown))[1:`+strconv.Itoa(alsoOnKept+1)+`] as names,
				count(*)::int as n, (count(*) filter (where not v.shown))::int as hidden
			from one cross join lateral (
				select x.key_id, x.value, not exists (select 1 from manages_relationship l
					where l.upstream_component_id = one.service_id and l.key_id = x.key_id and l.value = x.value and l.ended_at is null
						and not coalesce(case when l.downstream_component_id is not null then `+cf.Pred("l.downstream_component_id")+` else `+sf.Pred("l.downstream_system_id")+` end, false)) as shown
				from (
				select o.key_id, o.value from service_record o
				where o.service_id = one.service_id and o.candidate_ids[1] = one.target and o.outcome in ('matched', 'shared')
				union
				select r.key_id, r.value from manages_relationship r
				where r.downstream_component_id = one.target and r.upstream_component_id = one.service_id and r.ended_at is null
				union
				select r.key_id, r.value from manages_relationship r
				where r.downstream_system_id = one.target and r.upstream_component_id = one.service_id and r.ended_at is null) x) v
			group by 1, 2
		)
		select ask.n, case when svc.matches then coalesce(s.outcome, '') else '' end, coalesce(s.line, ''), coalesce(ft.label, ''), coalesce(s.said_value, ''),
			s.found, coalesce((array_remove(alike.names, s.value))[1:`+strconv.Itoa(alsoOnKept)+`], '{}'), coalesce(alike.n - 1, 0), coalesce(alike.hidden, 0),
			waits.kind is not null, `+rejectedSQL("waits.kind", "s.service_id", "s.key_id", "s.value", "case waits.kind when '"+ApprovalAmbiguousMatch+"' then s.candidate_ids else s.candidate_ids[1:1] end")+`,
			s.candidate_ids::text[],
			array(select array[f.name, f.label, sf.said_value] from service_record_field sf join property_type f on f.id = sf.field_key_id
				where sf.service_id = s.service_id and sf.key_id = s.key_id and sf.value = s.value and sf.field_key_id <> s.key_id and sf.compared
				order by case f.name when 'manufacturer' then 0 when 'model-number' then 1 else 2 end, f.label, f.name),
			array(select array[x.kind, x.id, x.name, x.label] from (
				select 'component' as kind, c.id::text as id, c.name, coalesce(c.label, '') as label from component c where c.id = any(s.candidate_ids) and `+cf.Pred("c.id")+`
				union all
				select 'system', y.id::text, y.name, coalesce(y.label, '') from system y where y.id = any(s.candidate_ids) and `+sf.Pred("y.id")+`) x order by x.name, x.id)
		from ask join svc on svc.id = ask.service
		join service_record s on s.service_id = ask.service and s.key_id = ask.key_id and s.value = ask.value
		cross join lateral (select `+waitsAsSQL+` as kind) waits
		left join alike on s.outcome = 'shared' and alike.service_id = s.service_id and alike.target = s.candidate_ids[1]
		left join property_type ft on ft.id = s.field_key_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read what records matched: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		f := &recordFinding{}
		var says, things [][]string
		var proposed, rejected bool
		if err := rows.Scan(&n, &f.Outcome, &f.Line, &f.MatchedOn.Field, &f.MatchedOn.Value, &f.Found, &f.AlsoOn, &f.AlsoOnCount, &f.AlsoOnHidden, &proposed, &rejected, &f.targets, &says, &things); err != nil {
			return nil, fmt.Errorf("storage: read what records matched: %w", err)
		}
		f.Pending, f.Rejected = proposed && !rejected, proposed && rejected
		for _, s := range says {
			f.says = append(f.says, RecordField{Key: s[0], Label: s[1], Value: s[2]})
		}
		for _, c := range things {
			f.Candidates = append(f.Candidates, MatchedThing{Kind: c[0], ID: c[1], Name: c[2], Label: c[3]})
		}
		out[n-1] = f
	}
	return out, rows.Err()
}

// fillUnmatchedFindings says, on each unmatched record of one service, what
// the service says it is and what the match found for it.
func fillUnmatchedFindings(ctx context.Context, q querier, serviceID string, us []UnmatchedRecord, components, systems scope.Set) error {
	asks := make([]recordAsk, len(us))
	for i, u := range us {
		asks[i] = recordAsk{serviceID, u.Key, u.Value}
	}
	found, err := readFindings(ctx, q, asks, components, systems)
	if err != nil {
		return err
	}
	compared, err := comparedLabels(ctx, q, serviceID)
	if err != nil {
		return err
	}
	for i := range us {
		f := found[i]
		if f != nil {
			us[i].Says = f.says
		}
		labels, matches := compared[us[i].Key]
		switch {
		case !matches:
		case f == nil, f.Outcome == MatchNoField:
			us[i].Match = &MatchFinding{Outcome: MatchNoField, MatchedOn: LookedUp{Field: orList(labels)}}
		case f.Outcome != "":
			us[i].Match = &f.MatchFinding
		}
	}
	return nil
}

// fillRelationshipFindings says, on each live relationship on a record, what
// the driver's match says of it now: by which line it was made when a match
// made it, and, whoever made it, when the match finds another component or
// system instead.
func fillRelationshipFindings(ctx context.Context, q querier, rels []*Relationship, components, systems scope.Set) error {
	var on []*Relationship
	var asks []recordAsk
	var made []string
	for _, r := range rels {
		// What the match says names fields of the record and of what it matched,
		// so a row with a closed end says nothing of it (ADR-4472).
		if r.EndedAt != nil || r.Key == "" || r.UpstreamHidden || r.DownstreamHidden {
			continue
		}
		on, asks = append(on, r), append(asks, recordAsk{r.UpstreamID, r.Key, r.Value})
		if r.By == relationship.ByMatch {
			made = append(made, r.ID)
		}
	}
	found, err := readFindings(ctx, q, asks, components, systems)
	if err != nil {
		return err
	}
	lines := map[string]string{}
	var labels map[string]string
	if len(made) > 0 {
		rows, err := q.Query(ctx, `select relationship_id::text, line from manages_match where relationship_id = any($1::uuid[])`, made)
		if err != nil {
			return fmt.Errorf("storage: read the lines that made links: %w", err)
		}
		var id, line string
		if _, err := pgx.ForEachRow(rows, []any{&id, &line}, func() error { lines[id] = line; return nil }); err != nil {
			return fmt.Errorf("storage: read the lines that made links: %w", err)
		}
		if labels, err = propertyLabels(ctx, q); err != nil {
			return err
		}
	}
	for i, r := range on {
		byMatch, f := r.By == relationship.ByMatch, found[i]
		if f != nil && f.disagreesWith(r.DownstreamID, byMatch) {
			f.DiffersFromLink = true
			// Which other records are on the same thing is for the service's own
			// list, which takes update on it: a link is read by more people.
			f.AlsoOn, f.AlsoOnCount, f.AlsoOnHidden = nil, 0, 0
			r.Match = &f.MatchFinding
		} else if byMatch {
			r.Match = &MatchFinding{Outcome: MatchMatched}
			if f != nil {
				r.Match.Line, r.Match.MatchedOn = f.Line, f.MatchedOn
			}
		}
		// The line that made the link is the one to show on it.
		if line := lines[r.ID]; line != "" && line != r.Match.Line {
			r.Match.Line = line
			if l, err := match.Compile(line, r.DownstreamKind); err == nil {
				r.Match.MatchedOn = LookedUp{Field: labels[l.Lookup.Record]}
			}
		}
	}
	return nil
}

// disagreesWith reports whether the finding speaks against a live link. A link
// a person made stands on that person's word, so only another component or
// system speaks against it. One a match made also does when nothing, or more
// than one thing, matches now. A service that has stopped sending the field
// says nothing either way.
func (f *recordFinding) disagreesWith(target string, byMatch bool) bool {
	switch f.Outcome {
	case "", MatchNoField:
		return false
	case MatchMatched:
		return len(f.targets) > 0 && f.targets[0] != target
	default:
		return byMatch
	}
}

// comparedLabels is the labels of the fields a service's driver looks records
// up by, for each record key it has match lines for.
func comparedLabels(ctx context.Context, q querier, serviceID string) (map[string][]string, error) {
	var raw []byte
	err := q.QueryRow(ctx, `select coalesce((select d.spec from component c join product p on p.id = c.product_id join driver d on d.id = p.driver_id
		where c.id = $1 and d.spec @? '$.provides[*].match[*]'), 'null')`, serviceID).Scan(&raw)
	if err != nil {
		return nil, fmt.Errorf("storage: read the service's match lines: %w", err)
	}
	out := map[string][]string{}
	if string(raw) == "null" {
		return out, nil
	}
	sp, err := driver.Parse(raw)
	if err != nil {
		// matchDrivers logs it and matches nothing.
		return out, nil
	}
	labels, err := propertyLabels(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, key := range sp.MatchRecordKeys() {
		lines, err := sp.MatchLines(key)
		if err != nil {
			return map[string][]string{}, nil
		}
		out[key] = []string{}
		for _, l := range lines {
			label := labels[l.Lookup.Record]
			if len(out[key]) > 0 {
				label = inSentence(label)
			}
			out[key] = append(out[key], label)
		}
	}
	return out, nil
}

// propertyLabels is what an operator reads for each property type, by name.
func propertyLabels(ctx context.Context, q querier) (map[string]string, error) {
	rows, err := q.Query(ctx, `select name, label from property_type_in_effect()`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the labels of compared fields: %w", err)
	}
	labels := map[string]string{}
	var name, label string
	if _, err := pgx.ForEachRow(rows, []any{&name, &label}, func() error { labels[name] = label; return nil }); err != nil {
		return nil, fmt.Errorf("storage: read the labels of compared fields: %w", err)
	}
	return labels, nil
}

// inSentence lowers a label's first letter inside a sentence, and leaves one
// that starts with an abbreviation: "serial number", "MAC address".
func inSentence(label string) string {
	if len(label) < 2 || strings.ToUpper(label[:2]) == label[:2] {
		return label
	}
	return strings.ToLower(label[:1]) + label[1:]
}
