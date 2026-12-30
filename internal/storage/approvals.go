package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// The approvals inbox (#3761, Epic #3624, ADR-3624): one platform-wide list of
// every change that waits for someone who may approve it. Each item has a kind, a subject (what
// it is about), the permissions deciding it takes, and what approving it does.
//
// Items come from sources. A source knows its own kinds, lists the items of
// them the caller may see, and carries out an approval or a rejection inside
// the transaction the inbox opens, which also writes the decision's audit row.
// So another kind is a new source: the list, the filters and the routes stay as
// they are.
//
// There are two sources. One is the matching pass's findings
// (approval_records.go): a first match, a record with several candidates, a link
// the match now says belongs to another thing, and a record that came back under
// a new ID. The other is the connections a switch proposes
// (approval_connections.go).

// The kinds built today.
const (
	// ApprovalFirstMatch is a record with no link that the driver's match found
	// one thing for (#3889). Approving it links it.
	ApprovalFirstMatch = "first_match"
	// ApprovalAmbiguousMatch is a record the driver's match found two or more
	// candidates for. Approving it links it to the one chosen.
	ApprovalAmbiguousMatch = "ambiguous_match"
	// ApprovalLinkMove is a linked record the match now finds another thing
	// for. A link a match made does not move by itself, and one made by hand is
	// pinned; approving it moves the link, and the old one is kept as history.
	ApprovalLinkMove = "link_move"
	// ApprovalRePoint is a record with no link that matches what another
	// record of the same service is linked to: the service gave the thing a
	// new ID. Approving it moves the link to the new record.
	ApprovalRePoint = "re_point"
	// ApprovalProposedConnection is a connection a switch's own tables say is
	// there (#4167). Approving it makes the connection, and ends the one it moves.
	ApprovalProposedConnection = "proposed_connection"
)

// approvalsMost bounds the list: the newest this many.
const approvalsMost = 1000

// Approval sentinels.
var (
	// ErrApprovalNotFound is an item that does not exist or that the caller
	// may not see: the same answer for both.
	ErrApprovalNotFound = errors.New("storage: approval not found")
	// ErrApprovalChanged is an item that is no longer waiting as it was read:
	// it was decided, or what the match finds changed.
	ErrApprovalChanged = errors.New("storage: approval changed since it was read")
	// ErrApprovalChoice is an approval of an item with several choices that
	// names none of them by uuid.
	ErrApprovalChoice = errors.New("storage: approval needs one of its choices")
	// ErrApprovalKind is a filter on a kind no source has.
	ErrApprovalKind = errors.New("storage: no such approval kind")
)

// Approval is one item waiting for someone who may approve it.
type Approval struct {
	// ID addresses the item for a decision. It says what was read, so an
	// item that changed since is refused (ErrApprovalChanged).
	ID   string
	Kind string
	// Subject is what the item is about, such as a record a service reports.
	Subject ApprovalSubject
	// Upstream is the component the subject is on, such as the service that
	// reports the record. Nil when the subject is on nothing.
	Upstream *MatchedThing
	// MatchedOn is what the match found the same on both sides.
	MatchedOn MatchedOn
	// Current is what the subject is linked to now, nil when nothing, and
	// CurrentBy how that link was made (hand, match, proposal, seed).
	// A current the caller may not read is not named: Current is nil and
	// CurrentHidden true.
	Current       *MatchedThing
	CurrentBy     string
	CurrentHidden bool
	// Replaces is, for a re-point, the record whose link moves to this one.
	Replaces string
	// Choices is what approving it links the subject to: one, or the
	// candidates to choose from. Found counts them all, those the caller may
	// not read too.
	Choices []MatchedThing
	// Slots is, by a choice's uuid, the slot of that system approving it fills
	// too (#3756). A choice with none, or one that is a component, is absent.
	Slots map[string]*ApprovalSlot
	Found int
	// More is whether the match found more than it names: Found then counts
	// one past the choices it keeps, those the caller may not read too.
	More bool
	// Permissions is what deciding it takes on each end, and Missing those of
	// them the caller lacks: on the upstream, and on each choice it may read.
	Permissions []LinkRight
	Missing     []MissingRight
	// CanApprove is whether the caller holds them all for a choice it may read,
	// and so may approve or reject it.
	CanApprove bool
	// Locations is where its choices and its current link are, among those
	// the caller may read: what the location filter looks at.
	Locations []ApprovalPlace
	// Connection is what a proposed connection says beside its ends, nil for any
	// other kind.
	Connection *ProposedConnection
	// ProposedAt is since when the match, or the switch, has found this.
	ProposedAt time.Time
}

// has is whether an item has the component or system at either end.
func (a Approval) has(id string) bool {
	return (a.Upstream != nil && a.Upstream.ID == id) || slices.ContainsFunc(a.Choices, func(c MatchedThing) bool { return c.ID == id })
}

// MatchedOn is the field an item matched on, by its label, and its value. A
// system found through a component in it names the components that carry the
// value, those the caller may read.
type MatchedOn struct {
	LookedUp
	Components []MatchedThing
}

// ApprovalSubject is what an item is about: its kind (record, or port for a
// proposed connection), its name (the record's ID, or the port), what it reads as
// (a record's make and model, when the service says them), and, for a record, its
// key.
type ApprovalSubject struct{ Kind, Name, Label, Key string }

// ApprovalSlot is a slot of a system by name and label.
type ApprovalSlot struct{ Name, Label string }

// ApprovalPlace is a location by id, name and label.
type ApprovalPlace struct{ ID, Name, Label string }

// ApprovalFilter narrows the list: by kind, by the component its items are on,
// and by location (a name, uuid or
// dotted address: an item any of whose choices or current link sits there or
// below).
type ApprovalFilter struct {
	Kind     string
	Location string
	// Upstream narrows the list to the items of one component, such as the
	// service that reports the records: its name, uuid or dotted address.
	Upstream string
	// Component narrows the list to the items with one component at either end:
	// on its records, or proposing to link something to it. System does the same
	// for a system, which is only ever what a record links to (#4036).
	Component, System string
	// ends is Component and System as the inbox hands them to a source, each of
	// which an item must have, nil for no filter.
	ends []string
	// upstreamID is Upstream as the inbox hands it to a source, empty for no
	// filter.
	upstreamID string
	// within is the location filter as the inbox hands it to a source: the
	// location and every one below it, nil for no filter.
	within []string
}

// ApprovalScopes are the caller's sets: each end of a link it would make or
// end, and the locations it may name in a filter.
type ApprovalScopes struct {
	RelationshipScopes
	LocationRead scope.Set
}

// ApprovalDecision is one item to approve or reject, and for an approval of
// an item with several choices, the uuid of the one chosen (never a name).
type ApprovalDecision struct{ ID, Choice string }

// ApprovalResult is what became of one item: a refusal in Err, or the
// relationship an approval made.
type ApprovalResult struct {
	ID             string
	Err            error
	RelationshipID string
}

// ApprovalDone is what a source did with a decision: the relationship it
// made, if any, and what the audit row says of the item.
type ApprovalDone struct {
	RelationshipID string
	// Start is when that relationship starts, which may be before the approval.
	Start *time.Time
	// Name is what the audit trail names the item by, such as its record.
	Name  string
	Audit any
	// after is what the source does once the decision is committed, nil for
	// nothing of its own.
	after func(context.Context)
}

// ApprovalSource is where items of some kinds come from. List and Decide run
// inside a transaction the inbox opens; List keeps to the filter's kind, when
// it has one, before it bounds what it reads. Decide holds the caller to the
// item's permission and refuses an item that changed since it was read. List
// keeps to the filter's locations and ends too (within, ends) before it bounds, so a filter
// searches every item, not only the newest.
type ApprovalSource interface {
	Kinds() []string
	List(ctx context.Context, tx pgx.Tx, f ApprovalFilter, sc ApprovalScopes) ([]Approval, error)
	Decide(ctx context.Context, p *PG, tx pgx.Tx, actorID string, d ApprovalDecision, approve bool, sc ApprovalScopes) (ApprovalDone, error)
}

var (
	approvalSourcesMu sync.RWMutex
	approvalSources   = []ApprovalSource{recordApprovals{}, connectionApprovals{}}
)

func currentApprovalSources() []ApprovalSource {
	approvalSourcesMu.RLock()
	defer approvalSourcesMu.RUnlock()
	return slices.Clone(approvalSources)
}

// ApprovalKinds is every kind some source has, in the sources' order.
func ApprovalKinds() []string {
	var out []string
	for _, s := range currentApprovalSources() {
		out = append(out, s.Kinds()...)
	}
	return out
}

// approvalSourceOf is the source of a kind, nil when none has it.
func approvalSourceOf(kind string) ApprovalSource {
	for _, s := range currentApprovalSources() {
		if slices.Contains(s.Kinds(), kind) {
			return s
		}
	}
	return nil
}

// approvalKindOf is the kind an item's id names: the part before its first
// separator.
func approvalKindOf(id string) string {
	for i := range len(id) {
		if id[i] == approvalSep {
			return id[:i]
		}
	}
	return ""
}

// approvalSep separates the parts of an item's id.
const approvalSep = '~'

// ListApprovals reads every item waiting for the caller, newest first, each
// source's in one read transaction.
func (p *PG) ListApprovals(ctx context.Context, f ApprovalFilter, sc ApprovalScopes) ([]Approval, error) {
	if f.Kind != "" && approvalSourceOf(f.Kind) == nil {
		return nil, ErrApprovalKind
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("storage: begin list approvals: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var within map[string]bool
	if f.Location != "" {
		if within, err = locationSubtree(ctx, tx, f.Location, sc.LocationRead); err != nil {
			return nil, err
		}
		f.within = slices.Sorted(maps.Keys(within))
	}
	if f.Upstream != "" {
		c, err := scopedByNameInScope(ctx, tx, componentConfig, f.Upstream, "component", sc.ComponentRead)
		if err != nil {
			return nil, err
		}
		f.upstreamID = c.ID
	}
	if f.Component != "" {
		c, err := scopedByNameInScope(ctx, tx, componentConfig, f.Component, "component", sc.ComponentRead)
		if err != nil {
			return nil, err
		}
		f.ends = append(f.ends, c.ID)
	}
	if f.System != "" {
		s, err := scopedByNameInScope(ctx, tx, systemConfig, f.System, "system", sc.SystemRead)
		if err != nil {
			return nil, err
		}
		f.ends = append(f.ends, s.ID)
	}
	out := []Approval{}
	for _, s := range currentApprovalSources() {
		if f.Kind != "" && !slices.Contains(s.Kinds(), f.Kind) {
			continue
		}
		items, err := s.List(ctx, tx, f, sc)
		if err != nil {
			return nil, err
		}
		for _, a := range items {
			if f.Kind != "" && a.Kind != f.Kind {
				continue
			}
			if f.upstreamID != "" && (a.Upstream == nil || a.Upstream.ID != f.upstreamID) {
				continue
			}
			if slices.ContainsFunc(f.ends, func(id string) bool { return !a.has(id) }) {
				continue
			}
			if within != nil && !slices.ContainsFunc(a.Locations, func(l ApprovalPlace) bool { return within[l.ID] }) {
				continue
			}
			out = append(out, a)
		}
	}
	slices.SortStableFunc(out, func(a, b Approval) int {
		return cmp.Or(b.ProposedAt.Compare(a.ProposedAt), cmp.Compare(a.ID, b.ID))
	})
	if len(out) > approvalsMost {
		out = out[:approvalsMost]
	}
	return out, nil
}

// locationSubtree is a location, found in the caller's read, and every one
// below it.
func locationSubtree(ctx context.Context, q querier, ref string, read scope.Set) (map[string]bool, error) {
	l, err := scopedByNameInScope(ctx, q, locationConfig, ref, "location", read)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `with recursive sub(id) as (
			select $1::uuid union select l.id from location l join sub on l.parent_id = sub.id
		) select id::text from sub`, l.ID)
	if err != nil {
		return nil, fmt.Errorf("storage: read the locations below a location: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: read the locations below a location: %w", err)
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// ApproveApprovals approves each item, each in its own transaction with its
// audit rows, so one refused item leaves the rest to go through.
func (p *PG) ApproveApprovals(ctx context.Context, actorID string, ds []ApprovalDecision, sc ApprovalScopes) ([]ApprovalResult, error) {
	return p.decideApprovals(ctx, actorID, ds, true, sc)
}

// RejectApprovals rejects each item, as ApproveApprovals approves them.
func (p *PG) RejectApprovals(ctx context.Context, actorID string, ids []string, sc ApprovalScopes) ([]ApprovalResult, error) {
	ds := make([]ApprovalDecision, len(ids))
	for i, id := range ids {
		ds[i] = ApprovalDecision{ID: id}
	}
	return p.decideApprovals(ctx, actorID, ds, false, sc)
}

// approvalAudit is the audit image of a decision: the item, what was decided,
// what was chosen, the relationship it made, and what the source says of it.
type approvalAudit struct {
	Name           string `json:"name,omitempty"`
	Kind           string `json:"kind"`
	Decision       string `json:"decision"`
	Choice         string `json:"choice,omitempty"`
	RelationshipID string `json:"relationship_id,omitempty"`
	// Start is when that relationship starts; the row's own time is the
	// approval's.
	Start *time.Time `json:"start,omitempty"`
	Item  any        `json:"item,omitempty"`
}

func (p *PG) decideApprovals(ctx context.Context, actorID string, ds []ApprovalDecision, approve bool, sc ApprovalScopes) ([]ApprovalResult, error) {
	verb, decision := "reject", "rejected"
	if approve {
		verb, decision = "approve", "approved"
	}
	out := make([]ApprovalResult, len(ds))
	// The records linked, whose rules are woken together at the end.
	var linked []string
	for i, d := range ds {
		out[i].ID = d.ID
		kind := approvalKindOf(d.ID)
		src := approvalSourceOf(kind)
		if src == nil {
			out[i].Err = ErrApprovalNotFound
			continue
		}
		// A slot that changed under the decision runs it again, as for a link made
		// by hand (CreateRelationship). One that keeps changing is no longer what
		// the approver was shown.
		done, err := retryDeadlock(ctx, func() (ApprovalDone, error) {
			return onceMoved(ctx, p, func() (ApprovalDone, error) {
				return p.decideOne(ctx, src, actorID, d, approve, sc, func(tx pgx.Tx, done ApprovalDone) error {
					return writeAuditRes(ctx, tx, actorID, verb, "approval", d.ID, nil,
						approvalAudit{Name: done.Name, Kind: kind, Decision: decision, Choice: d.Choice, RelationshipID: done.RelationshipID, Start: done.Start, Item: done.Audit})
				})
			})
		})
		if errors.Is(err, errFillSlotBusy) {
			err = ErrApprovalChanged
		}
		out[i].Err, out[i].RelationshipID = err, done.RelationshipID
		switch {
		case err != nil:
		case done.after != nil:
			done.after(ctx)
		case done.RelationshipID != "":
			linked = append(linked, done.RelationshipID)
		}
	}
	p.linked(ctx, linked...)
	return out, nil
}

func (p *PG) decideOne(ctx context.Context, src ApprovalSource, actorID string, d ApprovalDecision, approve bool, sc ApprovalScopes,
	audit func(pgx.Tx, ApprovalDone) error) (ApprovalDone, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return ApprovalDone{}, fmt.Errorf("storage: begin decide approval: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	done, err := src.Decide(ctx, p, tx, actorID, d, approve, sc)
	if err != nil {
		return ApprovalDone{}, err
	}
	if err := audit(tx, done); err != nil {
		return ApprovalDone{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ApprovalDone{}, fmt.Errorf("storage: commit decide approval: %w", err)
	}
	return done, nil
}
