package storage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/match"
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
// Approving one makes a link, so deciding one, either way, takes edit and command
// rights on both ends (#3889, link_rights.go). Someone who may edit one side sees the item and what
// they are missing: update on the service shows all of its items, and update on a
// component or system shows those that propose it, on a service the caller may
// read.

type recordApprovals struct{}

func (recordApprovals) Kinds() []string {
	return []string{ApprovalFirstMatch, ApprovalAmbiguousMatch, ApprovalLinkMove, ApprovalRePoint}
}

// recordItem is one record item: the kind, the record, the one target it links
// to (none for an ambiguous match), and for a move or a re-point the link it
// ends. Naming the link means an item whose link a person changed since it was
// read is a different item, so approving the old one ends nothing the approver
// was not shown.
type recordItem struct {
	kind, service, keyID, value, target, ends string
	// slots is the slot each thing it proposes would have filled, by the thing's
	// uuid (#3756). An item whose slot changed since it was read is a different
	// item to approve, so nothing is put in a slot the approver was not shown.
	slots map[string]*openSlot
}

// id addresses the item. The target and the link are in it only as a digest
// of the two (#3835): either may sit outside its reader's read, so the id
// never carries their uuids. Decide reads the record's item again under its
// lock and takes the one whose digest the id holds.
//
// The slots are a sixth part, there only when it fills one: rejecting an item
// takes no account of them.
func (it recordItem) id() string {
	parts := []string{it.kind, it.service, it.keyID, base64.RawURLEncoding.EncodeToString([]byte(it.value)), it.moveDigest()}
	if d := it.slotDigest(); d != "" {
		parts = append(parts, d)
	}
	return strings.Join(parts, string(approvalSep))
}

// slotDigest is the digest of the slots an item fills, empty for none.
func (it recordItem) slotDigest() string {
	if len(it.slots) == 0 {
		return ""
	}
	h := sha256.New()
	for _, thing := range slices.Sorted(maps.Keys(it.slots)) {
		h.Write([]byte(thing + "/" + it.slots[thing].id + ";"))
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:16])
}

// moveDigest is the digest of an item's target and the link it ends, empty
// for an item with neither.
func (it recordItem) moveDigest() string {
	if it.target == "" && it.ends == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(it.target + "/" + it.ends))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// parsedRecordItem is what an item's id says: the record, and the digest of
// its target and link, which only an ambiguous match lacks.
type parsedRecordItem struct {
	kind, service, keyID, value, digest, slots string
}

// moveDigestLen is the length of a digest as an id spells it.
var moveDigestLen = base64.RawURLEncoding.EncodedLen(16)

func parseRecordItem(id string) (parsedRecordItem, bool) {
	parts := strings.Split(id, string(approvalSep))
	if len(parts) == 5 {
		parts = append(parts, "")
	} else if len(parts) != 6 || len(parts[5]) != moveDigestLen {
		return parsedRecordItem{}, false
	}
	if !isUUID(parts[1]) || !isUUID(parts[2]) || (parts[4] != "" && len(parts[4]) != moveDigestLen) {
		return parsedRecordItem{}, false
	}
	// A value Postgres cannot hold as text (a NUL, or bytes that are not
	// UTF-8) is no record's: not found, rather than an error on the lock.
	value, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(value) == 0 || slices.Contains(value, 0) || !utf8.Valid(value) {
		return parsedRecordItem{}, false
	}
	it := parsedRecordItem{kind: parts[0], service: parts[1], keyID: parts[2], value: string(value), digest: parts[4], slots: parts[5]}
	if (it.kind == ApprovalAmbiguousMatch) != (it.digest == "") {
		return parsedRecordItem{}, false
	}
	return it, true
}

// recordWait is one kind of proposal a record can wait as: when the
// service_record row s waits as it, the link approving it would end, and the
// things it proposes.
type recordWait struct{ kind, where, link, targets string }

// recordWaits is every kind a record can wait as, no two of which can hold of one
// record. It is the one place that says so: Approvals lists by it
// (waitingRecordsSQL), and what the match found says by it whether the record
// waits (waitsAsSQL). An empty proposed_since is a record linked since the match
// last looked at it: what was found for it is answered.
var recordWaits = func() []recordWait {
	// The record's own live link, and those of the service's records on the one
	// thing it fits, each read by its index.
	own := `from manages_relationship r where r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value and r.ended_at is null`
	there := `from manages_relationship o where o.upstream_component_id = s.service_id and o.ended_at is null
		and (o.downstream_component_id = s.candidate_ids[1] or o.downstream_system_id = s.candidate_ids[1])`
	free := `not exists (select 1 ` + own + `)`
	return []recordWait{
		{ApprovalAmbiguousMatch, `s.outcome = 'several' and s.proposed_since <> '{}' and ` + free, `null::uuid`, `s.candidate_ids`},
		{ApprovalFirstMatch, `s.first_match and ` + free, `null::uuid`, `s.candidate_ids[1:1]`},
		{ApprovalLinkMove, `s.outcome = 'matched' and s.moved and exists (select 1 ` + own + ` and coalesce(r.downstream_component_id, r.downstream_system_id) <> s.candidate_ids[1])`,
			`(select r.id ` + own + `)`, `s.candidate_ids[1:1]`},
		{ApprovalRePoint, `s.outcome = 'shared' and s.proposed_since <> '{}' and ` + free + ` and (select count(*) ` + there + `) = 1`,
			`(select (array_agg(o.id))[1] ` + there + `)`, `s.candidate_ids[1:1]`},
	}
}()

// waitsAsSQL is the kind the service_record row s waits as, null for none.
var waitsAsSQL = func() string {
	out := "case"
	for _, w := range recordWaits {
		out += " when " + w.where + " then '" + w.kind + "'"
	}
	return out + " end"
}()

// rejectedSQL is whether a person rejected a proposal of this kind and these
// things for the record. A rejection of another kind answers another question.
func rejectedSQL(kind, service, key, value, targets string) string {
	return `exists (select 1 from approval_rejection j where j.kind = ` + kind + ` and j.service_id = ` + service + `
		and j.key_id = ` + key + ` and j.value = ` + value + ` and j.target_ids = ` + targets + `)`
}

// mayWaitSQL is what the service_record row s says of itself when it may wait, as
// the partial index over those rows reads it (service_record_waiting_idx).
const mayWaitSQL = `(s.outcome in ('several', 'shared') or s.moved or s.first_match)`

// touchesSQL is whether the service_record row s has any of the things in the array
// parameter at one end or the other: its service, or one it proposes. Two indexes
// answer it (service_record_waiting_idx and service_record_proposes_idx), so a page
// that asks what waits on it never reads every record that waits.
func touchesSQL(at string) string {
	return `(s.service_id = any(` + at + `::uuid[]) or s.candidate_ids && ` + at + `::uuid[])`
}

// recordWaitsArms is a row for each record of the services in $1 that waits, as
// each kind, read from a table or one with its columns.
func recordWaitsArms(from string) string {
	var arms []string
	for _, w := range recordWaits {
		arms = append(arms, `select '`+w.kind+`'::text as kind, s.service_id, s.key_id, s.value, `+w.link+` as link, `+w.targets+` as targets, s.decided_at
		from `+from+` s where `+w.where+` and s.service_id = any($1::uuid[])`)
	}
	return strings.Join(arms, `
		union all
		`)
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
// being read first. Each lookup of a live link is an index probe by the
// record or by the thing it leads to, never a read of every live link in the
// fleet once per item decided.
//
// mine, when given, are the caller's update filters for components and systems,
// which narrow it to the items that propose one of theirs, and at, when not empty, is
// the parameter with the components and systems an item must have at one end or the
// other, each of them. The records of either are picked first, in one read, so no
// link or rejection of any other is looked up: every component's page asks what
// waits on it.
func waitingRecordsSQL(at string, mine ...readFilter) string {
	with, from := "with ", "service_record"
	if len(mine) > 0 || at != "" {
		if ctes := joinReadFilters(mine...); ctes != "" {
			with = ctes + ", "
		}
		proposed := `unnest(case s.outcome when 'several' then s.candidate_ids else s.candidate_ids[1:1] end)`
		var only []string
		if len(mine) > 0 {
			var may []string
			for _, f := range mine {
				may = append(may, f.Pred("e.id"))
			}
			only = append(only, `exists (select 1 from `+proposed+` e(id) where `+strings.Join(may, " or ")+`)`)
		}
		if at != "" {
			only = append(only, touchesSQL(at), `(select bool_and(a.id = s.service_id or a.id in (select * from `+proposed+`)) from unnest(`+at+`::uuid[]) a(id))`)
		}
		from = "picked"
		with += `picked as materialized (
		select s.service_id, s.key_id, s.value, s.outcome, s.proposed_since, s.candidate_ids, s.first_match, s.moved, s.decided_at
		from service_record s where s.service_id = any($1::uuid[]) and ` + mayWaitSQL + `
		  and ` + strings.Join(only, `
		  and `) + `
	), `
	}
	return with + `waiting as not materialized (
		` + recordWaitsArms(from) + `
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
	  and not ` + rejectedSQL("w.kind", "w.service_id", "w.key_id", "w.value", "w.targets") + `
	order by w.decided_at desc nulls last, w.service_id, w.key_id, w.value
	limit ` + strconv.Itoa(approvalsMost)
}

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
	// Every item of a service the caller may update.
	edited, err := servicesWaiting(ctx, tx, f, sc.ComponentUpdate)
	if err != nil {
		return nil, err
	}
	ws, err := readWaitingRecords(ctx, tx, edited, f)
	if err != nil {
		return nil, err
	}
	// And of the services it may only read, those that propose a component or
	// system it may update.
	if !sc.ComponentUpdate.All {
		others, err := servicesWaiting(ctx, tx, f, sc.ComponentRead)
		if err != nil {
			return nil, err
		}
		others = slices.DeleteFunc(others, func(id string) bool { return slices.Contains(edited, id) })
		cf := newNamedReadFilter(componentTable, sc.ComponentUpdate, 7, "own_comp")
		sf := newNamedReadFilter(systemTable, sc.SystemUpdate, 7+len(cf.Args), "own_sys")
		more, err := readWaitingRecords(ctx, tx, others, f, cf, sf)
		if err != nil {
			return nil, err
		}
		may, err := mayUpdateTarget(ctx, tx, more, sc.RelationshipScopes)
		if err != nil {
			return nil, err
		}
		for i, w := range more {
			if may[i] {
				ws = append(ws, w)
			}
		}
	}
	if err := readItemSlots(ctx, tx, ws); err != nil {
		return nil, err
	}
	return describeWaitingRecords(ctx, tx, ws, sc)
}

// readItemSlots reads the slot each waiting record would fill on each system it
// proposes (#3756): one statement, however many wait.
func readItemSlots(ctx context.Context, q querier, ws []waitingRecord) error {
	var pairs []serviceSystem
	for _, w := range ws {
		if w.targetKind == relationship.KindSystem {
			for _, id := range w.targets {
				pairs = append(pairs, serviceSystem{w.service, id})
			}
		}
	}
	fits, err := slotFor(ctx, q, pairs)
	if err != nil {
		return err
	}
	for i := range ws {
		for _, id := range ws[i].targets {
			if s := fits[serviceSystem{ws[i].service, id}]; s != nil {
				if ws[i].slots == nil {
					ws[i].slots = map[string]*openSlot{}
				}
				ws[i].slots[id] = s
			}
		}
	}
	return nil
}

// mayUpdateTarget is whether the caller may update one of the things each record
// proposes, in the order given.
func mayUpdateTarget(ctx context.Context, q querier, ws []waitingRecord, sc RelationshipScopes) ([]bool, error) {
	ids := map[string][]string{}
	for _, w := range ws {
		ids[w.targetKind] = append(ids[w.targetKind], w.targets...)
	}
	may := map[string]bool{}
	for kind, of := range ids {
		slices.Sort(of)
		held, err := inScopeTreeMany(ctx, q, relationshipEndTable(kind), slices.Compact(of), sc.update(kind))
		if err != nil {
			return nil, err
		}
		maps.Copy(may, held)
	}
	out := make([]bool, len(ws))
	for i, w := range ws {
		out[i] = slices.ContainsFunc(w.targets, func(id string) bool { return may[id] })
	}
	return out, nil
}

// readWaitingRecords reads what waits on the services, as the filter narrows it
// and, with mine, only what proposes a thing one of them admits.
func readWaitingRecords(ctx context.Context, tx pgx.Tx, services []string, f ApprovalFilter, mine ...readFilter) ([]waitingRecord, error) {
	if len(services) == 0 {
		return nil, nil
	}
	args := []any{services, nil, nil, nil, nullIfEmpty(f.Kind), f.within}
	for _, m := range mine {
		args = append(args, m.Args...)
	}
	at := ""
	if len(f.ends) > 0 {
		args = append(args, f.ends)
		at = "$" + strconv.Itoa(len(args))
	}
	rows, err := tx.Query(ctx, waitingRecordsSQL(at, mine...), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read the records waiting for approval: %w", err)
	}
	return scanWaitingRecords(rows)
}

// servicesWaiting is the services with anything waiting that set admits (one,
// when the filter names it, and only those with a record that touches the
// component or system it names), read by the partial indexes and bound into the
// statement, then each held to the whole of its grant (an exclusion the filter
// leaves to the check).
func servicesWaiting(ctx context.Context, tx pgx.Tx, f ApprovalFilter, set scope.Set) ([]string, error) {
	rf := newReadFilter(componentTable, set, 2)
	args := append([]any{nullIfEmpty(f.upstreamID)}, rf.Args...)
	touches := ""
	if len(f.ends) > 0 {
		args = append(args, f.ends)
		touches = " and " + touchesSQL("$"+strconv.Itoa(len(args)))
	}
	rows, err := tx.Query(ctx, rf.With+` select distinct s.service_id::text from service_record s
		where `+mayWaitSQL+touches+` and ($1::uuid is null or s.service_id = $1) and `+rf.Pred("s.service_id"), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read the services with records waiting: %w", err)
	}
	services, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: read the services with records waiting: %w", err)
	}
	may, err := inScopeTreeMany(ctx, tx, componentTable, services, set)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(services, func(id string) bool { return !may[id] }), nil
}

// approvalThing is a component or system an item names, as the caller may
// see it.
type approvalThing struct {
	MatchedThing
	place string
}

// describeWaitingRecords makes each waiting record an item: what it matched
// on, what the service says the thing is, the choices and the current link named
// within the caller's read, and what the caller lacks to approve it.
func describeWaitingRecords(ctx context.Context, q querier, ws []waitingRecord, sc ApprovalScopes) ([]Approval, error) {
	if len(ws) == 0 {
		return nil, nil
	}
	asks := make([]recordAsk, len(ws))
	var ids []string
	var links []linkEnds
	for i, w := range ws {
		asks[i] = recordAsk{w.service, w.keyID, w.value}
		ids = append(append(ids, w.service), w.targets...)
		if w.current != "" {
			ids = append(ids, w.current)
		}
		for _, id := range w.targets {
			links = append(links, linkEnds{w.service, w.targetKind, id})
		}
	}
	found, err := readFindings(ctx, q, asks, sc.ComponentRead, sc.SystemRead)
	if err != nil {
		return nil, err
	}
	things, err := approvalThings(ctx, q, ids, sc.RelationshipScopes)
	if err != nil {
		return nil, err
	}
	places, err := placeNames(ctx, q, things, sc.LocationRead)
	if err != nil {
		return nil, err
	}
	missing, err := missingLinkRights(ctx, q, links, sc.RelationshipScopes)
	if err != nil {
		return nil, err
	}
	lacks := make(map[linkEnds][]LinkRight, len(links))
	for i, l := range links {
		lacks[l] = missing[i]
	}
	out := make([]Approval, 0, len(ws))
	for i, w := range ws {
		f := found[i]
		if f == nil {
			continue
		}
		a := Approval{ID: w.id(), Kind: w.kind, ProposedAt: w.decided, MatchedOn: MatchedOn{LookedUp: f.MatchedOn}, Found: len(w.targets),
			Subject:     ApprovalSubject{Kind: "record", Name: w.value, Key: w.key, Label: makeAndModel(f.says)},
			Permissions: linkRights(w.targetKind), CurrentBy: w.by, Choices: []MatchedThing{}}
		if w.kind == ApprovalAmbiguousMatch {
			a.Found = max(f.Found, len(w.targets))
			a.More = a.Found > len(w.targets)
		}
		if s, ok := things[w.service]; ok {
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
		for _, id := range w.targets {
			if t, ok := things[id]; ok {
				a.Choices = append(a.Choices, t.MatchedThing)
				addPlace(t)
				if s := w.slots[id]; s != nil {
					if a.Slots == nil {
						a.Slots = map[string]*ApprovalSlot{}
					}
					a.Slots[id] = &ApprovalSlot{Name: s.name, Label: s.label}
				}
			}
		}
		slices.SortStableFunc(a.Choices, func(x, y MatchedThing) int { return strings.Compare(x.Name, y.Name) })
		for _, id := range w.targets {
			l := linkEnds{w.service, w.targetKind, id}
			_, readable := things[id]
			a.CanApprove = a.CanApprove || (readable && len(lacks[l]) == 0)
			for _, m := range nameMissing(l, lacks[l], things) {
				if !slices.Contains(a.Missing, m) {
					a.Missing = append(a.Missing, m)
				}
			}
		}
		if w.current != "" {
			if t, ok := things[w.current]; ok {
				cur := t.MatchedThing
				a.Current = &cur
				if w.kind == ApprovalRePoint {
					a.Replaces = w.was
				}
				addPlace(t)
			} else {
				a.CurrentHidden = true
			}
		}
		out = append(out, a)
	}
	return out, fillMatchedOn(ctx, q, out, ws, found, things, sc.ComponentRead)
}

// fillMatchedOn names, on each item for a system found through a component in
// it, the components that carry the value (#3889): those whose own value it is,
// or whose live link's record says it, as the match reads them: a room's own ID
// counts only from the platform that gave it (asksOwnID). One statement
// reads them all, and none when no item needs it. A system the caller may not
// read names none, since that would tell them what is in it. The choices to pick
// from for an ambiguous match say what they are themselves.
func fillMatchedOn(ctx context.Context, q querier, items []Approval, ws []waitingRecord, found []*recordFinding, things map[string]approvalThing, components scope.Set) error {
	at := map[string]int{}
	for i, a := range items {
		at[a.ID] = i
	}
	var ns []int32
	var systems, fields, says, services []string
	var ownIDs []bool
	for i, w := range ws {
		n, listed := at[w.id()]
		if _, readable := things[w.target]; !listed || !readable || w.targetKind != relationship.KindSystem {
			continue
		}
		l, err := match.Compile(found[i].Line, w.targetKind)
		if err != nil || !l.Members {
			continue
		}
		ns, systems, fields, says = append(ns, int32(n)), append(systems, w.target), append(fields, l.Lookup.Candidate), append(says, found[i].MatchedOn.Value)
		services, ownIDs = append(services, w.service), append(ownIDs, (&matchRecord{key: w.key}).asksOwnID(l.Lookup.Candidate))
	}
	if len(ns) == 0 {
		return nil
	}
	cf := newNamedReadFilter(componentTable, components, 7, "carrier")
	rows, err := q.Query(ctx, cf.With+`
		select a.n, c.id::text, c.name, coalesce(c.label, '')
		from unnest($1::int[], $2::uuid[], $3::text[], $4::text[], $5::uuid[], $6::bool[]) as a(n, system_id, field, says, service, own_id)
		join property_type_in_effect() t on t.name = a.field
		join membership_relationship m on m.downstream_system_id = a.system_id
		join component c on c.id = m.upstream_component_id
		where `+cf.Pred("c.id")+` and (
			exists (select 1 from match_value v where v.component_id = c.id and v.key_id = t.id and v.value = a.says)
			or exists (select 1 from manages_relationship r join service_record_field f
				on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value
				where r.downstream_component_id = c.id and r.ended_at is null and f.field_key_id = t.id and f.compared and f.said_value = a.says
					and (not a.own_id or f.service_id = a.service)))
		order by a.n, c.name, c.id`, append([]any{ns, systems, fields, says, services, ownIDs}, cf.Args...)...)
	if err != nil {
		return fmt.Errorf("storage: read the components a system matched on: %w", err)
	}
	var n int
	c := MatchedThing{Kind: relationship.KindComponent}
	if _, err := pgx.ForEachRow(rows, []any{&n, &c.ID, &c.Name, &c.Label}, func() error {
		items[n].MatchedOn.Components = append(items[n].MatchedOn.Components, c)
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read the components a system matched on: %w", err)
	}
	return nil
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

// rePointRecords is a re-point's record and the one linked to what it fits, in
// the order the matching pass takes them.
func rePointRecords(ctx context.Context, q querier, it parsedRecordItem) ([]recordRef, error) {
	rows, err := q.Query(ctx, `
		with me as (select candidate_ids[1] as target from service_record where service_id = $1 and key_id = $2 and value = $3)
		select x.key_id::text, x.value from (
			select $2::uuid as key_id, $3::text as value
			union
			select r.key_id, r.value from me join manages_relationship r on r.downstream_component_id = me.target
			where r.upstream_component_id = $1 and r.ended_at is null
			union
			select r.key_id, r.value from me join manages_relationship r on r.downstream_system_id = me.target
			where r.upstream_component_id = $1 and r.ended_at is null) x
		order by x.key_id, x.value`, it.service, it.keyID, it.value)
	if err != nil {
		return nil, fmt.Errorf("storage: read the records a re-point is between: %w", err)
	}
	recs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (r recordRef, err error) {
		return r, row.Scan(&r.keyID, &r.value)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read the records a re-point is between: %w", err)
	}
	return recs, nil
}

// approvalThings reads the components and systems among ids that the caller
// may read, each with where it is. One outside its read is absent.
func approvalThings(ctx context.Context, q querier, ids []string, sc RelationshipScopes) (map[string]approvalThing, error) {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	out := map[string]approvalThing{}
	if len(ids) == 0 {
		return out, nil
	}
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
		out[t.ID] = t
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: read what approvals name: %w", err)
	}
	return out, nil
}

// placeNames names the locations the readable things sit in, among those
// the caller may read: a location outside its read is not named, as a
// component's own page withholds it.
func placeNames(ctx context.Context, q querier, things map[string]approvalThing, read scope.Set) (map[string]ApprovalPlace, error) {
	var ids []string
	for _, t := range things {
		if t.place != "" {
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

func (recordApprovals) Decide(ctx context.Context, p *PG, tx pgx.Tx, actorID string, d ApprovalDecision, approve bool, sc ApprovalScopes) (ApprovalDone, error) {
	it, ok := parseRecordItem(d.ID)
	if !ok {
		return ApprovalDone{}, ErrApprovalNotFound
	}
	// The service: outside read is not found. Deciding, either way, takes every
	// right a link does, checked once the item says what it links to.
	readable, err := inScopeTree(ctx, tx, componentTable, it.service, sc.ComponentRead)
	if err != nil {
		return ApprovalDone{}, err
	}
	if !readable {
		return ApprovalDone{}, ErrApprovalNotFound
	}
	edits, err := inScopeTree(ctx, tx, componentTable, it.service, sc.ComponentUpdate)
	if err != nil {
		return ApprovalDone{}, err
	}
	// The record is held first, and what it waits for now is read after. A
	// re-point writes the record it takes the link from too, so it holds both.
	recs := []recordRef{{it.keyID, it.value}}
	if approve && it.kind == ApprovalRePoint {
		if recs, err = rePointRecords(ctx, tx, it); err != nil {
			return ApprovalDone{}, err
		}
	}
	// The slot of the system it links to is held before the service's records are
	// (Locking).
	var slot *openSlot
	if approve {
		if slot, err = holdItemSlot(ctx, tx, it, d.Choice); err != nil {
			return ApprovalDone{}, err
		}
	}
	// A move ends the link that stands.
	if approve && (it.kind == ApprovalLinkMove || it.kind == ApprovalRePoint) {
		if err := lockLinkedTo(ctx, tx, it.service, recs); err != nil {
			return ApprovalDone{}, err
		}
	}
	if err := holdRecords(ctx, tx, it.service, recs...); err != nil {
		return ApprovalDone{}, err
	}
	rows, err := tx.Query(ctx, waitingRecordsSQL(""), []string{it.service}, it.service, it.keyID, it.value, it.kind, nil)
	if err != nil {
		return ApprovalDone{}, fmt.Errorf("storage: read what the record waits for: %w", err)
	}
	ws, err := scanWaitingRecords(rows)
	if err != nil {
		return ApprovalDone{}, err
	}
	i := slices.IndexFunc(ws, func(w waitingRecord) bool { return w.kind == it.kind && w.moveDigest() == it.digest })
	// Someone the list does not show the item to is refused the same whether it
	// waits or not, so deciding is no way to ask.
	if !edits {
		sees, err := mayUpdateTarget(ctx, tx, ws, sc.RelationshipScopes)
		if err != nil {
			return ApprovalDone{}, err
		}
		if i < 0 || !sees[i] {
			return ApprovalDone{}, &RelationshipEndError{End: endUpstream, Kind: relationship.KindComponent, Err: ErrComponentForbidden}
		}
	}
	if i < 0 {
		return ApprovalDone{}, ErrApprovalChanged
	}
	// What it fills is part of what the approver was shown.
	if approve {
		if ws[i].kind == ApprovalAmbiguousMatch {
			if err := readItemSlots(ctx, tx, ws[i:i+1]); err != nil {
				return ApprovalDone{}, err
			}
		} else if slot != nil {
			ws[i].slots = map[string]*openSlot{ws[i].target: slot}
		}
		if ws[i].slotDigest() != it.slots {
			return ApprovalDone{}, ErrApprovalChanged
		}
	}
	w := ws[i]
	// Another record took the link between the two reads: this one is not held.
	if approve && w.kind == ApprovalRePoint && !slices.ContainsFunc(recs, func(r recordRef) bool { return r.value == w.was }) {
		return ApprovalDone{}, ErrApprovalChanged
	}
	img := recordApprovalAudit{Service: it.service, Key: w.key, Value: w.value, Targets: w.targets, Ends: w.link}
	if !approve {
		// With no choice made, rejecting takes the rights to approve one of them.
		links := make([]linkEnds, len(w.targets))
		for i, id := range w.targets {
			links[i] = linkEnds{it.service, w.targetKind, id}
		}
		if err := holdToLink(ctx, tx, links, sc.RelationshipScopes); err != nil {
			return ApprovalDone{}, err
		}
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
	if err := holdToLink(ctx, tx, []linkEnds{{it.service, w.targetKind, target}}, sc.RelationshipScopes); err != nil {
		return ApprovalDone{}, err
	}
	// The slot held is the one shown, or the target is not the one it was held for.
	if s := w.slots[target]; (s == nil) != (slot == nil) || (s != nil && s.id != slot.id) {
		return ApprovalDone{}, ErrApprovalChanged
	}
	start, err := linkStart(ctx, tx, relationship.TypeManages, it.service, it.keyID, w.value, target)
	if err != nil {
		return ApprovalDone{}, err
	}
	if w.link != "" {
		// The lock the new link will take, before the old link's row.
		if w.targetKind == relationship.KindComponent {
			if err := relationshipLoopLock(ctx, tx, relationship.TypeManages); err != nil {
				return ApprovalDone{}, err
			}
		}
		before, err := lockRelationshipToEnd(ctx, tx, w.link, sc.RelationshipScopes)
		if err != nil {
			return ApprovalDone{}, err
		}
		// The old link ends where the new one starts, so the two meet: what was
		// reported since the move was proposed belongs to the new one. The move
		// was proposed no earlier than the link it moves was made.
		if before.CreatedAt.After(start) {
			start = before.CreatedAt
		}
		// Both ends of the move at once, so two moves the other way round never
		// wait on each other.
		if err := lockLostValues(ctx, tx, before.DownstreamID, target); err != nil {
			return ApprovalDone{}, err
		}
		if err := p.endLockedRelationship(ctx, tx, actorID, before, start, w.kind == ApprovalRePoint); err != nil {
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
		Downstream: target, Key: w.keyID, Value: w.value, By: relationship.ByProposal, start: start}
	if err := spec.nameInstance(); err != nil {
		return ApprovalDone{}, err
	}
	downID, err := resolveRelationshipEnd(ctx, tx, "downstream", spec.DownstreamKind, target, sc.read(spec.DownstreamKind), sc.read(spec.DownstreamKind))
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
	// A re-point is the same system under a new ID, so the service stays in the
	// slot it was in. Any other fills the slot shown.
	if w.kind == ApprovalRePoint {
		if err := moveLinkFill(ctx, tx, w.link, id); err != nil {
			return ApprovalDone{}, err
		}
	}
	if err := p.fillByLink(ctx, tx, actorID, after, slot); err != nil {
		return ApprovalDone{}, err
	}
	return ApprovalDone{RelationshipID: id, Start: &start, Name: w.value, Audit: img}, nil
}

// holdItemSlot holds the slot approving an item fills, on the one system it
// links to: the choice given, or the only one there is. Nil for an item about a
// component, and for one that fills none. It reads the record before it is held,
// so what it finds is checked against the item again once it is.
func holdItemSlot(ctx context.Context, tx pgx.Tx, it parsedRecordItem, choice string) (*openSlot, error) {
	var system *string
	err := tx.QueryRow(ctx, `select (case when $4 then (select c from unnest(s.candidate_ids) c where c = nullif($5, '')::uuid) else s.candidate_ids[1] end)::text
		from service_record s where s.service_id = $1 and s.key_id = $2 and s.value = $3 and s.target_kind = $6`,
		it.service, it.keyID, it.value, it.kind == ApprovalAmbiguousMatch, uuidOrEmpty(choice), relationship.KindSystem).Scan(&system)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && system == nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read what a record would link to: %w", err)
	}
	return holdSlotFor(ctx, tx, serviceSystem{it.service, *system})
}

// uuidOrEmpty is a reference that is a uuid, else empty.
func uuidOrEmpty(ref string) string {
	if isUUID(ref) {
		return ref
	}
	return ""
}
