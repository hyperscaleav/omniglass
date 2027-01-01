package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Relationships (#3632, Epic #3624): how two things in the fleet are joined.
// Each type keeps its own table (<type>_relationship): manages, a component
// (a UCC platform, a control processor) managing a system or another
// component on one record it reports, connection (#4165), a cable or a link
// between two components (connections.go), and schedules (#3633), a booking service
// scheduling a system on one record it reports. A relationship is made, listed, ended (its
// row stays, ended_at set, and its history with it) and, once ended, purged
// (the row and its history go, an audit row remains). Every write a person or
// token makes writes one audit row under resource "relationship"; a seed
// writes none.

// Relationship sentinels.
var (
	// ErrRelationshipNotFound is an id naming no relationship the caller may
	// see: none, or one with an end outside the caller's read (a
	// non-disclosing not-found; a list names that end and nothing more of it).
	ErrRelationshipNotFound = errors.New("storage: relationship not found")
	// ErrRelationshipForbidden is an end of a relationship by a caller who can
	// read both its ends and may update neither: either one is enough (#3889).
	ErrRelationshipForbidden = errors.New("storage: ending a relationship takes update on one of its ends")
	// ErrRelationshipTypeUnknown names a type the catalog does not hold.
	ErrRelationshipTypeUnknown = errors.New("storage: unknown relationship type")
	// ErrMembershipListNeedsEnd is a fleet list of memberships that names no
	// end: every component is a member of some system, so it would be one
	// unpaged answer with a row per component (#3755).
	ErrMembershipListNeedsEnd = errors.New("storage: a list of memberships must name an end")
	// ErrConnectionListNeedsEnd is the same for connections: a wired fleet has
	// several for each component.
	ErrConnectionListNeedsEnd = errors.New("storage: a list of connections must name an end")
	// ErrRelationshipEndKind is an end whose kind the type does not allow.
	ErrRelationshipEndKind = errors.New("storage: the relationship type does not allow this kind at this end")
	// ErrRelationshipItself is a relationship whose two ends are one thing: a
	// managing component's value with no record already lands on it.
	ErrRelationshipItself = errors.New("storage: a relationship does not point back at its own upstream")
	// ErrRelationshipInstance is an upstream instance that is not the record
	// the relationship names: a relationship names its record by its value.
	ErrRelationshipInstance = errors.New("storage: a relationship's upstream instance is its record's value")
	// ErrRelationshipRecord is a relationship that names no record: both a
	// key and a value.
	ErrRelationshipRecord = errors.New("storage: a relationship is on a record, named by its key and its value")
	// ErrRelationshipKind is a kind given for a relationship that is not a
	// connection: only a connection has one.
	ErrRelationshipKind = errors.New("storage: only a connection has a kind")
	// ErrRelationshipRecordTaken is a record that already has a live
	// relationship on this upstream, of either type: one subject per record.
	ErrRelationshipRecordTaken = errors.New("storage: this record already has a live relationship")
	// ErrRelationshipEnded is an end of a relationship already ended.
	ErrRelationshipEnded = errors.New("storage: the relationship has already ended")
	// ErrRelationshipNotEnded is a purge of a relationship still live: purge
	// removes only what is already ended.
	ErrRelationshipNotEnded = errors.New("storage: a relationship is purged only once it has ended")
	// ErrRelationshipCycle is a relationship whose upstream is already,
	// through others of its type, the downstream's downstream, or is the
	// downstream itself.
	ErrRelationshipCycle = errors.New("storage: the relationship would close a cycle of its type")
	// ErrRelationshipMembership is a relationship write that names a
	// membership: a membership is made and removed through a system's members
	// and slots, which keep its primary and its fills (#3636).
	ErrRelationshipMembership = errors.New("storage: a membership is made and removed through the system's members and slots")
	// ErrRelationshipBy is a way of making a relationship the schema does
	// not know.
	ErrRelationshipBy = errors.New("storage: unknown way of making a relationship")
)

// RelationshipEndError wraps a refusal from one end of a relationship write
// (its not-found, forbidden or ambiguity), so the API can say which end
// refused: both ends of a relationship can be components.
type RelationshipEndError struct {
	End  string // upstream or downstream
	Kind string // component or system
	Err  error
}

func (e *RelationshipEndError) Error() string {
	return fmt.Sprintf("relationship %s (%s): %v", e.End, e.Kind, e.Err)
}
func (e *RelationshipEndError) Unwrap() error { return e.Err }

// RelationshipInUseError refuses a purge while commands sent through the
// relationship are not settled, naming each: a purge removes the history a
// command still in flight reads its relationship from.
type RelationshipInUseError struct{ Commands []string }

func (e *RelationshipInUseError) Error() string {
	return "storage: not settled yet and sent through this relationship: " + strings.Join(e.Commands, ", ")
}

// Relationship is one relationship, each end by kind, uuid and name.
type Relationship struct {
	ID           string
	Type         string
	UpstreamKind string
	UpstreamID   string
	UpstreamName string
	// UpstreamLabel and DownstreamLabel are what an operator reads for each
	// end, empty when the end has none (the name then stands in).
	UpstreamLabel      string
	UpstreamInstance   string
	DownstreamKind     string
	DownstreamID       string
	DownstreamName     string
	DownstreamLabel    string
	DownstreamInstance *string
	// Key and Value name the upstream's record: the key a registered
	// property type, the value the upstream's own id for it.
	Key, Value string
	// Kind is what kind of connection a connection is, and Carries what it
	// carries: a row of the connection catalog each (connections.go). Its
	// UpstreamInstance is the port it comes from. PortState is how that port
	// stands (PortUp, PortDown, PortUnknown). A list and a create fill Carries
	// and PortState.
	Kind      string
	Carries   []connection.Carried
	PortState string
	// UpstreamHidden and DownstreamHidden are an end the reader cannot open
	// (ADR-4472): its kind, name and label are filled, and nothing else of it.
	// An upstream's is its id, its row (the record or the port), the record's
	// key and value and what it says of the record; a downstream's is its id
	// and its row. A create leaves both false.
	UpstreamHidden   bool
	DownstreamHidden bool
	By               string
	CreatedAt        time.Time
	EndedAt          *time.Time
	// LastReportedAt is when the upstream last reported the record (a
	// manages row's), nil until it has.
	LastReportedAt *time.Time
	// MissingSince is when a manages row's record went missing (a complete
	// read of the service's list left it out, or it was not reported in time),
	// nil while it is not.
	MissingSince *time.Time
	// Presence is what the upstream says of the record: live, missing, ended,
	// never_reported, or unknown while the upstream is not heard (#3633). A
	// schedules row keeps no presence: live, it reads unknown.
	Presence string
	// Match is what the driver's match says of a live relationship on a
	// record: the line that made it, and whether the match now disagrees. Nil
	// for one no match made and none speaks against (#3760). A list fills it.
	Match *MatchFinding
}

// RelationshipList is relationships as the caller may see them: every one with
// an end it can read, the other named and nothing more where it cannot
// (ADR-4472).
type RelationshipList struct {
	Relationships []Relationship
}

// RelationshipSpec is a relationship to make. Each end is named by kind and
// by name, uuid or dotted address (ADR-0062).
type RelationshipSpec struct {
	Type             string
	UpstreamKind     string
	Upstream         string
	UpstreamInstance string
	DownstreamKind   string
	Downstream       string
	Key, Value       string
	// Kind is a connection's, empty for any other type. Its UpstreamInstance is
	// the port it comes from.
	Kind string
	// By is how it is made: hand for a person or a token, seed for the lab
	// seed. Only a person's or a token's write is audited.
	By string
	// start is when an approved one starts, zero for linkStart to say.
	start time.Time
}

// RelationshipScopes are the caller's sets for a relationship read or write:
// each end resolves in its own kind's read, then its update. ComponentCommand is
// where the caller holds command:issue, which a link to a component takes on both
// ends (link_rights.go).
type RelationshipScopes struct {
	ComponentRead, ComponentUpdate scope.Set
	SystemRead, SystemUpdate       scope.Set
	ComponentCommand               scope.Set
}

func (sc RelationshipScopes) read(kind string) scope.Set {
	if kind == relationship.KindComponent {
		return sc.ComponentRead
	}
	return sc.SystemRead
}

func (sc RelationshipScopes) update(kind string) scope.Set {
	if kind == relationship.KindComponent {
		return sc.ComponentUpdate
	}
	return sc.SystemUpdate
}

// RelationshipFilter narrows the fleet list: by type, and by either end,
// each named by kind and by name, uuid or dotted address.
type RelationshipFilter struct {
	Type                       string
	UpstreamKind, Upstream     string
	DownstreamKind, Downstream string
}

// relationshipAudit is the audit image of a relationship: its type and both
// ends by name, so the row reads as the relationship it records.
type relationshipAudit struct {
	Type             string `json:"relationship_type"`
	UpstreamKind     string `json:"upstream_kind"`
	Upstream         string `json:"upstream"`
	UpstreamInstance string `json:"upstream_instance"`
	DownstreamKind   string `json:"downstream_kind"`
	Downstream       string `json:"downstream"`
	Key              string `json:"key,omitempty"`
	Value            string `json:"value,omitempty"`
	Kind             string `json:"kind,omitempty"`
	By               string `json:"by"`
	// Start is since when it counts, which for an approved one is before the
	// row's own time (linkStart).
	Start   time.Time  `json:"start"`
	EndedAt *time.Time `json:"ended_at,omitempty"`
	// MovedTo is the connection that took this one's place (#3752).
	MovedTo string `json:"moved_to,omitempty"`
}

func (r *Relationship) audit() relationshipAudit {
	return relationshipAudit{Type: r.Type, UpstreamKind: r.UpstreamKind, Upstream: r.UpstreamName, UpstreamInstance: r.UpstreamInstance,
		DownstreamKind: r.DownstreamKind, Downstream: r.DownstreamName, Key: r.Key, Value: r.Value, Kind: r.Kind, By: r.By, Start: r.CreatedAt, EndedAt: r.EndedAt}
}

// relationshipSQL is how one type's table reads as a Relationship: the read
// shape scanRelationship scans, over the table (alias r) joined to both ends
// and the record's key. The order columns carry names a union sorts by.
type relationshipSQL struct{ cols, from string }

// relationshipReads is every built type's read, by type name.
// TestEveryRelationshipTypeHasItsRead holds it to the catalog.
var relationshipReads = map[string]relationshipSQL{
	// A connection is on no record and keeps no presence. Its instances are the
	// ports it runs between, and its last column its kind.
	relationship.TypeConnection: {
		cols: `r.id::text as rel_id, 'connection' as rel_type, 'component', r.from_component_id::text, uc.name as up_name, coalesce(uc.label, ''), coalesce(r.from_port, '') as up_instance,
	'component', r.to_component_id::text, dc.name as down_name, coalesce(dc.label, ''), r.to_port,
	'' as key_name, '', r.by, r.created_at, r.ended_at, null::timestamptz, null::timestamptz,
	case when r.ended_at is not null then '` + presenceEnded + `' else '` + presenceUnknown + `' end, r.kind`,
		from: ` from connection_relationship r
	join component uc on uc.id = r.from_component_id
	join component dc on dc.id = r.to_component_id`,
	},
	relationship.TypeManages: {
		cols: `r.id::text as rel_id, 'manages' as rel_type, 'component', r.upstream_component_id::text, uc.name as up_name, coalesce(uc.label, ''), r.upstream_instance as up_instance,
	case when r.downstream_system_id is not null then 'system' else 'component' end,
	coalesce(r.downstream_component_id, r.downstream_system_id)::text, coalesce(ds.name, dc.name) as down_name, coalesce(ds.label, dc.label, ''), r.downstream_instance,
	pt.name as key_name, r.value, r.by, r.created_at, r.ended_at, l.last_reported_at, l.missing_since,
	case when r.ended_at is not null then '` + presenceEnded + `' when l.last_reported_at is null then '` + presenceNeverReported + `'
		when l.missing_since is not null then '` + presenceMissing + `' else '` + presenceLive + `' end, ''`,
		from: ` from manages_relationship r
	join component uc on uc.id = r.upstream_component_id
	left join component dc on dc.id = r.downstream_component_id
	left join system ds on ds.id = r.downstream_system_id
	join property_type pt on pt.id = r.key_id
	left join manages_relationship_live l on l.relationship_id = r.id`,
	},
	// A membership is on no record: it has no key, value or instance, and
	// keeps no presence, so live it reads unknown, as a schedules row does.
	relationship.TypeMembership: {
		cols: `r.id::text as rel_id, 'membership' as rel_type,
	case when r.upstream_system_id is not null then 'system' else 'component' end,
	coalesce(r.upstream_component_id, r.upstream_system_id)::text, coalesce(us.name, uc.name) as up_name, coalesce(us.label, uc.label, ''), '' as up_instance,
	'system', r.downstream_system_id::text, ds.name as down_name, coalesce(ds.label, ''), r.downstream_instance,
	'' as key_name, '', r.by, r.created_at, r.ended_at, null::timestamptz, null::timestamptz,
	case when r.ended_at is not null then '` + presenceEnded + `' else '` + presenceUnknown + `' end, ''`,
		from: ` from membership_relationship r
	left join component uc on uc.id = r.upstream_component_id
	left join system us on us.id = r.upstream_system_id
	join system ds on ds.id = r.downstream_system_id`,
	},
	relationship.TypeSchedules: {
		cols: `r.id::text as rel_id, 'schedules' as rel_type, 'component', r.upstream_component_id::text, uc.name as up_name, coalesce(uc.label, ''), r.upstream_instance as up_instance,
	'system', r.downstream_system_id::text, ds.name as down_name, coalesce(ds.label, ''), r.downstream_instance,
	pt.name as key_name, r.value, r.by, r.created_at, r.ended_at, null::timestamptz, null::timestamptz,
	case when r.ended_at is not null then '` + presenceEnded + `' else '` + presenceUnknown + `' end, ''`,
		from: ` from schedules_relationship r
	join component uc on uc.id = r.upstream_component_id
	join system ds on ds.id = r.downstream_system_id
	join property_type pt on pt.id = r.key_id`,
	},
}

// recordRows is every row of the types that route a record's values, live
// or ended (relationship.RecordRowsSQL): where a record a managing component
// or a booking service reports is placed.
var recordRows = relationship.RecordRowsSQL(relationship.Catalog())

// upstreamTypeSQL names how the component whose id is upstream relates, read
// with no owner in hand: a few index probes that stop at the first row, live
// before ended and manages before schedules (relationship.UpstreamTypeSQL).
func upstreamTypeSQL(upstream string) string {
	return relationship.UpstreamTypeSQL(relationship.Catalog(), upstream)
}

// servicesUnheard is which of the services given are not heard now
// (serviceUnheardSQL).
func servicesUnheard(ctx context.Context, q querier, ids []string) (map[string]bool, error) {
	unheard := map[string]bool{}
	if len(ids) == 0 {
		return unheard, nil
	}
	rows, err := q.Query(ctx, `select s.id::text from unnest($1::uuid[]) s(id) where `+serviceUnheardSQL("s.id"), ids)
	if err != nil {
		return nil, fmt.Errorf("storage: which services are not heard: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: which services are not heard: %w", err)
		}
		unheard[id] = true
	}
	return unheard, rows.Err()
}

// readUnheardPresence reads live or missing as unknown on each relationship
// whose service is not heard: the outage is the service's, so what it lists
// cannot be told. It asks once for all the services of the list, not once for
// each relationship.
func readUnheardPresence(ctx context.Context, q querier, rels []*Relationship) error {
	var ids []string
	seen := map[string]bool{}
	for _, r := range rels {
		if (r.Presence == presenceLive || r.Presence == presenceMissing) && !seen[r.UpstreamID] {
			seen[r.UpstreamID] = true
			ids = append(ids, r.UpstreamID)
		}
	}
	unheard, err := servicesUnheard(ctx, q, ids)
	if err != nil {
		return err
	}
	for _, r := range rels {
		if unheard[r.UpstreamID] && (r.Presence == presenceLive || r.Presence == presenceMissing) {
			r.Presence = presenceUnknown
		}
	}
	return nil
}

// readRelationship reads one relationship of a type by id, live or ended.
func readRelationship(ctx context.Context, q querier, relType, id string) (*Relationship, error) {
	rd := relationshipReads[relType]
	r, err := scanRelationship(q.QueryRow(ctx, `select `+rd.cols+rd.from+` where r.id = $1`, id))
	if err != nil {
		return nil, err
	}
	if err := readUnheardPresence(ctx, q, []*Relationship{r}); err != nil {
		return nil, err
	}
	return r, nil
}

func scanRelationship(row pgx.Row, extra ...any) (*Relationship, error) {
	var r Relationship
	dest := append([]any{&r.ID, &r.Type, &r.UpstreamKind, &r.UpstreamID, &r.UpstreamName, &r.UpstreamLabel, &r.UpstreamInstance,
		&r.DownstreamKind, &r.DownstreamID, &r.DownstreamName, &r.DownstreamLabel, &r.DownstreamInstance,
		&r.Key, &r.Value, &r.By, &r.CreatedAt, &r.EndedAt, &r.LastReportedAt, &r.MissingSince, &r.Presence, &r.Kind}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	return &r, nil
}

// ListRelationshipTypes reads the relationship type catalog, by name.
func (p *PG) ListRelationshipTypes(ctx context.Context) ([]relationship.Type, error) {
	rows, err := p.pool.Query(ctx, `select name, upstream_verb, downstream_verb, upstream_kinds, downstream_kinds,
		upstream_instances, downstream_instances, per_upstream_instance, per_downstream, extra_columns,
		upstream_permission, on_delete_upstream, on_delete_downstream, quorum_allowed, fills_slots, proposals,
		freshness, behaviors from relationship_type order by name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list relationship types: %w", err)
	}
	defer rows.Close()
	out := []relationship.Type{}
	for rows.Next() {
		var t relationship.Type
		var behaviors []byte
		if err := rows.Scan(&t.Name, &t.UpstreamVerb, &t.DownstreamVerb, &t.UpstreamKinds, &t.DownstreamKinds,
			&t.UpstreamInstances, &t.DownstreamInstances, &t.PerUpstreamInstance, &t.PerDownstream, &t.ExtraColumns,
			&t.UpstreamPermission, &t.OnDelete.Upstream, &t.OnDelete.Downstream, &t.QuorumAllowed, &t.FillsSlots, &t.Proposals,
			&t.Freshness, &behaviors); err != nil {
			return nil, fmt.Errorf("storage: scan relationship type: %w", err)
		}
		if err := json.Unmarshal(behaviors, &t.Behaviors); err != nil {
			return nil, fmt.Errorf("storage: relationship type %s behaviors: %w", t.Name, err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ReconcileRelationshipTypes makes relationship_type exactly types: the boot
// seed's write on every start. The table has no operator write path, so a
// type the code no longer ships is deleted rather than left to describe a
// table that is gone (the reconcile-and-delete carve-out).
func (p *PG) ReconcileRelationshipTypes(ctx context.Context, types []relationship.Type) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin reconcile relationship types: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	names := make([]string, 0, len(types))
	for _, t := range types {
		names = append(names, t.Name)
		behaviors, err := json.Marshal(t.Behaviors)
		if err != nil {
			return fmt.Errorf("storage: relationship type %s behaviors: %w", t.Name, err)
		}
		if _, err := tx.Exec(ctx, `insert into relationship_type (name, upstream_verb, downstream_verb, upstream_kinds, downstream_kinds,
				upstream_instances, downstream_instances, per_upstream_instance, per_downstream, extra_columns,
				upstream_permission, on_delete_upstream, on_delete_downstream, quorum_allowed, fills_slots, proposals,
				freshness, behaviors)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18::jsonb)
			on conflict (name) do update set upstream_verb = excluded.upstream_verb, downstream_verb = excluded.downstream_verb,
				upstream_kinds = excluded.upstream_kinds, downstream_kinds = excluded.downstream_kinds,
				upstream_instances = excluded.upstream_instances, downstream_instances = excluded.downstream_instances,
				per_upstream_instance = excluded.per_upstream_instance, per_downstream = excluded.per_downstream,
				extra_columns = excluded.extra_columns, upstream_permission = excluded.upstream_permission,
				on_delete_upstream = excluded.on_delete_upstream, on_delete_downstream = excluded.on_delete_downstream,
				quorum_allowed = excluded.quorum_allowed, fills_slots = excluded.fills_slots, proposals = excluded.proposals,
				freshness = excluded.freshness, behaviors = excluded.behaviors`,
			t.Name, t.UpstreamVerb, t.DownstreamVerb, t.UpstreamKinds, t.DownstreamKinds,
			t.UpstreamInstances, t.DownstreamInstances, t.PerUpstreamInstance, t.PerDownstream, t.ExtraColumns,
			t.UpstreamPermission, t.OnDelete.Upstream, t.OnDelete.Downstream, t.QuorumAllowed, t.FillsSlots, t.Proposals,
			t.Freshness, string(behaviors)); err != nil {
			return fmt.Errorf("storage: seed relationship type %s: %w", t.Name, err)
		}
	}
	if _, err := tx.Exec(ctx, `delete from relationship_type where name <> all($1::text[])`, names); err != nil {
		return fmt.Errorf("storage: reconcile relationship types: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit reconcile relationship types: %w", err)
	}
	return nil
}

// CreateRelationship makes one relationship, in one transaction with its
// audit row when a person or a token makes it. Each end resolves in its kind's
// read, a refusal wrapped in RelationshipEndError, and the caller is then held to
// every right a link takes on both ends (holdToLink, #3889), the same for every
// type. What else a type asks of its instance, and what it refuses, is
// insertRecordRelationship's.
func (p *PG) CreateRelationship(ctx context.Context, actorID string, spec RelationshipSpec, sc RelationshipScopes) (*Relationship, error) {
	// A slot that changed under the write runs it again (holdSlotFor).
	r, err := retryDeadlock(ctx, func() (*Relationship, error) {
		return onceMoved(ctx, p, func() (*Relationship, error) { return p.createRelationship(ctx, actorID, spec, sc) })
	})
	if err != nil {
		return nil, err
	}
	if r.Type == relationship.TypeConnection {
		// Where nothing else drives the rules, the write does.
		p.settleEvents(ctx)
		return r, nil
	}
	p.linked(ctx, r.ID)
	return r, nil
}

func (p *PG) createRelationship(ctx context.Context, actorID string, spec RelationshipSpec, sc RelationshipScopes) (*Relationship, error) {
	t, ok := relationship.ByName(spec.Type)
	if !ok {
		return nil, ErrRelationshipTypeUnknown
	}
	if t.Name == relationship.TypeMembership {
		return nil, ErrRelationshipMembership
	}
	if spec.UpstreamKind == "" {
		spec.UpstreamKind = relationship.KindComponent
	}
	if !t.AllowsEnd("upstream", spec.UpstreamKind) || !t.AllowsEnd("downstream", spec.DownstreamKind) {
		return nil, ErrRelationshipEndKind
	}
	if spec.By == "" {
		spec.By = relationship.ByHand
	}
	if !validBy(spec.By) {
		return nil, ErrRelationshipBy
	}
	if err := spec.valid(t); err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create relationship: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	downID, err := resolveRelationshipEnd(ctx, tx, "downstream", spec.DownstreamKind, spec.Downstream, sc.read(spec.DownstreamKind), sc.read(spec.DownstreamKind))
	if err != nil {
		return nil, err
	}
	upID, err := resolveRelationshipEnd(ctx, tx, "upstream", spec.UpstreamKind, spec.Upstream, sc.read(spec.UpstreamKind), sc.read(spec.UpstreamKind))
	if err != nil {
		return nil, err
	}
	if err := holdToLink(ctx, tx, []linkEnds{{upID, spec.DownstreamKind, downID}}, sc); err != nil {
		return nil, err
	}
	if t.Name == relationship.TypeConnection {
		made, err := p.createConnection(ctx, tx, actorID, upID, downID, spec)
		if err != nil {
			return nil, err
		}
		if err := p.fillConnections(ctx, tx, []*Relationship{made}); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("storage: commit create connection: %w", err)
		}
		return made, nil
	}
	// A link to a system fills the slot there that asks for the service (#3756).
	var slot *openSlot
	if t.FillsSlots && spec.DownstreamKind == relationship.KindSystem {
		if slot, err = holdSlotFor(ctx, tx, serviceSystem{upID, downID}); err != nil {
			return nil, err
		}
	}
	id, err := insertRecordRelationship(ctx, tx, t, upID, downID, spec)
	if err != nil {
		return nil, err
	}
	after, err := readRelationship(ctx, tx, t.Name, id)
	if err != nil {
		return nil, fmt.Errorf("storage: read new %s relationship: %w", t.Name, err)
	}
	if relationship.Audited(spec.By) {
		if err := writeAuditRes(ctx, tx, actorID, "create", "relationship", after.ID, nil, after.audit()); err != nil {
			return nil, err
		}
	}
	if err := p.fillByLink(ctx, tx, actorID, after, slot); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create relationship: %w", err)
	}
	return after, nil
}

// valid holds a new relationship's shape to its type, before any row is read.
func (spec *RelationshipSpec) valid(t relationship.Type) error {
	if t.Name == relationship.TypeConnection {
		return spec.validConnection()
	}
	if spec.Kind != "" {
		return ErrRelationshipKind
	}
	return spec.nameInstance()
}

// nameInstance holds a new relationship's upstream instance to its type:
// every type but a connection is on a record, named by its key and its value, and the
// value is the instance.
func (spec *RelationshipSpec) nameInstance() error {
	if spec.Key == "" || spec.Value == "" {
		return ErrRelationshipRecord
	}
	if err := validRecordValue(spec.Value); err != nil {
		return err
	}
	if spec.UpstreamInstance == "" {
		spec.UpstreamInstance = spec.Value
	}
	if spec.UpstreamInstance != spec.Value {
		return ErrRelationshipInstance
	}
	return nil
}

// insertRecordRelationship writes a relationship on a record, its ends
// resolved, into its type's table. A component does not manage itself
// (ErrRelationshipItself). A record that a live relationship of either type on
// this upstream already places is refused (ErrRelationshipRecordTaken): a
// record has one subject. A manages row between two components may not close
// a loop of managing components (ErrRelationshipCycle); one lock covers every
// such write, so the check reads a settled set. It lets go of the upstream's
// unmatched record, if it had one, and of what the match proposed for it.
func insertRecordRelationship(ctx context.Context, tx pgx.Tx, t relationship.Type, upID, downID string, spec RelationshipSpec) (string, error) {
	if spec.UpstreamKind == spec.DownstreamKind && upID == downID {
		return "", ErrRelationshipItself
	}
	keyID, err := recordKeyID(ctx, tx, spec.Key)
	if err != nil {
		return "", err
	}
	if err := holdRecords(ctx, tx, upID, recordRef{keyID, spec.Value}); err != nil {
		return "", err
	}
	var taken bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from `+recordRows+` r
			where upstream_component_id = $1 and key_id = $2 and value = $3 and ended_at is null)`,
		upID, keyID, spec.Value).Scan(&taken); err != nil {
		return "", fmt.Errorf("storage: read the record's relationship: %w", err)
	}
	if taken {
		return "", ErrRelationshipRecordTaken
	}
	if t.Name == relationship.TypeManages && spec.DownstreamKind == relationship.KindComponent {
		if err := relationshipLoopLock(ctx, tx, relationship.TypeManages); err != nil {
			return "", err
		}
		cycle, err := relationshipLoop(ctx, tx, "manages_relationship", "upstream_component_id", "downstream_component_id", upID, downID)
		if err != nil {
			return "", err
		}
		if cycle {
			return "", ErrRelationshipCycle
		}
	}
	if err := lockLostValues(ctx, tx, downID); err != nil {
		return "", err
	}
	start := spec.start
	if start.IsZero() {
		if start, err = linkStart(ctx, tx, t.Name, upID, keyID, spec.Value, downID); err != nil {
			return "", err
		}
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into `+t.Table()+`
			(upstream_component_id, upstream_instance, `+t.EndColumn("downstream", spec.DownstreamKind)+`, key_id, value, by, created_at)
		values ($1, $2, $3, $4, $5, $6, $7) returning id`,
		upID, spec.UpstreamInstance, downID, keyID, spec.Value, spec.By, start).Scan(&id); err != nil {
		// The lock and the check above make this unreachable today; a
		// unique violation still reads as the record being taken, a 409,
		// never a raw database error.
		if isUniqueViolation(err) {
			return "", ErrRelationshipRecordTaken
		}
		return "", fmt.Errorf("storage: insert %s relationship: %w", t.Name, err)
	}
	// The record is placed now, so its unmatched record goes in the same
	// transaction.
	if _, err := tx.Exec(ctx, `delete from unmatched_record where upstream_component_id = $1 and key_id = $2 and value = $3`,
		upID, keyID, spec.Value); err != nil {
		return "", fmt.Errorf("storage: let go of the unmatched record: %w", err)
	}
	// Nothing is proposed for it until the match looks at it again: were this
	// link ended first, what it was proposed for would be offered again (#3889).
	// Its values land on what it is linked to now, so those kept for a person
	// to read go.
	if _, err := tx.Exec(ctx, `delete from service_record_field where service_id = $1 and key_id = $2 and value = $3 and not compared`,
		upID, keyID, spec.Value); err != nil {
		return "", fmt.Errorf("storage: let go of the values kept to read: %w", err)
	}
	var record string
	var moving bool
	if err := tx.QueryRow(ctx, `insert into service_record as s (service_id, key_id, value, was_linked) values ($1, $2, $3, true)
		on conflict (service_id, key_id, value) do update set was_linked = true, first_match = false, moved = false, proposed_since = '{}', unlinked_from = null
		returning s.id::text, `+valuesMovingSQL("s.id"), upID, keyID, spec.Value).Scan(&record, &moving); err != nil {
		return "", fmt.Errorf("storage: note that the record is linked: %w", err)
	}
	if moving {
		return "", &valuesMovingError{record}
	}
	// What it sent since the link starts is about its subject now.
	if err := giveSubject(ctx, tx, subjectWindow{record: record, kind: spec.DownstreamKind, id: downID, start: start, until: endOfTime}); err != nil {
		return "", err
	}
	if err := foundAgain(ctx, tx, downID, record); err != nil {
		return "", err
	}
	return id, nil
}

// recordRef is a record of a service: its key and its value.
type recordRef struct{ keyID, value string }

// holdRecords takes a service's records before a write that places them. For
// each, its lock, so two writes racing on one record run one after the other and
// the second sees the first's row; then each one's unmatched record; then each
// one's service_record row. Several come in the order the matching pass takes a
// round's (writeMatches), by key and value. All of it comes before the lock every
// manages link shares (relationshipLoopLock) and before a relationship's row:
// taken after either, a write would hold others up behind a round of the pass, or
// deadlock with one. Taking a record twice in one transaction is harmless.
func holdRecords(ctx context.Context, tx pgx.Tx, upID string, recs ...recordRef) error {
	// Before any row a landing takes: no batch of the service is part way in
	// while its records are placed.
	if err := lockAdvisory(ctx, tx, recordServiceLock(upID)); err != nil {
		return err
	}
	for _, r := range recs {
		if err := lockAdvisory(ctx, tx, recordLockKey(upID, r.keyID, r.value)); err != nil {
			return err
		}
	}
	for _, r := range recs {
		if _, err := tx.Exec(ctx, `select 1 from unmatched_record where upstream_component_id = $1 and key_id = $2 and value = $3 for update`,
			upID, r.keyID, r.value); err != nil {
			return fmt.Errorf("storage: hold the unmatched record: %w", err)
		}
	}
	for _, r := range recs {
		if _, err := tx.Exec(ctx, `select 1 from service_record where service_id = $1 and key_id = $2 and value = $3 for no key update`,
			upID, r.keyID, r.value); err != nil {
			return fmt.Errorf("storage: hold the record: %w", err)
		}
	}
	return nil
}

// linkStart is when a new relationship on a record starts (#3889): when the match
// first proposed this same thing for it, when that is what waits, so what the
// service reported while the proposal waited counts, and otherwise now. It is
// never before an earlier relationship of the record, of either type, ended.
// After a wrong link was purged it is that link's start, when that is earlier:
// what the wrong one covered was the right one's all along.
func linkStart(ctx context.Context, tx pgx.Tx, relType, upID, keyID, value, downID string) (time.Time, error) {
	var at time.Time
	if err := tx.QueryRow(ctx, `select greatest(
			least((select s.unlinked_from from service_record s where s.service_id = $1 and s.key_id = $2 and s.value = $3),
			coalesce((select s.proposed_since[array_position(s.candidate_ids, $4::uuid)] from service_record s
				where $5 and s.service_id = $1 and s.key_id = $2 and s.value = $3
				  and not exists (select 1 from approval_rejection j where j.service_id = s.service_id and j.key_id = s.key_id
					and j.value = s.value and $4::uuid = any(j.target_ids))), now())),
			(select max(r.ended_at) from `+recordRows+` r where r.upstream_component_id = $1 and r.key_id = $2 and r.value = $3))`,
		upID, keyID, value, downID, relType == relationship.TypeManages).Scan(&at); err != nil {
		return at, fmt.Errorf("storage: read when a relationship starts: %w", err)
	}
	return at, nil
}

// EndRelationship ends a live relationship: ended_at is set and the row
// stays, so it reads in relationship history as true until now. Either side
// may end it (#3889): update on one end is enough, whether or not the caller
// can read the other. A person's or a token's end writes one audit row.
func (p *PG) EndRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) error {
	// An end and a delete of the far component can each wait on the other.
	ended, err := retryDeadlock(ctx, func() (*Relationship, error) { return p.endRelationship(ctx, actorID, id, sc) })
	if err != nil {
		return err
	}
	if ended.Type == relationship.TypeConnection {
		p.settleEvents(ctx)
		return nil
	}
	// An end moves no value, so what stood on the record's goes before it
	// answers.
	if _, err := p.lookAgain(ctx, actorID, ended.DownstreamID); err != nil {
		slog.Warn("what a rule held on a record that left is let go of later", "facility", "match", "error", err.Error())
	}
	p.settleRecordValues()
	return nil
}

// endRelationship is EndRelationship's transaction. It returns the relationship
// as it was.
func (p *PG) endRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) (*Relationship, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin end relationship: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockLink(ctx, tx, id); err != nil {
		return nil, err
	}
	before, err := lockRelationshipToEnd(ctx, tx, id, sc)
	if err != nil {
		return nil, err
	}
	if before.Type == relationship.TypeConnection {
		err = p.endConnectionRow(ctx, tx, actorID, before)
	} else {
		err = p.endLockedRelationship(ctx, tx, actorID, before, time.Time{}, false)
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit end relationship: %w", err)
	}
	return before, nil
}

// endLockedRelationship ends a relationship lockRelationshipToEnd holds,
// as a person does: the row stays as history, a manages one is remembered so
// the match never proposes it again, and one audit row says who ended it. It
// ends now, or at the time given. The slot it fills is left empty (#3756),
// unless keepsFill: the caller then moves the fill to the link that replaces it
// (moveLinkFill).
func (p *PG) endLockedRelationship(ctx context.Context, tx pgx.Tx, actorID string, before *Relationship, at time.Time, keepsFill bool) error {
	if before.EndedAt != nil {
		return ErrRelationshipEnded
	}
	if err := lockLostValues(ctx, tx, before.DownstreamID); err != nil {
		return err
	}
	if err := p.payDueStreaks(ctx, tx, before); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update `+relationshipTable(before.Type)+` set ended_at = greatest(coalesce($2::timestamptz, now()), created_at) where id = $1`, before.ID, zeroNil(at)); err != nil {
		return fmt.Errorf("storage: end relationship: %w", err)
	}
	if err := keepEnded(ctx, tx, before); err != nil {
		return err
	}
	after, err := readRelationship(ctx, tx, before.Type, before.ID)
	if err != nil {
		return fmt.Errorf("storage: read ended relationship: %w", err)
	}
	record, _, err := recordOf(ctx, tx, before)
	if err != nil {
		return err
	}
	if err := endMoves(ctx, tx, record, *after.EndedAt); err != nil {
		return err
	}
	if err := p.noteLost(ctx, tx, before.DownstreamKind, []string{before.DownstreamID}, before.UpstreamID, record); err != nil {
		return err
	}
	if err := noteRules(ctx, tx, record, before.DownstreamKind, before.DownstreamID); err != nil {
		return err
	}
	if err := writeAuditRes(ctx, tx, actorID, "end", "relationship", before.ID, before.audit(), after.audit()); err != nil {
		return err
	}
	if keepsFill {
		return nil
	}
	return p.endLinkFill(ctx, tx, actorID, before)
}

// keepEnded remembers a manages relationship a person ended, whoever made it,
// so the driver's match never proposes it again, even once the ended row is
// purged (#3760). A match proposes nothing else, so a schedules relationship has
// nothing to remember.
func keepEnded(ctx context.Context, tx pgx.Tx, r *Relationship) error {
	if r.Type != relationship.TypeManages {
		return nil
	}
	if _, err := tx.Exec(ctx, `insert into match_ended (service_id, key_id, value, component_id, system_id)
		select upstream_component_id, key_id, value, downstream_component_id, downstream_system_id from manages_relationship
		where id = $1
		on conflict do nothing`, r.ID); err != nil {
		return fmt.Errorf("storage: remember what a person ended: %w", err)
	}
	return nil
}

// PurgeRelationship removes an ended relationship and every history row of
// it, in one transaction with an audit row naming who purged it: a
// relationship that was never true goes with its history. It deletes the row
// first, then the history, so the history row the delete's own trigger writes
// goes too. A live relationship is refused (ErrRelationshipNotEnded): end it
// first, as purge removes only what is already deleted elsewhere. One that a
// command not yet settled was sent through is refused, naming each command
// (RelationshipInUseError). It takes both ends (lockRelationshipToPurge): it
// removes history both sides may need.
func (p *PG) PurgeRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) error {
	_, err := onceMoved(ctx, p, func() (struct{}, error) { return struct{}{}, p.purgeRelationship(ctx, actorID, id, sc) })
	if err == nil {
		p.settleRecordValues()
	}
	return err
}

func (p *PG) purgeRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin purge relationship: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockLink(ctx, tx, id); err != nil {
		return err
	}
	before, err := lockRelationshipToPurge(ctx, tx, id, sc)
	if err != nil {
		return err
	}
	if before.EndedAt == nil {
		return ErrRelationshipNotEnded
	}
	if before.Type != relationship.TypeConnection {
		if err := purgeRecord(ctx, tx, before); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `delete from `+relationshipTable(before.Type)+` where id = $1`, before.ID); err != nil {
		return fmt.Errorf("storage: purge relationship: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from relationship_history where relationship_id = $1`, before.ID); err != nil {
		return fmt.Errorf("storage: purge relationship history: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "purge", "relationship", before.ID, before.audit(), nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit purge relationship: %w", err)
	}
	return nil
}

// purgeRecord undoes, before its row goes, what a relationship on a record made
// about its subject. It refuses while a command sent through it is not settled.
func purgeRecord(ctx context.Context, tx pgx.Tx, before *Relationship) error {
	// A command is sent through a live relationship only, under a share lock on
	// its row, so no new one can appear between this read and the delete.
	rows, err := tx.Query(ctx, `select c.id || ' (' || ct.name || ')' from command c join command_type ct on ct.id = c.command_type_id
		where c.relationship_id = $1 and c.status = 'issued' order by c.id`, before.ID)
	if err != nil {
		return fmt.Errorf("storage: commands sent through the relationship: %w", err)
	}
	blockers, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: commands sent through the relationship: %w", err)
	}
	if len(blockers) > 0 {
		return &RelationshipInUseError{Commands: blockers}
	}
	// A purged link was never true: what it made about its subject has none
	// again.
	record, keyID, err := recordOf(ctx, tx, before)
	if err != nil {
		return err
	}
	// Every value that came through it goes, however the device dated it,
	// unless another link of the record names the same thing: then its time is
	// all that tells the two apart.
	w := subjectWindow{record: record, kind: ownerRecord, wasKind: before.DownstreamKind, was: before.DownstreamID, start: before.CreatedAt, until: *before.EndedAt}
	var again, moving bool
	if err := tx.QueryRow(ctx, `select `+valuesMovingSQL("nullif($6, '')::uuid")+`, exists (select 1 from `+recordRows+` r where r.upstream_component_id = $1 and r.key_id = $2 and r.value = $3
		and coalesce(r.downstream_component_id, r.downstream_system_id) = $4::uuid and r.id <> $5::uuid)`,
		before.UpstreamID, keyID, before.Value, before.DownstreamID, before.ID, record).Scan(&moving, &again); err != nil {
		return fmt.Errorf("storage: read the record's other relationships: %w", err)
	}
	if moving {
		return &valuesMovingError{record}
	}
	if !again {
		w.start, w.until = time.Unix(0, 0).UTC(), endOfTime
	}
	if err := giveSubject(ctx, tx, w); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update service_record set unlinked_from = least(unlinked_from, $2::timestamptz) where id = nullif($1, '')::uuid`, record, before.CreatedAt); err != nil {
		return fmt.Errorf("storage: note since when the record waits: %w", err)
	}
	return nil
}

// lockRelationship reads and locks one relationship by id for a write, and
// checks nothing of the caller.
func lockRelationship(ctx context.Context, tx pgx.Tx, id string) (*Relationship, error) {
	if !isUUID(id) {
		return nil, ErrRelationshipNotFound
	}
	for _, name := range relationship.Names() {
		tag, err := tx.Exec(ctx, `select 1 from `+relationshipTable(name)+` where id = $1 for update`, id)
		if err != nil {
			return nil, fmt.Errorf("storage: lock relationship: %w", err)
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		r, err := readRelationship(ctx, tx, name, id)
		if err != nil {
			return nil, fmt.Errorf("storage: read relationship: %w", err)
		}
		return r, nil
	}
	return nil, ErrRelationshipNotFound
}

// lockRelationshipToEnd locks one relationship for its end, and holds the
// caller to one end of it (#3889): update on either is enough. One who may
// update neither is refused when it can read both, and otherwise finds
// nothing. A membership is held to both ends, as its purge is, and then
// refused: it is ended through its system.
func lockRelationshipToEnd(ctx context.Context, tx pgx.Tx, id string, sc RelationshipScopes) (*Relationship, error) {
	r, err := lockRelationship(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if r.Type == relationship.TypeMembership {
		return nil, holdToBothEnds(ctx, tx, r, sc)
	}
	readable := 0
	for _, end := range []struct{ kind, id string }{{r.UpstreamKind, r.UpstreamID}, {r.DownstreamKind, r.DownstreamID}} {
		ok, err := inScopeTree(ctx, tx, relationshipEndTable(end.kind), end.id, sc.read(end.kind))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		readable++
		if ok, err = inScopeTree(ctx, tx, relationshipEndTable(end.kind), end.id, sc.update(end.kind)); err != nil {
			return nil, err
		} else if ok {
			return r, nil
		}
	}
	if readable < 2 {
		return nil, ErrRelationshipNotFound
	}
	return nil, ErrRelationshipForbidden
}

// lockRelationshipToPurge locks one relationship for its purge, and holds the
// caller to both ends of it.
func lockRelationshipToPurge(ctx context.Context, tx pgx.Tx, id string, sc RelationshipScopes) (*Relationship, error) {
	r, err := lockRelationship(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err := holdToBothEnds(ctx, tx, r, sc); err != nil {
		return nil, err
	}
	return r, nil
}

// holdToBothEnds holds a caller to both ends of a relationship: each inside
// read (else not found), the downstream inside update and the upstream inside
// the type's upstream_permission (else the refusing end's forbidden, wrapped).
// A membership is then refused whoever asks.
func holdToBothEnds(ctx context.Context, tx pgx.Tx, r *Relationship, sc RelationshipScopes) error {
	t, _ := relationship.ByName(r.Type)
	for _, end := range []struct{ name, kind, id string }{{"downstream", r.DownstreamKind, r.DownstreamID}, {"upstream", r.UpstreamKind, r.UpstreamID}} {
		ok, err := inScopeTree(ctx, tx, relationshipEndTable(end.kind), end.id, sc.read(end.kind))
		if err != nil {
			return err
		}
		if !ok {
			return ErrRelationshipNotFound
		}
	}
	upAction := sc.update(r.UpstreamKind)
	if t.UpstreamPermission == relationship.PermissionRead {
		upAction = sc.read(r.UpstreamKind)
	}
	for _, end := range []struct {
		name, kind, id string
		set            scope.Set
	}{{"downstream", r.DownstreamKind, r.DownstreamID, sc.update(r.DownstreamKind)}, {"upstream", r.UpstreamKind, r.UpstreamID, upAction}} {
		ok, err := inScopeTree(ctx, tx, relationshipEndTable(end.kind), end.id, end.set)
		if err != nil {
			return err
		}
		if !ok {
			return &RelationshipEndError{End: end.name, Kind: end.kind, Err: relationshipEndForbidden(end.kind)}
		}
	}
	if t.Name == relationship.TypeMembership {
		return ErrRelationshipMembership
	}
	return nil
}

// resolveRelationshipEnd resolves one end of a write in its kind's read then
// action scope. The reference arrives in the request body, so it goes
// through the body-reference seam, and every refusal is wrapped as that
// end's.
func resolveRelationshipEnd(ctx context.Context, q txQuerier, end, kind, ref string, read, action scope.Set) (string, error) {
	var id string
	var err error
	switch kind {
	case relationship.KindComponent:
		var v *Component
		if v, err = resolvePlacementWriteRef(ctx, q, componentConfig, ref, read, action); err == nil {
			id = v.ID
		}
	case relationship.KindSystem:
		var v *System
		if v, err = resolvePlacementWriteRef(ctx, q, systemConfig, ref, read, action); err == nil {
			id = v.ID
		}
	default:
		return "", ErrRelationshipEndKind
	}
	if err != nil {
		return "", &RelationshipEndError{End: end, Kind: kind, Err: err}
	}
	return id, nil
}

// resolveRelationshipFilterEnd resolves a list filter's end in its kind's
// read scope, for a non-disclosing not-found outside it.
func resolveRelationshipFilterEnd(ctx context.Context, q querier, end, kind, ref string, sc RelationshipScopes) (string, error) {
	var id string
	var err error
	switch kind {
	case relationship.KindComponent:
		var v *Component
		if v, err = scopedByNameInScope(ctx, q, componentConfig, ref, "component", sc.ComponentRead); err == nil {
			id = v.ID
		}
	case relationship.KindSystem:
		var v *System
		if v, err = scopedByNameInScope(ctx, q, systemConfig, ref, "system", sc.SystemRead); err == nil {
			id = v.ID
		}
	default:
		return "", ErrRelationshipEndKind
	}
	if err != nil {
		return "", &RelationshipEndError{End: end, Kind: kind, Err: err}
	}
	return id, nil
}

// ListRelationships is the fleet list: every live relationship with an end the
// caller can read, narrowed by the filter (RelationshipList). A filter naming
// an end the caller cannot read is that end's not-found.
func (p *PG) ListRelationships(ctx context.Context, f RelationshipFilter, sc RelationshipScopes) (*RelationshipList, error) {
	if f.Type != "" {
		if _, ok := relationship.ByName(f.Type); !ok {
			return nil, ErrRelationshipTypeUnknown
		}
	}
	if f.Upstream == "" && f.Downstream == "" {
		switch f.Type {
		case relationship.TypeMembership:
			return nil, ErrMembershipListNeedsEnd
		case relationship.TypeConnection:
			return nil, ErrConnectionListNeedsEnd
		}
	}
	ids := map[string]string{}
	for _, end := range []struct{ name, kind, ref string }{{"upstream", f.UpstreamKind, f.Upstream}, {"downstream", f.DownstreamKind, f.Downstream}} {
		if end.ref == "" {
			continue
		}
		id, err := resolveRelationshipFilterEnd(ctx, p.pool, end.name, end.kind, end.ref, sc)
		if err != nil {
			return nil, err
		}
		ids[end.name] = id
	}
	q, ok := fleetRelationshipsQuery(f.Type, f.UpstreamKind, ids["upstream"], f.DownstreamKind, ids["downstream"], sc)
	if !ok {
		return &RelationshipList{Relationships: []Relationship{}}, nil
	}
	return p.runRelationshipList(ctx, q, sc)
}

// ListSystemRelationships is one system's relationships: the system resolves
// in system read (a non-disclosing not-found outside it), and every live
// relationship it is an end of is listed (RelationshipList).
func (p *PG) ListSystemRelationships(ctx context.Context, system string, sc RelationshipScopes) (*RelationshipList, error) {
	s, err := scopedByNameInScope(ctx, p.pool, systemConfig, system, "system", sc.SystemRead)
	if err != nil {
		return nil, err
	}
	return p.runRelationshipList(ctx, systemRelationshipsQuery(s.ID, sc), sc)
}

// ListComponentRelationships is one component's relationships, at either end,
// of relType when it is named: the component resolves in component read (a
// non-disclosing not-found outside it), and every live relationship it is an
// end of is listed (RelationshipList).
func (p *PG) ListComponentRelationships(ctx context.Context, component, relType string, sc RelationshipScopes) (*RelationshipList, error) {
	if relType != "" {
		if _, ok := relationship.ByName(relType); !ok {
			return nil, ErrRelationshipTypeUnknown
		}
	}
	c, err := scopedByNameInScope(ctx, p.pool, componentConfig, component, "component", sc.ComponentRead)
	if err != nil {
		return nil, err
	}
	q, ok := componentRelationshipsQuery(c.ID, relType, sc)
	if !ok {
		return &RelationshipList{Relationships: []Relationship{}}, nil
	}
	return p.runRelationshipList(ctx, q, sc)
}

// relationshipListQuery is a relationship list's statement over the types'
// own tables: the live rows with an end the caller can read. It carries the
// caller's read scope in the statement, so the database returns nothing of a
// closed end but its kind, name and label. Args binds it.
type relationshipListQuery struct {
	Rows string
	Args []any
}

// relationshipEndIs narrows a list to the rows one end of which is an id.
type relationshipEndIs struct{ end, kind, id string }

// fleetRelationshipsQuery is the fleet list's statements: every live
// relationship (of relType, when named) with an end the caller can read,
// narrowed to the ends given by id (each of the kind named beside it), and
// membership and connection only when an end is named. false when no type can
// hold such a row.
func fleetRelationshipsQuery(relType, upstreamKind, upstreamID, downstreamKind, downstreamID string, sc RelationshipScopes) (relationshipListQuery, bool) {
	var ends []relationshipEndIs
	for _, e := range []relationshipEndIs{{"upstream", upstreamKind, upstreamID}, {"downstream", downstreamKind, downstreamID}} {
		if e.id != "" {
			ends = append(ends, e)
		}
	}
	// Unnarrowed, the list leaves membership and connection out: every
	// component in the fleet is a member of some system and most are wired, so
	// it would be a row or more per component in one unpaged answer. Naming an
	// end lists them; naming the type alone is refused (ListRelationships).
	if relType == "" && len(ends) == 0 {
		return relationshipsQueryOf(func(t relationship.Type) bool {
			return t.Name != relationship.TypeMembership && t.Name != relationship.TypeConnection
		},
			[][]relationshipEndIs{ends}, sc)
	}
	return relationshipsQuery(relType, [][]relationshipEndIs{ends}, sc)
}

// systemRelationshipsQuery is one system's list statements: those it is the
// downstream of and those it is the upstream of (a membership, when it fills
// a slot on another system, #3636), each read by that end's own index. A
// membership never has one system at both ends, so no row is in both.
func systemRelationshipsQuery(systemID string, sc RelationshipScopes) relationshipListQuery {
	q, _ := relationshipsQuery("", [][]relationshipEndIs{
		{{"downstream", relationship.KindSystem, systemID}},
		{{"upstream", relationship.KindSystem, systemID}},
	}, sc)
	return q
}

// componentRelationshipsQuery is one component's list statements: those it is
// the upstream of and those it is the downstream of, each read by that end's
// own index. No relationship has one component at both ends, so no row is in
// both. false when no type can hold such a row.
func componentRelationshipsQuery(componentID, relType string, sc RelationshipScopes) (relationshipListQuery, bool) {
	return relationshipsQuery(relType, [][]relationshipEndIs{
		{{"upstream", relationship.KindComponent, componentID}},
		{{"downstream", relationship.KindComponent, componentID}},
	}, sc)
}

// relationshipsQuery renders a list's statements as one arm for each type that
// can hold the rows asked for (relType alone when it is named) and each set of
// ends in either: a row is listed when every end of one set is the id given.
// A row is listed when the caller can read either of its ends, and the last two
// columns say which. false when no type has an arm.
func relationshipsQuery(relType string, either [][]relationshipEndIs, sc RelationshipScopes) (relationshipListQuery, bool) {
	return relationshipsQueryOf(func(t relationship.Type) bool { return relType == "" || t.Name == relType }, either, sc)
}

// relationshipsQueryOf is relationshipsQuery over the types typeFits admits.
func relationshipsQueryOf(typeFits func(relationship.Type) bool, either [][]relationshipEndIs, sc RelationshipScopes) (relationshipListQuery, bool) {
	var args []any
	// param is the statement's placeholder for an end's id, one per id.
	param := map[string]int{}
	for _, ends := range either {
		for _, e := range ends {
			if param[e.id] == 0 {
				args = append(args, e.id)
				param[e.id] = len(args)
			}
		}
	}
	type arm struct {
		t    relationship.Type
		ends []relationshipEndIs
	}
	var arms []arm
	systems := false
	for _, t := range relationship.Catalog() {
		for _, ends := range either {
			fits := typeFits(t)
			for _, e := range ends {
				fits = fits && t.AllowsEnd(e.end, e.kind)
			}
			if fits {
				arms = append(arms, arm{t, ends})
				systems = systems || t.AllowsEnd("upstream", relationship.KindSystem) || t.AllowsEnd("downstream", relationship.KindSystem)
			}
		}
	}
	if len(arms) == 0 {
		return relationshipListQuery{}, false
	}
	cf := newNamedReadFilter(componentTable, sc.ComponentRead, len(args)+1, "vis_comp")
	args = append(args, cf.Args...)
	// The system filter binds its arguments only when some arm reads it.
	var sf readFilter
	if systems {
		sf = newNamedReadFilter(systemTable, sc.SystemRead, len(args)+1, "vis_sys")
		args = append(args, sf.Args...)
	}
	// readable is whether the caller can read the end, whichever of its kinds
	// the row holds.
	readable := func(t relationship.Type, end string, kinds []string) string {
		var or []string
		for _, k := range kinds {
			col, f := "r."+t.EndColumn(end, k), cf
			if k == relationship.KindSystem {
				f = sf
			}
			or = append(or, "("+col+" is not null and "+f.Pred(col)+")")
		}
		return "(" + strings.Join(or, " or ") + ")"
	}
	var rows []string
	for _, a := range arms {
		where := "r.ended_at is null"
		for _, e := range a.ends {
			where += fmt.Sprintf(" and r.%s = $%d::uuid", a.t.EndColumn(e.end, e.kind), param[e.id])
		}
		up, down := readable(a.t, "upstream", a.t.UpstreamKinds), readable(a.t, "downstream", a.t.DownstreamKinds)
		rd := relationshipReads[a.t.Name]
		rows = append(rows, "select "+rd.cols+", "+up+", "+down+rd.from+" where "+where+" and ("+down+" or "+up+")")
	}
	with := joinReadFilters(cf, sf)
	return relationshipListQuery{
		Rows: with + `
		select rel_id, rel_type, up_kind, ` + openOnly("up_open", "up_id", "''") + ` as up_id, up_name, up_label,
			` + openOnly("up_open", "up_instance", "''") + ` as up_instance,
			down_kind, ` + openOnly("down_open", "down_id", "''") + ` as down_id, down_name, down_label,
			` + openOnly("down_open", "down_instance", "null") + ` as down_instance,
			` + openOnly("up_open", "key_name", "''") + ` as key_name, ` + openOnly("up_open", "value", "''") + ` as value,
			by, created_at, ended_at, ` + openOnly("up_open", "last_reported_at", "null") + ` as last_reported_at,
			` + openOnly("up_open", "missing_since", "null") + ` as missing_since, ` + openOnly("up_open", "presence", "''") + ` as presence,
			kind, up_open, down_open
		from (
		` + strings.Join(rows, `
		union all `) + `
		) as x(rel_id, rel_type, up_kind, up_id, up_name, up_label, up_instance, down_kind, down_id, down_name, down_label,
			down_instance, key_name, value, by, created_at, ended_at, last_reported_at, missing_since, presence, kind, up_open, down_open)
		order by down_name, up_name, key_name, up_instance, rel_type, rel_id`,
		Args: args,
	}, true
}

// relationshipTable is a built type's own table.
func relationshipTable(relType string) string {
	t, _ := relationship.ByName(relType)
	return t.Table()
}

// runRelationshipList runs a list's statement, then fills what the match
// says of its rows.
func (p *PG) runRelationshipList(ctx context.Context, q relationshipListQuery, sc RelationshipScopes) (*RelationshipList, error) {
	out := &RelationshipList{Relationships: []Relationship{}}
	rows, err := p.pool.Query(ctx, q.Rows, q.Args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list relationships: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var upOpen, downOpen bool
		r, err := scanRelationship(rows, &upOpen, &downOpen)
		if err != nil {
			return nil, fmt.Errorf("storage: scan relationship: %w", err)
		}
		r.UpstreamHidden, r.DownstreamHidden = !upOpen, !downOpen
		out.Relationships = append(out.Relationships, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	ptrs := make([]*Relationship, len(out.Relationships))
	for i := range out.Relationships {
		ptrs[i] = &out.Relationships[i]
	}
	if err := readUnheardPresence(ctx, p.pool, ptrs); err != nil {
		return nil, err
	}
	if err := p.fillConnections(ctx, p.pool, ptrs); err != nil {
		return nil, err
	}
	if err := fillRelationshipFindings(ctx, p.pool, ptrs, sc.ComponentRead, sc.SystemRead); err != nil {
		return nil, err
	}
	return out, nil
}

func validBy(by string) bool {
	for _, b := range relationship.Bys {
		if b == by {
			return true
		}
	}
	return false
}

// relationshipEndArc is an end's id in the column its kind has, the other
// column null.
func relationshipEndArc(kind, id string) (componentID, systemID any) {
	if kind == relationship.KindComponent {
		return id, nil
	}
	return nil, id
}

func relationshipEndTable(kind string) scopeTable {
	if kind == relationship.KindComponent {
		return componentTable
	}
	return systemTable
}

func relationshipEndForbidden(kind string) error {
	if kind == relationship.KindComponent {
		return ErrComponentForbidden
	}
	return ErrSystemForbidden
}

// relationshipEndNotFound is the not-found of an end's kind.
func relationshipEndNotFound(kind string) error {
	if kind == relationship.KindComponent {
		return ErrComponentNotFound
	}
	return ErrSystemNotFound
}
