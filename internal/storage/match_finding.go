package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/match"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// What the matching pass found, as a person reads it (#3760). The pass keeps
// its answer with each record (service_record), so reading it evaluates
// nothing. The words are made here, so the API, the CLI and the console say
// the same thing. A component or system the caller may not view is counted
// and never named.

// MatchFinding is what the driver's match found for a record.
type MatchFinding struct {
	// Outcome is the pass's answer, one of the Match constants.
	Outcome string
	// Line is the match line that decided, or the first one tried.
	Line string
	// Field is the property that line looks things up by, as an operator
	// reads it: "Serial number".
	Field string
	// Found counts what the line found, and Candidates names those of them
	// the caller may view.
	Found      int
	Candidates []MatchedThing
	// DiffersFromLink is a live link the match now says something else of:
	// another component or system, or none, or more than one.
	DiffersFromLink bool
	// Reason says it in a sentence, empty when there is nothing to say.
	Reason string
}

// MatchedThing is one component or system a match found.
type MatchedThing struct{ Kind, ID, Name, Label string }

// RecordField is one thing a service says of what a record is about.
type RecordField struct{ Key, Label, Value string }

// recordAsk is a record to read the finding of. Its key is a property
// type's name, read as the one in effect, or a uuid, read as that row: a
// record kept under a key since shadowed by another of its name is still
// its own record.
type recordAsk struct{ service, key, value string }

// recordFinding is what is kept for a record, before it is worded.
type recordFinding struct {
	MatchFinding
	says []RecordField
	// said is the value of the field the line looked up.
	said string
	kind string
	// atLocation is a service that matches only at its location and below.
	atLocation bool
	// first is a first match that waits in Approvals (#3889), and rejected one
	// a person said no to there.
	first, rejected bool
	targets         []string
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
			select s.service as id, component_chain_place(s.service) is not null as at_location,
				exists (select 1 from component c join product p on p.id = c.product_id join driver d on d.id = p.driver_id
					where c.id = s.service and d.spec @? '$.provides[*].match[*]') as matches
			from (select distinct service from ask) s
		)
		select ask.n, case when svc.matches then coalesce(s.outcome, '') else '' end, coalesce(s.line, ''), coalesce(ft.label, ''), coalesce(s.said_value, ''),
			coalesce(s.target_kind, ''), s.found, svc.at_location, s.first_match,
			s.first_match and exists (select 1 from approval_rejection j where j.kind = '`+ApprovalFirstMatch+`' and j.service_id = s.service_id
				and j.key_id = s.key_id and j.value = s.value and j.target_ids = s.candidate_ids[1:1]),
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
		left join property_type ft on ft.id = s.field_key_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read what records matched: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		f := &recordFinding{}
		var says, things [][]string
		if err := rows.Scan(&n, &f.Outcome, &f.Line, &f.Field, &f.said, &f.kind, &f.Found, &f.atLocation, &f.first, &f.rejected, &f.targets, &says, &things); err != nil {
			return nil, fmt.Errorf("storage: read what records matched: %w", err)
		}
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
// the service says it is and why nothing matched it.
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
			us[i].Match = &MatchFinding{Outcome: MatchNoField, Reason: "The service did not say its " + orList(labels) + ", which the driver matches by"}
		case f.Outcome != "":
			f.Reason = f.reason()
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
		if r.EndedAt != nil || r.Key == "" {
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
			if f.Reason = f.reason(); f.Outcome == MatchMatched {
				f.Reason = "The driver matches it to another " + f.kind + ", by " + f.lookedUp()
			}
			r.Match = &f.MatchFinding
		} else if byMatch {
			r.Match = &MatchFinding{Outcome: MatchMatched}
			if f != nil {
				r.Match.Line, r.Match.Field = f.Line, f.Field
			}
		}
		// The line that made the link is the one to show on it.
		if line := lines[r.ID]; line != "" {
			r.Match.Line = line
			if l, err := match.Compile(line, r.DownstreamKind); err == nil {
				r.Match.Field = labels[l.Lookup.Record]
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

// lookedUp is the field the line looked up and its value: "serial number X".
func (f *recordFinding) lookedUp() string { return inSentence(f.Field) + " " + f.said }

// reason is the finding in a sentence. It says it or this, and never record:
// the word means nothing to the person reading it.
func (f *recordFinding) reason() string {
	l, err := match.Compile(f.Line, f.kind)
	if err != nil {
		l = &match.Line{Whole: true}
	}
	has := "has"
	if l.Members {
		has = "has a component with"
	}
	if !l.Whole {
		// The line asks more than the one field, so having it is not enough.
		has = "matches by"
	}
	where := ""
	if f.atLocation {
		where = " in this service's location"
	}
	switch f.Outcome {
	case MatchMatched:
		if !f.first {
			return ""
		}
		waits := "It waits in Approvals"
		if f.rejected {
			waits = "A person rejected this match"
		}
		return waits + ". One " + f.kind + where + " " + has + " " + f.lookedUp()
	case MatchNone:
		return "No " + f.kind + where + " " + has + " " + f.lookedUp()
	case MatchSeveral:
		// The pass stops counting past 20.
		return "More than one " + f.kind + where + " " + has + " " + f.lookedUp()
	case MatchShared:
		return "Something else this service reports has " + f.lookedUp() + " too, so neither is proposed"
	case MatchDisagrees:
		thing := "The " + f.kind + " with " + f.lookedUp()
		if l.Members {
			thing = "The component with " + f.lookedUp()
		}
		return thing + " also has another " + inSentence(f.Field)
	case MatchUnlinked:
		return "A person ended its link to the " + f.kind + " with " + f.lookedUp() + ", so it is not proposed again"
	case MatchNoLocation:
		return "This service is inside another component and neither has a location, so it can match nothing. Give it a location"
	case MatchLoop:
		return "The component with " + f.lookedUp() + " already manages this service, so this service does not manage it back"
	}
	return ""
}

// same says what a first match found the same on both sides, for whoever
// approves it: "Same serial number, SN4".
func (f *recordFinding) same() string {
	l, err := match.Compile(f.Line, f.kind)
	if err != nil {
		l = &match.Line{Whole: true}
	}
	what := "ame " + inSentence(f.Field) + ", " + f.said
	if l.Members {
		what = "A component in it has the s" + what
	} else {
		what = "S" + what
	}
	if !l.Whole {
		what += ", and the rest of the driver's match line fits"
	}
	return what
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
			out[key] = append(out[key], inSentence(labels[l.Lookup.Record]))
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
