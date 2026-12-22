package storage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// The matching pass's findings as approvals (#3761). Nothing here is written
// by the pass: each item is read from what it keeps for a record
// (service_record) beside the record's live manages relationship, so an item
// is there exactly while the finding is, and goes the moment the record links
// or the match changes its mind. A rejection is the one thing kept
// (approval_rejection), for the targets rejected, so the item comes back only
// when the match finds something else.
//
// Seeing a record's item takes update on its service (component:update): the
// write a match costs there, which is what opens the service's unmatched
// records too (ADR-3624 decision 9). Approving one also takes update on what
// it links to, and for a move, on what it is linked to now: what making the
// link by hand takes, so a record that waits because nobody who could make the
// link is known to have typed its value (typed_match, #3889) is approved only
// by someone who could.

type recordApprovals struct{}

func (recordApprovals) Kinds() []string {
	return []string{ApprovalAmbiguousMatch, ApprovalLinkMove, ApprovalRePoint, ApprovalTypedMatch}
}

// recordItem is one record item: the kind, the record, and for a move or a
// re-point the one target it moves the link to and the link it ends. Naming
// the link means an item whose link a person changed since it was read is a
// different item, so approving the old one ends nothing the approver was not
// shown.
type recordItem struct {
	kind, service, keyID, value, target, ends string
}

// id addresses the item. The target and the link are in it only as a digest
// of the two (#3835): either may sit outside its reader's read, so the id
// never carries their uuids. Decide reads the record's item again under its
// lock and takes the one whose digest the id holds.
func (it recordItem) id() string {
	return strings.Join([]string{it.kind, it.service, it.keyID, base64.RawURLEncoding.EncodeToString([]byte(it.value)), it.moveDigest()}, string(approvalSep))
}

// moveDigest is the digest of a move's or a re-point's target and link,
// empty for an item with neither.
func (it recordItem) moveDigest() string {
	if it.target == "" && it.ends == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(it.target + "/" + it.ends))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// parsedRecordItem is what an item's id says: the record, and for a move or
// a re-point the digest of its target and link.
type parsedRecordItem struct {
	kind, service, keyID, value, digest string
}

// moveDigestLen is the length of a digest as an id spells it.
var moveDigestLen = base64.RawURLEncoding.EncodedLen(16)

func parseRecordItem(id string) (parsedRecordItem, bool) {
	parts := strings.Split(id, string(approvalSep))
	if len(parts) != 5 || !isUUID(parts[1]) || !isUUID(parts[2]) || (parts[4] != "" && len(parts[4]) != moveDigestLen) {
		return parsedRecordItem{}, false
	}
	// A value Postgres cannot hold as text (a NUL, or bytes that are not
	// UTF-8) is no record's: not found, rather than an error on the lock.
	value, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(value) == 0 || slices.Contains(value, 0) || !utf8.Valid(value) {
		return parsedRecordItem{}, false
	}
	it := parsedRecordItem{kind: parts[0], service: parts[1], keyID: parts[2], value: string(value), digest: parts[4]}
	if (it.kind == ApprovalAmbiguousMatch) != (it.digest == "") {
		return parsedRecordItem{}, false
	}
	return it, true
}

// waitingRecordsSQL reads, for the services in $1, each record that waits
// for approval, as kind, record, the link it would end (empty for none), its
// targets and when the pass decided. A record narrows it to one ($2..$4), a
// kind to that kind ($5), and locations to the items with a target or a
// current link placed in one of them ($6), all ahead of the bound, so a
// filter searches every item. placed works out where each distinct target
// is once (a walk up its parents and systems), not once for each item that
// names it. waiting is not materialized, so a record's filter ($2..$4)
// still narrows each of its parts rather than every record of the service
// being read first. live is not materialized: each lookup in it folds into an index probe
// by the record or the service (manages_relationship_upstream_record_idx),
// rather than reading every live link in the fleet once per item decided.
var waitingRecordsSQL = `
	with live as not materialized (
		select r.* from manages_relationship r where r.ended_at is null
	), waiting as not materialized (
		select 'ambiguous_match'::text as kind, s.service_id, s.key_id, s.value, null::uuid as link, s.candidate_ids as targets, s.decided_at
		from service_record s
		where s.outcome = 'several' and s.service_id = any($1::uuid[])
		  and not exists (select 1 from live r where r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value)
		union all
		select 'link_move', s.service_id, s.key_id, s.value, r.id, s.candidate_ids[1:1], s.decided_at
		from service_record s join live r on r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value
		where s.outcome = 'matched' and s.moved and s.service_id = any($1::uuid[])
		  and coalesce(r.downstream_component_id, r.downstream_system_id) <> s.candidate_ids[1]
		union all
		select 'typed_match', s.service_id, s.key_id, s.value, null::uuid, s.candidate_ids[1:1], s.decided_at
		from service_record s
		where s.outcome = 'typed' and s.service_id = any($1::uuid[])
		  and not exists (select 1 from live r where r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value)
		union all
		select 're_point', s.service_id, s.key_id, s.value, o.id, s.candidate_ids[1:1], s.decided_at
		from service_record s cross join lateral (
			select (array_agg(o.id))[1] as id, count(*) as n from live o
			where o.upstream_component_id = s.service_id
			  and (o.downstream_component_id = s.candidate_ids[1] or o.downstream_system_id = s.candidate_ids[1])) o
		where s.outcome = 'shared' and s.service_id = any($1::uuid[]) and o.n = 1
		  and not exists (select 1 from live r where r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value)
	), placed as materialized (
		select t.id from (
			select distinct t.id from waiting w left join manages_relationship r on r.id = w.link
			cross join unnest(w.targets || array[coalesce(r.downstream_component_id, r.downstream_system_id)]) t(id)
			where $6::uuid[] is not null and t.id is not null) t
		where coalesce(component_place(t.id), system_place(t.id)) = any($6::uuid[])
	)
	select w.kind, w.service_id::text, w.key_id::text, t.name, w.value, coalesce(w.link::text, ''), w.targets::text[], coalesce(w.decided_at, now()),
		coalesce(coalesce(r.downstream_component_id, r.downstream_system_id)::text, ''), coalesce(r.by, ''), coalesce(r.value, ''), coalesce(s.target_kind, '')
	from waiting w
	join property_type t on t.id = w.key_id
	join service_record s on s.service_id = w.service_id and s.key_id = w.key_id and s.value = w.value
	left join manages_relationship r on r.id = w.link
	where ($2::uuid is null or (w.service_id = $2 and w.key_id = $3 and w.value = $4))
	  and ($5::text is null or w.kind = $5)
	  and ($6::uuid[] is null or exists (
		select 1 from placed p where p.id = any(w.targets) or p.id = coalesce(r.downstream_component_id, r.downstream_system_id)))
	  and not exists (select 1 from approval_rejection j where j.kind = w.kind and j.service_id = w.service_id
		and j.key_id = w.key_id and j.value = w.value and j.target_ids = w.targets)
	order by w.decided_at desc nulls last, w.service_id, w.key_id, w.value
	limit ` + strconv.Itoa(approvalsMost)

// waitingRecord is one row of waitingRecordsSQL.
type waitingRecord struct {
	recordItem
	key, link        string
	targets          []string
	decided          time.Time
	current, by, was string
	targetKind       string
}

func scanWaitingRecords(rows pgx.Rows) ([]waitingRecord, error) {
	var out []waitingRecord
	for rows.Next() {
		var w waitingRecord
		if err := rows.Scan(&w.kind, &w.service, &w.keyID, &w.key, &w.value, &w.link, &w.targets, &w.decided, &w.current, &w.by, &w.was, &w.targetKind); err != nil {
			return nil, fmt.Errorf("storage: read the records waiting for approval: %w", err)
		}
		if w.kind != ApprovalAmbiguousMatch && len(w.targets) == 1 {
			w.target, w.ends = w.targets[0], w.link
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (recordApprovals) List(ctx context.Context, tx pgx.Tx, f ApprovalFilter, sc ApprovalScopes) ([]Approval, error) {
	// The services with anything waiting that the caller's update scope may
	// reach, read by the partial index and bound into the statement, then each
	// held to the whole of its grant (an exclusion the filter leaves to the
	// check).
	rf := newReadFilter(componentTable, sc.ComponentUpdate, 1)
	rows, err := tx.Query(ctx, rf.With+` select distinct s.service_id::text from service_record s
		where (s.outcome in ('several', 'shared', 'typed') or s.moved) and `+rf.Pred("s.service_id"), rf.Args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read the services with records waiting: %w", err)
	}
	services, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: read the services with records waiting: %w", err)
	}
	may, err := inScopeTreeMany(ctx, tx, componentTable, services, sc.ComponentUpdate)
	if err != nil {
		return nil, err
	}
	services = slices.DeleteFunc(services, func(id string) bool { return !may[id] })
	if len(services) == 0 {
		return nil, nil
	}
	rows, err = tx.Query(ctx, waitingRecordsSQL, services, nil, nil, nil, nullIfEmpty(f.Kind), f.within)
	if err != nil {
		return nil, fmt.Errorf("storage: read the records waiting for approval: %w", err)
	}
	ws, err := scanWaitingRecords(rows)
	if err != nil {
		return nil, err
	}
	return describeWaitingRecords(ctx, tx, ws, sc)
}

// approvalThing is a component or system an item names, as the caller may
// see it.
type approvalThing struct {
	MatchedThing
	read, update bool
	place        string
}

// describeWaitingRecords words each waiting record as an item: the reason,
// what the service says the thing is, the choices and the current link named
// within the caller's read, and what the caller may update.
func describeWaitingRecords(ctx context.Context, q querier, ws []waitingRecord, sc ApprovalScopes) ([]Approval, error) {
	if len(ws) == 0 {
		return nil, nil
	}
	asks := make([]recordAsk, len(ws))
	var ids, services []string
	for i, w := range ws {
		asks[i] = recordAsk{w.service, w.keyID, w.value}
		ids = append(ids, w.targets...)
		if w.current != "" {
			ids = append(ids, w.current)
		}
		services = append(services, w.service)
	}
	found, err := readFindings(ctx, q, asks, sc.ComponentRead, sc.SystemRead)
	if err != nil {
		return nil, err
	}
	things, err := approvalThings(ctx, q, ids, sc)
	if err != nil {
		return nil, err
	}
	svcs, err := approvalThings(ctx, q, services, sc)
	if err != nil {
		return nil, err
	}
	places, err := placeNames(ctx, q, things, sc.LocationRead)
	if err != nil {
		return nil, err
	}
	out := make([]Approval, 0, len(ws))
	for i, w := range ws {
		f := found[i]
		if f == nil {
			continue
		}
		a := Approval{ID: w.id(), Kind: w.kind, WaitingSince: w.decided, Found: len(w.targets),
			Subject:    ApprovalSubject{Kind: "record", Name: w.value, Key: w.key, Label: makeAndModel(f.says)},
			Permission: w.targetKind + ":" + "update", CurrentBy: w.by, Choices: []ApprovalChoice{}}
		if w.kind == ApprovalAmbiguousMatch {
			a.Found = max(f.Found, len(w.targets))
			a.More = a.Found > len(w.targets)
		}
		if w.kind == ApprovalRePoint {
			a.Replaces = w.was
		}
		if s, ok := svcs[w.service]; ok {
			up := s.MatchedThing
			a.Upstream = &up
		}
		seen := map[string]bool{}
		addPlace := func(t approvalThing) {
			if p, ok := places[t.place]; ok && !seen[p.ID] {
				seen[p.ID] = true
				a.Locations = append(a.Locations, p)
			}
		}
		canChoose := false
		for _, id := range w.targets {
			t, ok := things[id]
			if !ok || !t.read {
				continue
			}
			a.Choices = append(a.Choices, ApprovalChoice{MatchedThing: t.MatchedThing, CanChoose: t.update})
			canChoose = canChoose || t.update
			addPlace(t)
		}
		slices.SortStableFunc(a.Choices, func(x, y ApprovalChoice) int { return strings.Compare(x.Name, y.Name) })
		a.CanApprove = canChoose
		if w.current != "" {
			t := things[w.current]
			if t.read {
				cur := t.MatchedThing
				a.Current = &cur
				addPlace(t)
			} else {
				a.CurrentHidden = true
			}
			a.CanApprove = a.CanApprove && t.update
		}
		a.Reason = recordApprovalReason(w, f)
		out = append(out, a)
	}
	return out, nil
}

// recordApprovalReason says why a record waits, in a sentence.
func recordApprovalReason(w waitingRecord, f *recordFinding) string {
	switch w.kind {
	case ApprovalLinkMove:
		why := "The match now finds a different " + f.kind + ", by " + f.lookedUp() + "."
		if w.by != relationship.ByMatch {
			return why + " Its current link was made by a person, so it moves only if you approve."
		}
		return why + " Its current link moves only if you approve."
	case ApprovalRePoint:
		return "It has " + f.lookedUp() + ", as " + w.was + " does, and " + w.was + " is linked today. The service may have given it a new ID."
	case ApprovalTypedMatch:
		return f.reason() + "."
	}
	return f.reason() + "."
}

// makeAndModel is what a service says a thing is, its make and model
// together, empty when it says neither.
func makeAndModel(says []RecordField) string {
	var parts []string
	for _, s := range says {
		if s.Key == "manufacturer" || s.Key == "model-number" {
			parts = append(parts, s.Value)
		}
	}
	return strings.Join(parts, " ")
}

// approvalThings reads the components and systems among ids, each with
// whether the caller may read and update it and where it is.
func approvalThings(ctx context.Context, q querier, ids []string, sc ApprovalScopes) (map[string]approvalThing, error) {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	out := map[string]approvalThing{}
	if len(ids) == 0 {
		return out, nil
	}
	var comps, syss []string
	// Each is read inside the caller's read scope, so a thing outside it is
	// not read at all: absent is how it is unreadable here.
	cf := newNamedReadFilter(componentTable, sc.ComponentRead, 2, "cread")
	sf := newNamedReadFilter(systemTable, sc.SystemRead, 2+len(cf.Args), "sread")
	args := append(append([]any{ids}, cf.Args...), sf.Args...)
	rows, err := q.Query(ctx, joinReadFilters(cf, sf)+`
		select c.id::text, 'component', c.name, coalesce(c.label, ''), coalesce(component_place(c.id)::text, '') from component c
		where c.id = any($1::uuid[]) and `+cf.Pred("c.id")+`
		union all
		select y.id::text, 'system', y.name, coalesce(y.label, ''), coalesce(system_place(y.id)::text, '') from system y
		where y.id = any($1::uuid[]) and `+sf.Pred("y.id"), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read what approvals name: %w", err)
	}
	for rows.Next() {
		var t approvalThing
		if err := rows.Scan(&t.ID, &t.Kind, &t.Name, &t.Label, &t.place); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: read what approvals name: %w", err)
		}
		t.read = true
		out[t.ID] = t
		if t.Kind == relationship.KindComponent {
			comps = append(comps, t.ID)
		} else {
			syss = append(syss, t.ID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: read what approvals name: %w", err)
	}
	for _, tier := range []struct {
		tbl    scopeTable
		ids    []string
		update scope.Set
	}{{componentTable, comps, sc.ComponentUpdate}, {systemTable, syss, sc.SystemUpdate}} {
		update, err := inScopeTreeMany(ctx, q, tier.tbl, tier.ids, tier.update)
		if err != nil {
			return nil, err
		}
		for _, id := range tier.ids {
			t := out[id]
			t.update = update[id]
			out[id] = t
		}
	}
	return out, nil
}

// placeNames names the locations the readable things sit in, among those
// the caller may read: a location outside its read is not named, as a
// component's own page withholds it.
func placeNames(ctx context.Context, q querier, things map[string]approvalThing, read scope.Set) (map[string]ApprovalPlace, error) {
	var ids []string
	for _, t := range things {
		if t.read && t.place != "" {
			ids = append(ids, t.place)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	may, err := inScopeTreeMany(ctx, q, locationTable, ids, read)
	if err != nil {
		return nil, err
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return !may[id] })
	out := map[string]ApprovalPlace{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `select id::text, name, coalesce(label, '') from location where id = any($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read where approvals are: %w", err)
	}
	var p ApprovalPlace
	if _, err := pgx.ForEachRow(rows, []any{&p.ID, &p.Name, &p.Label}, func() error { out[p.ID] = p; return nil }); err != nil {
		return nil, fmt.Errorf("storage: read where approvals are: %w", err)
	}
	return out, nil
}

// targetChosen is the choice when it is the uuid of one of targets the
// caller may read, else empty. A choice is a uuid only, never a name
// (#3835): a uuid has no second reading, so there is no name two candidates
// share, no lookup outside the item's own candidates, and no text Postgres
// cannot hold. A hidden candidate's uuid is no choice, the same as a uuid
// that is not a candidate, so guessing finds nothing the item leaves out.
func targetChosen(ctx context.Context, q querier, kind, choice string, targets []string, read scope.Set) (string, error) {
	tbl := componentTable
	switch kind {
	case relationship.KindComponent:
	case relationship.KindSystem:
		tbl = systemTable
	default:
		return "", nil
	}
	if !isUUID(choice) || !slices.Contains(targets, choice) {
		return "", nil
	}
	may, err := inScopeTreeMany(ctx, q, tbl, []string{choice}, read)
	if err != nil || !may[choice] {
		return "", err
	}
	return choice, nil
}

// recordApprovalAudit is what an audit row says of a record item.
type recordApprovalAudit struct {
	Service string   `json:"service"`
	Key     string   `json:"key"`
	Value   string   `json:"value"`
	Targets []string `json:"targets"`
	Ends    string   `json:"ends,omitempty"`
}

func (recordApprovals) Decide(ctx context.Context, tx pgx.Tx, actorID string, d ApprovalDecision, approve bool, sc ApprovalScopes) (ApprovalDone, error) {
	it, ok := parseRecordItem(d.ID)
	if !ok {
		return ApprovalDone{}, ErrApprovalNotFound
	}
	// The service: outside read is not found, inside read and outside update
	// is the service's own refusal.
	readable, err := inScopeTree(ctx, tx, componentTable, it.service, sc.ComponentRead)
	if err != nil {
		return ApprovalDone{}, err
	}
	if !readable {
		return ApprovalDone{}, ErrApprovalNotFound
	}
	if ok, err := inScopeTree(ctx, tx, componentTable, it.service, sc.ComponentUpdate); err != nil {
		return ApprovalDone{}, err
	} else if !ok {
		return ApprovalDone{}, &RelationshipEndError{End: "upstream", Kind: relationship.KindComponent, Err: ErrComponentForbidden}
	}
	// The record's lock, which every write placing it takes, then its rows in
	// the matching pass's order (writeMatches): its unmatched record, which
	// linking it lets go of, before what the pass keeps for it. Then what it
	// waits for now.
	if err := lockAdvisory(ctx, tx, recordLockKey(it.service, it.keyID, it.value)); err != nil {
		return ApprovalDone{}, err
	}
	if _, err := tx.Exec(ctx, `
		select 1 from unmatched_record where upstream_component_id = $1 and key_id = $2 and value = $3 for update`,
		it.service, it.keyID, it.value); err != nil {
		return ApprovalDone{}, fmt.Errorf("storage: hold the unmatched record: %w", err)
	}
	if _, err := tx.Exec(ctx, `select 1 from service_record where service_id = $1 and key_id = $2 and value = $3 for update`,
		it.service, it.keyID, it.value); err != nil {
		return ApprovalDone{}, fmt.Errorf("storage: hold the record: %w", err)
	}
	rows, err := tx.Query(ctx, waitingRecordsSQL, []string{it.service}, it.service, it.keyID, it.value, it.kind, nil)
	if err != nil {
		return ApprovalDone{}, fmt.Errorf("storage: read what the record waits for: %w", err)
	}
	ws, err := scanWaitingRecords(rows)
	if err != nil {
		return ApprovalDone{}, err
	}
	i := slices.IndexFunc(ws, func(w waitingRecord) bool { return w.kind == it.kind && w.moveDigest() == it.digest })
	if i < 0 {
		return ApprovalDone{}, ErrApprovalChanged
	}
	w := ws[i]
	img := recordApprovalAudit{Service: it.service, Key: w.key, Value: w.value, Targets: w.targets, Ends: w.link}
	if !approve {
		if _, err := tx.Exec(ctx, `insert into approval_rejection (kind, service_id, key_id, value, target_ids) values ($1, $2, $3, $4, $5::uuid[])
			on conflict (service_id, key_id, value, kind) do update set target_ids = excluded.target_ids, rejected_at = now()`,
			w.kind, w.service, w.keyID, w.value, w.targets); err != nil {
			return ApprovalDone{}, fmt.Errorf("storage: keep the rejection: %w", err)
		}
		return ApprovalDone{Name: w.value, Audit: img}, nil
	}
	target := w.target
	// An item with one target takes that one or none: any other choice is
	// refused before anything is written, so no stray text reaches the audit.
	if w.kind != ApprovalAmbiguousMatch && d.Choice != "" && d.Choice != target {
		return ApprovalDone{}, ErrApprovalChoice
	}
	if w.kind == ApprovalAmbiguousMatch {
		choice, err := targetChosen(ctx, tx, w.targetKind, d.Choice, w.targets, sc.read(w.targetKind))
		if err != nil {
			return ApprovalDone{}, err
		}
		if choice == "" {
			return ApprovalDone{}, ErrApprovalChoice
		}
		target = choice
	}
	if w.link != "" {
		before, err := lockRelationshipForWrite(ctx, tx, w.link, sc.RelationshipScopes)
		if err != nil {
			return ApprovalDone{}, err
		}
		if err := endLockedRelationship(ctx, tx, actorID, before); err != nil {
			return ApprovalDone{}, err
		}
		if w.kind == ApprovalRePoint {
			// The record whose link just ended still reads 'shared' until the
			// next pass, which would list the move straight back. Keep that
			// as a rejection: it goes the moment the pass changes its finding.
			if _, err := tx.Exec(ctx, `
				insert into approval_rejection (kind, service_id, key_id, value, target_ids)
				select 're_point', s.service_id, s.key_id, s.value, s.candidate_ids[1:1]
				from manages_relationship r join service_record s
					on s.service_id = r.upstream_component_id and s.key_id = r.key_id and s.value = r.value
				where r.id = $1 and s.outcome = 'shared'
				on conflict (service_id, key_id, value, kind) do update set target_ids = excluded.target_ids, rejected_at = now()`,
				w.link); err != nil {
				return ApprovalDone{}, fmt.Errorf("storage: hold back the move to the old ID: %w", err)
			}
		}
	}
	// The link is on the record's own key, by uuid: recordKeyID refuses it
	// when another row of its name is in effect now, rather than placing a
	// record under that other row.
	t, _ := relationship.ByName(relationship.TypeManages)
	spec := RelationshipSpec{Type: t.Name, UpstreamKind: relationship.KindComponent, Upstream: it.service, DownstreamKind: w.targetKind,
		Downstream: target, Key: w.keyID, Value: w.value, By: relationship.ByProposal}
	if err := spec.nameInstance(); err != nil {
		return ApprovalDone{}, err
	}
	downID, err := resolveRelationshipEnd(ctx, tx, "downstream", spec.DownstreamKind, target, sc.read(spec.DownstreamKind), sc.update(spec.DownstreamKind))
	if err != nil {
		return ApprovalDone{}, err
	}
	id, err := insertRecordRelationship(ctx, tx, t, it.service, downID, spec)
	if err != nil {
		return ApprovalDone{}, err
	}
	after, err := readRelationship(ctx, tx, t.Name, id)
	if err != nil {
		return ApprovalDone{}, fmt.Errorf("storage: read new %s relationship: %w", t.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "relationship", after.ID, nil, after.audit()); err != nil {
		return ApprovalDone{}, err
	}
	return ApprovalDone{RelationshipID: id, Name: w.value, Audit: img}, nil
}
