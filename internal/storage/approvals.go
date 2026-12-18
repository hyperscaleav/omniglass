package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// The approvals inbox (#3754, Epic #3624): every change that waits for a
// person, as one list, decided one by one or many at a time. A proposed
// relationship is the first kind. A later kind (an ambiguous match, a link
// move) adds its own table with real foreign keys, one more SELECT in the
// approval_item view, and one entry in approvalKinds below: how to load its
// details for the list, how to approve one and how to reject one. The list,
// the routes, the page and the first kind do not change.
//
// Who may decide an item is the kind's to say, as who may write what the item
// would make. Scope goes through the same filters as every other read, and a
// decision is held to the same ends as a person's own write.

// The states of an item, in every table, route and screen.
const (
	ApprovalWaiting  = "waiting"
	ApprovalApproved = "approved"
	ApprovalRejected = "rejected"
)

// The decisions an item takes.
const (
	ApprovalApprove = "approve"
	ApprovalReject  = "reject"
)

// ApprovalKindRelationshipProposal is the kind of a proposed relationship.
const ApprovalKindRelationshipProposal = "relationship_proposal"

// Approval sentinels.
var (
	// ErrApprovalNotFound is an item that does not exist, or one with an end
	// outside the caller's read: the same answer for both.
	ErrApprovalNotFound = errors.New("storage: approval not found")
	// ErrApprovalDecided is a decision on an item already approved or
	// rejected. The error that carries it names which (ApprovalDecidedError).
	ErrApprovalDecided = errors.New("storage: approval already decided")
	// ErrApprovalState is a list asked for a state no item has.
	ErrApprovalState = errors.New("storage: an approval's state is waiting, approved or rejected")
	// ErrApprovalKind is a list asked for a kind the inbox does not hold.
	ErrApprovalKind = errors.New("storage: unknown approval kind")
)

// ApprovalDecidedError is a decision on an item already decided.
type ApprovalDecidedError struct{ State string }

func (e *ApprovalDecidedError) Error() string { return "storage: approval already " + e.State }

// Is makes it ErrApprovalDecided.
func (e *ApprovalDecidedError) Is(target error) bool { return target == ErrApprovalDecided }

// ApprovalRefusal is a decision refused for a reason a person reads as it is:
// the caller lacks what the kind asks for on an end of the item.
type ApprovalRefusal struct{ Reason string }

func (e *ApprovalRefusal) Error() string { return e.Reason }

// ApprovalScopes are the caller's sets for the inbox: each kind reads its
// own ends from them, and the location one filters by place.
type ApprovalScopes struct {
	RelationshipScopes
	LocationRead scope.Set
}

// ApprovalFilter narrows the list: a state, a kind, an item about a component
// (as either end of it), and a location with everything below it. Empty means
// no narrowing. Limit is the page size (at most ApprovalMaxPage, 0 is
// ApprovalDefaultPage) and Offset how many items to skip.
type ApprovalFilter struct {
	State, Kind, Component, Location string
	Limit, Offset                    int
}

// The page sizes of the list.
const (
	ApprovalDefaultPage = 50
	ApprovalMaxPage     = 200
)

// ApprovalSubject is a component or a system an item is about, with the role
// it has there (the kind's own word, such as upstream).
type ApprovalSubject struct {
	Role, Kind, ID, Name, Label string
}

// ApprovalRequirement is one thing an item needs of its decider: a permission
// on one of its subjects, and whether this caller holds it.
type ApprovalRequirement struct {
	Permission string
	Subject    ApprovalSubject
	Held       bool
}

// ApprovalLocation is where an item is: the location of what it is about.
type ApprovalLocation struct{ ID, Name, Label string }

// ApprovalDetail is what a kind says of one of its items for the list.
type ApprovalDetail struct {
	// Summary is what approving would do, in one plain sentence.
	Summary  string
	Subjects []ApprovalSubject
	// Permission is the permission on the item's subject that approves it, and
	// Requires every permission it asks for, each on its own subject.
	Permission string
	Requires   []ApprovalRequirement
	Evidence   json.RawMessage
	// Relationship is the proposal itself, for the one kind that is one.
	Relationship *RelationshipProposal
}

// ApprovalItem is one row of the inbox.
type ApprovalItem struct {
	ID, Kind, State string
	ApprovalDetail
	// CanApprove is whether this caller may approve it now: it is waiting and
	// the caller holds every permission it asks for.
	CanApprove bool
	Location   *ApprovalLocation
	ProposedAt time.Time
	DecidedAt  *time.Time
}

// ApprovalList is a page of items the caller can read, how many more there
// are that it cannot, and how many items wait in all.
type ApprovalList struct {
	Items []ApprovalItem
	// Hidden counts items the filter matches whose other end is outside the
	// caller's read: counted, never named.
	Hidden int
	// Waiting is every waiting item the caller can read, whatever the filter.
	Waiting int
	// Approvable is how many of the waiting items the caller may decide now:
	// it reads every end and holds the update each end asks for. Whatever the
	// filter, like Waiting.
	Approvable int
	// More is true when a later page has items.
	More bool
}

// ApprovalDone is what a decision did. Proposal is the item as decided;
// Relationship and Ended are what an approval made and, when a component had
// moved, the relationship that ended.
type ApprovalDone struct {
	Kind         string
	Proposal     *RelationshipProposal
	Relationship *Relationship
	Ended        *Relationship
}

// ApprovalResult is the outcome of one id in a decision: Err is nil when it
// was decided, else why not.
type ApprovalResult struct {
	ID   string
	Kind string
	Done *ApprovalDone
	Err  error
}

// approvalKind is what a kind adds to the inbox. load fills the list's details
// for a page of its ids in a set number of statements; approve and reject
// decide one item in the caller's transaction, hold the caller to what the kind
// asks, and write the audit row.
type approvalKind struct {
	load    func(ctx context.Context, q querier, ids []string, sc ApprovalScopes) (map[string]ApprovalDetail, error)
	approve func(ctx context.Context, tx pgx.Tx, actorID, id string, sc ApprovalScopes) (*ApprovalDone, error)
	reject  func(ctx context.Context, tx pgx.Tx, actorID, id string, sc ApprovalScopes) (*ApprovalDone, error)
	// approvable counts this kind's waiting items the caller may decide; nil
	// counts none.
	approvable func(ctx context.Context, q querier, sc ApprovalScopes) (int, error)
}

// approvalKinds is every kind the inbox holds, by name. The relationship
// proposal is the only one so far.
var approvalKinds = map[string]approvalKind{
	ApprovalKindRelationshipProposal: {
		load:       loadRelationshipProposals,
		approve:    approveRelationshipProposal,
		reject:     rejectRelationshipProposal,
		approvable: approvableRelationshipProposals,
	},
}

// kind is the registered kind of that name, from the gateway's own set when a
// test gave it one.
func (p *PG) kind(name string) (approvalKind, bool) {
	if p.approvalKindsOverride != nil {
		k, ok := p.approvalKindsOverride[name]
		return k, ok
	}
	k, ok := approvalKinds[name]
	return k, ok
}

// approvalVisible is the part of a query that holds an item to the caller's
// read: what it is about and the other component it names, each inside its own
// tier's read. subject is the same without the other component.
func approvalVisible(cf, sf readFilter) (visible, subject string) {
	subject = `(a.component_id is null or ` + cf.Pred("a.component_id") + `) and (a.system_id is null or ` + sf.Pred("a.system_id") + `)`
	return subject + ` and (a.related_component_id is null or ` + cf.Pred("a.related_component_id") + `)`, subject
}

// ListApprovals lists a page of the inbox: the items the caller can read, the
// waiting ones first, then in the order they were proposed. An item with an
// end outside the caller's read is not named; it is counted in Hidden when
// what it is about is readable.
func (p *PG) ListApprovals(ctx context.Context, f ApprovalFilter, sc ApprovalScopes) (*ApprovalList, error) {
	if !slices.Contains([]string{"", ApprovalWaiting, ApprovalApproved, ApprovalRejected}, f.State) {
		return nil, ErrApprovalState
	}
	if _, ok := p.kind(f.Kind); f.Kind != "" && !ok {
		return nil, ErrApprovalKind
	}
	limit := f.Limit
	if limit <= 0 {
		limit = ApprovalDefaultPage
	}
	limit = min(limit, ApprovalMaxPage)
	component, location := "", ""
	if f.Component != "" {
		c, err := scopedByNameInScope(ctx, p.pool, componentConfig, f.Component, "component", sc.ComponentRead)
		if err != nil {
			return nil, err
		}
		component = c.ID
	}
	if f.Location != "" {
		l, err := scopedByNameInScope(ctx, p.pool, locationConfig, f.Location, "location", sc.LocationRead)
		if err != nil {
			return nil, err
		}
		location = l.ID
	}
	args := []any{f.State, f.Kind, component, location}
	cf := newNamedReadFilter(componentTable, sc.ComponentRead, len(args)+1, "vis_comp")
	args = append(args, cf.Args...)
	sf := newNamedReadFilter(systemTable, sc.SystemRead, len(args)+1, "vis_sys")
	args = append(args, sf.Args...)
	// The location and everything below it; empty when no location is asked.
	ctes := []string{`loc_sub(id) as (select id from location where id = nullif($4, '')::uuid
			union all select t.id from location t join loc_sub on t.parent_id = loc_sub.id) cycle id set is_cycle using path`}
	for _, f := range []readFilter{cf, sf} {
		if f.cte != "" {
			ctes = append(ctes, f.cte)
		}
	}
	with := `with recursive ` + strings.Join(ctes, ", ") + ` `
	visible, subject := approvalVisible(cf, sf)
	asked := ` ($1 = '' or a.state = $1) and ($2 = '' or a.kind = $2)
		and ($3 = '' or a.component_id = nullif($3, '')::uuid or a.related_component_id = nullif($3, '')::uuid)
		and ($4 = '' or a.location_id in (select id from loc_sub))`
	order := `a.proposed_at, a.id`
	if f.State == "" {
		order = `(a.state <> 'waiting'), ` + order
	}

	b := &pgx.Batch{}
	b.Queue(with+`select a.id::text, a.kind, a.state, coalesce(a.location_id::text, ''), a.proposed_at, a.decided_at
		from approval_item a where`+asked+` and `+visible+` order by `+order+fmt.Sprintf(` limit %d offset %d`, limit+1, max(f.Offset, 0)), args...)
	b.Queue(with+`select count(*) from approval_item a where`+asked+` and not (`+visible+`) and (($3 <> '' and $4 = '') or `+subject+`)`, args...)
	// The waiting count is the caller's whole inbox, so it takes no filter and
	// binds only the read filters.
	wcf := newNamedReadFilter(componentTable, sc.ComponentRead, 1, "vis_comp")
	wsf := newNamedReadFilter(systemTable, sc.SystemRead, 1+len(wcf.Args), "vis_sys")
	wvisible, _ := approvalVisible(wcf, wsf)
	b.Queue(joinReadFilters(wcf, wsf)+` select count(*) from approval_item a where a.state = 'waiting' and `+wvisible, append(wcf.Args, wsf.Args...)...)
	br := p.pool.SendBatch(ctx, b)
	defer func() { _ = br.Close() }()
	out := &ApprovalList{Items: []ApprovalItem{}}
	rows, err := br.Query()
	if err != nil {
		return nil, fmt.Errorf("storage: list approvals: %w", err)
	}
	for rows.Next() {
		var it ApprovalItem
		var loc string
		if err := rows.Scan(&it.ID, &it.Kind, &it.State, &loc, &it.ProposedAt, &it.DecidedAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan approval: %w", err)
		}
		if loc != "" {
			it.Location = &ApprovalLocation{ID: loc}
		}
		out.Items = append(out.Items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list approvals: %w", err)
	}
	if err := br.QueryRow().Scan(&out.Hidden); err != nil {
		return nil, fmt.Errorf("storage: count hidden approvals: %w", err)
	}
	if err := br.QueryRow().Scan(&out.Waiting); err != nil {
		return nil, fmt.Errorf("storage: count waiting approvals: %w", err)
	}
	for name := range approvalKinds {
		k, ok := p.kind(name)
		if !ok || k.approvable == nil {
			continue
		}
		n, err := k.approvable(ctx, p.pool, sc)
		if err != nil {
			return nil, err
		}
		out.Approvable += n
	}
	if len(out.Items) > limit {
		out.Items, out.More = out.Items[:limit], true
	}
	if err := p.fillApprovals(ctx, out.Items, sc); err != nil {
		return nil, err
	}
	return out, nil
}

// fillApprovals gives each item its kind's details, one read for each kind on
// the page, and the name of its location where the caller reads it.
func (p *PG) fillApprovals(ctx context.Context, items []ApprovalItem, sc ApprovalScopes) error {
	byKind := map[string][]string{}
	for _, it := range items {
		byKind[it.Kind] = append(byKind[it.Kind], it.ID)
	}
	details := map[string]ApprovalDetail{}
	for name, ids := range byKind {
		k, ok := p.kind(name)
		if !ok {
			return fmt.Errorf("storage: approval kind %q is not registered", name)
		}
		got, err := k.load(ctx, p.pool, ids, sc)
		if err != nil {
			return err
		}
		for id, d := range got {
			details[id] = d
		}
	}
	for i := range items {
		it := &items[i]
		it.ApprovalDetail = details[it.ID]
		it.CanApprove = it.State == ApprovalWaiting && len(it.Requires) > 0 && !slices.ContainsFunc(it.Requires, func(r ApprovalRequirement) bool { return !r.Held })
	}
	var locIDs []string
	for _, it := range items {
		if it.Location != nil && !slices.Contains(locIDs, it.Location.ID) {
			locIDs = append(locIDs, it.Location.ID)
		}
	}
	if len(locIDs) == 0 {
		return nil
	}
	lf := newNamedReadFilter(locationTable, sc.LocationRead, 2, "vis_loc")
	rows, err := p.pool.Query(ctx, lf.With+` select id::text, name, coalesce(label, '') from location where id = any($1::uuid[]) and `+lf.Pred("id"),
		append([]any{locIDs}, lf.Args...)...)
	if err != nil {
		return fmt.Errorf("storage: approval locations: %w", err)
	}
	defer rows.Close()
	names := map[string]ApprovalLocation{}
	for rows.Next() {
		var l ApprovalLocation
		if err := rows.Scan(&l.ID, &l.Name, &l.Label); err != nil {
			return fmt.Errorf("storage: approval locations: %w", err)
		}
		names[l.ID] = l
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: approval locations: %w", err)
	}
	for i := range items {
		if it := &items[i]; it.Location != nil {
			if l, ok := names[it.Location.ID]; ok {
				it.Location = &l
			} else {
				it.Location = nil
			}
		}
	}
	return nil
}

// DecideApprovals approves or rejects each id in turn, each in its own
// transaction: one that is refused does not stop the rest. The answer holds
// one result for every id, in the order given.
func (p *PG) DecideApprovals(ctx context.Context, actorID, verb string, ids []string, sc ApprovalScopes) []ApprovalResult {
	out := make([]ApprovalResult, 0, len(ids))
	for _, id := range ids {
		r := ApprovalResult{ID: id}
		r.Kind, r.Done, r.Err = p.decideApproval(ctx, actorID, verb, id, sc)
		out = append(out, r)
	}
	return out
}

func (p *PG) decideApproval(ctx context.Context, actorID, verb, id string, sc ApprovalScopes) (string, *ApprovalDone, error) {
	if !isUUID(id) {
		return "", nil, ErrApprovalNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("storage: begin %s approval: %w", verb, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var name string
	if err := tx.QueryRow(ctx, `select kind from approval_item where id = $1::uuid`, id).Scan(&name); errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrApprovalNotFound
	} else if err != nil {
		return "", nil, fmt.Errorf("storage: read approval: %w", err)
	}
	k, ok := p.kind(name)
	if !ok {
		return name, nil, fmt.Errorf("storage: approval kind %q is not registered", name)
	}
	decide := k.approve
	if verb == ApprovalReject {
		decide = k.reject
	}
	done, err := decide(ctx, tx, actorID, id, sc)
	if err != nil {
		return name, nil, err
	}
	done.Kind = name
	if err := p.relationshipsMoving(ctx, tx, done.Ended, done.Relationship); err != nil {
		return name, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return name, nil, fmt.Errorf("storage: commit %s approval: %w", verb, err)
	}
	p.relationshipsMoved(ctx, done.Ended, done.Relationship)
	return name, done, nil
}

// loadRelationshipProposals is the relationship proposal kind's part of the
// list: each proposal as a sentence, its two ends, what approving it asks and
// whether the caller holds that, in two statements however many there are.
func loadRelationshipProposals(ctx context.Context, q querier, ids []string, sc ApprovalScopes) (map[string]ApprovalDetail, error) {
	rows, err := q.Query(ctx, relationshipProposalSQL+` where p.id = any($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read relationship proposals: %w", err)
	}
	var ps []*RelationshipProposal
	for rows.Next() {
		d, err := scanRelationshipProposal(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan relationship proposal: %w", err)
		}
		ps = append(ps, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: read relationship proposals: %w", err)
	}
	if err := readProposalRows(ctx, q, ps); err != nil {
		return nil, err
	}
	// Whether the caller may write each end, in one read: the downstream in its
	// kind's update, the upstream in the component update (the types that ask
	// only for read there are held by what the page already requires, a read).
	cu := newNamedReadFilter(componentTable, sc.ComponentUpdate, 2, "upd_comp")
	su := newNamedReadFilter(systemTable, sc.SystemUpdate, 2+len(cu.Args), "upd_sys")
	args := append(append([]any{ids}, cu.Args...), su.Args...)
	held, err := q.Query(ctx, joinReadFilters(cu, su)+` select p.id::text,
			case when p.downstream_system_id is not null then `+su.Pred("p.downstream_system_id")+` else `+cu.Pred("p.downstream_component_id")+` end,
			`+cu.Pred("p.upstream_component_id")+`
		from relationship_proposal p where p.id = any($1::uuid[])`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: what the caller may decide: %w", err)
	}
	type ok struct{ down, up bool }
	mayWrite := map[string]ok{}
	for held.Next() {
		var id string
		var w ok
		if err := held.Scan(&id, &w.down, &w.up); err != nil {
			held.Close()
			return nil, fmt.Errorf("storage: what the caller may decide: %w", err)
		}
		mayWrite[id] = w
	}
	held.Close()
	if err := held.Err(); err != nil {
		return nil, fmt.Errorf("storage: what the caller may decide: %w", err)
	}
	out := make(map[string]ApprovalDetail, len(ps))
	for _, d := range ps {
		t, _ := relationship.ByName(d.Type)
		down := ApprovalSubject{Role: "downstream", Kind: d.DownstreamKind, ID: d.DownstreamID, Name: d.DownstreamName, Label: d.DownstreamLabel}
		up := ApprovalSubject{Role: "upstream", Kind: relationship.KindComponent, ID: d.UpstreamID, Name: d.UpstreamName, Label: d.UpstreamLabel}
		w := mayWrite[d.ID]
		upPermission, upHeld := relationship.KindComponent+":"+t.UpstreamPermission, w.up
		if t.UpstreamPermission == relationship.PermissionRead {
			upHeld = true
		}
		downPermission := down.Kind + ":" + relationship.PermissionUpdate
		out[d.ID] = ApprovalDetail{
			Summary:  d.sentence(t),
			Subjects: []ApprovalSubject{down, up},
			// Permission is the one on what the item is about, the downstream.
			Permission: downPermission,
			Requires: []ApprovalRequirement{
				{Permission: downPermission, Subject: down, Held: w.down},
				{Permission: upPermission, Subject: up, Held: upHeld},
			},
			Evidence:     d.Evidence,
			Relationship: d,
		}
	}
	return out, nil
}

// sentence is what approving the proposal would do, read from the upstream's
// side with the type's own verb: "Switch 1 connects Camera 1 on port ge2". Pure.
func (d *RelationshipProposal) sentence(t relationship.Type) string {
	name := func(label, name string) string {
		if label != "" {
			return label
		}
		return name
	}
	var b strings.Builder
	b.WriteString(name(d.UpstreamLabel, d.UpstreamName) + " " + t.UpstreamVerb + " " + name(d.DownstreamLabel, d.DownstreamName))
	if d.UpstreamInstance != "" {
		noun := d.UpstreamRow
		if noun == "" && len(t.UpstreamInstances) > 0 {
			noun = relationship.RowNoun(t.UpstreamInstances[0])
		}
		if d.Key != "" {
			noun = d.Key
		}
		b.WriteString(" on " + strings.TrimSpace(noun+" "+d.UpstreamInstance))
	}
	if d.DownstreamInstance != "" {
		noun := d.DownstreamRow
		if noun == "" && len(t.DownstreamInstances) > 0 {
			noun = relationship.RowNoun(t.DownstreamInstances[0])
		}
		b.WriteString(" at " + strings.TrimSpace(noun+" "+d.DownstreamInstance))
	}
	if d.Carries != "" {
		b.WriteString(" (" + d.Carries + ")")
	}
	return b.String()
}
