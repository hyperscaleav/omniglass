package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Relationships (#3632, Epic #3624): how two things in the fleet are joined.
// Each type keeps its own table (<type>_relationship): observation, a
// component (a service such as a UCC platform) observing a system or another
// component on one record it reports; management (#3633), a component managing
// another on one record it lists or one of its ports; and power, connection,
// host and signal (#3634), what one component relies on another for
// (relationship_types.go). A relationship is made, listed, ended (its
// row stays, ended_at set, and its history with it) and, once ended, purged
// (the row and its history go, an audit row remains). Every write a person or
// token makes writes one audit row under resource "relationship"; a seed
// writes none.

// Relationship sentinels.
var (
	// ErrRelationshipNotFound is an id naming no relationship the caller may
	// see: none, or one with an end outside the caller's read (a
	// non-disclosing not-found, as the list counts it without naming it).
	ErrRelationshipNotFound = errors.New("storage: relationship not found")
	// ErrRelationshipTypeUnknown names a type the catalog does not hold.
	ErrRelationshipTypeUnknown = errors.New("storage: unknown relationship type")
	// ErrRelationshipEndKind is an end whose kind the type does not allow.
	ErrRelationshipEndKind = errors.New("storage: the relationship type does not allow this kind at this end")
	// ErrRelationshipItself is an observation whose two ends are one thing: a
	// service's value with no record already lands on the service.
	ErrRelationshipItself = errors.New("storage: a relationship does not point back at its own upstream")
	// ErrRelationshipInstance is an upstream instance that is not the record
	// the relationship names: an observation names its record by its value.
	ErrRelationshipInstance = errors.New("storage: an observation relationship's upstream instance is its record's value")
	// ErrRelationshipRecordTaken is a record that already has a live
	// observation relationship on this upstream: one subject per record.
	ErrRelationshipRecordTaken = errors.New("storage: this record already has a live observation relationship")
	// ErrRelationshipEnded is an end of a relationship already ended.
	ErrRelationshipEnded = errors.New("storage: the relationship has already ended")
	// ErrRelationshipNotEnded is a purge of a relationship still live: purge
	// removes only what is already ended.
	ErrRelationshipNotEnded = errors.New("storage: a relationship is purged only once it has ended")
	// ErrRelationshipManagesComponents is a management relationship to a
	// system: it passes commands on, and only a component takes one.
	ErrRelationshipManagesComponents = errors.New("storage: a management relationship reaches components only")
	// ErrRelationshipManagementInstance is a management relationship that
	// names neither a record (a key and a value, the value its instance) nor
	// a port (an upstream instance alone).
	ErrRelationshipManagementInstance = errors.New("storage: a management relationship is on a record, named by its key and value, or on a port, named by its upstream instance alone")
	// ErrRelationshipManaged is a record or port that already has a live
	// management relationship on this upstream: one subject per instance.
	ErrRelationshipManaged = errors.New("storage: this record or port already has a live management relationship")
	// ErrRelationshipCycle is a relationship whose upstream is already,
	// through others of its type, the downstream's downstream, or is the
	// downstream itself.
	ErrRelationshipCycle = errors.New("storage: the relationship would close a cycle of its type")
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
	// UpstreamRow and DownstreamRow are the words the ends' drivers count such
	// rows by (outlet, port, supply), empty when none does and on a record.
	UpstreamRow, DownstreamRow string
	// Key and Value name the upstream's record: the key a registered
	// property type, the value the service's own id for it. Empty for a
	// relationship on no record.
	Key, Value string
	// Carries is what a signal carries: media, audio or control. Empty for
	// the other types.
	Carries string
	// QuorumGroup names the relationships of one downstream that back each
	// other up, empty for one that stands alone.
	QuorumGroup string
	By          string
	CreatedAt   time.Time
	EndedAt     *time.Time
	// LastReportedAt is when the upstream last reported the record (an
	// observation's), nil until it has.
	LastReportedAt *time.Time
	// MissingSince is when an observation's record went missing (a complete
	// read of the service's list left it out, or it was not reported in time),
	// or when a complete read left out the outlet or port of another type. Nil
	// while it is not missing.
	MissingSince *time.Time
	// Presence is what the upstream says of the record or the row: live,
	// missing, ended, never_reported, or unknown while the upstream is not
	// heard (#3633). Empty for a live relationship on no instance.
	Presence string
	// UpstreamState is the last word the upstream reported for the row the
	// relationship is on, in its own words (up, down, on, off, disabled): the
	// link of a port, the state of an outlet or a PoE port. Empty when the
	// upstream has reported none, and on a record or no row. UpstreamOff is
	// whether that word says the row is off (a link down, an outlet off).
	UpstreamState string
	UpstreamOff   bool
}

// RelationshipList is relationships as the caller may see them: those whose
// both ends it can read, and a count of the rest it is owed (an end it
// cannot read, counted, never named).
type RelationshipList struct {
	Relationships []Relationship
	Hidden        int
	// HiddenDownstreams is how many of Hidden have a downstream the caller
	// cannot read. On a component's list, where the component is always
	// readable, that is the hidden ones it is the upstream of; it is the
	// downstream of the rest.
	HiddenDownstreams int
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
	// DownstreamInstance is the row of the downstream it lands on, such as a
	// supply or an input, for a type that names one.
	DownstreamInstance string
	Key, Value         string
	// Carries is what a signal carries, and QuorumGroup the group a
	// relationship joins, for the types that have them.
	Carries, QuorumGroup string
	// By is how it is made: hand for a person or a token, proposal for one an
	// operator accepted, seed for the lab seed. Only the first two are audited.
	By string
}

// RelationshipScopes are the caller's sets for a relationship read or write:
// each end resolves in its own kind's read, then its update.
type RelationshipScopes struct {
	ComponentRead, ComponentUpdate scope.Set
	SystemRead, SystemUpdate       scope.Set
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

// upstream is the caller's set for writing the type's upstream: what its
// upstream_permission asks for.
func (sc RelationshipScopes) upstream(t relationship.Type, kind string) scope.Set {
	if t.UpstreamPermission == relationship.PermissionRead {
		return sc.read(kind)
	}
	return sc.update(kind)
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
	Type               string     `json:"relationship_type"`
	UpstreamKind       string     `json:"upstream_kind"`
	Upstream           string     `json:"upstream"`
	UpstreamInstance   string     `json:"upstream_instance"`
	DownstreamKind     string     `json:"downstream_kind"`
	Downstream         string     `json:"downstream"`
	DownstreamInstance string     `json:"downstream_instance,omitempty"`
	Key                string     `json:"key,omitempty"`
	Value              string     `json:"value,omitempty"`
	Carries            string     `json:"carries,omitempty"`
	QuorumGroup        string     `json:"quorum_group,omitempty"`
	By                 string     `json:"by"`
	EndedAt            *time.Time `json:"ended_at,omitempty"`
}

func (r *Relationship) audit() relationshipAudit {
	return relationshipAudit{Type: r.Type, UpstreamKind: r.UpstreamKind, Upstream: r.UpstreamName, UpstreamInstance: r.UpstreamInstance,
		DownstreamKind: r.DownstreamKind, Downstream: r.DownstreamName, DownstreamInstance: textOf(r.DownstreamInstance),
		Key: r.Key, Value: r.Value, Carries: r.Carries, QuorumGroup: r.QuorumGroup, By: r.By, EndedAt: r.EndedAt}
}

// relationshipSQL is how one type's table reads as a Relationship: the read
// shape scanRelationship scans, over the table (alias r) joined to both ends
// and the record's key. The order columns carry names a union sorts by.
type relationshipSQL struct{ cols, from string }

// relationshipReads is every type's read, by type name.
// TestEveryRelationshipTypeHasItsRead holds it to the catalog.
var relationshipReads = map[string]relationshipSQL{
	relationship.TypePower:      componentRelationshipRead(relationship.TypePower, "''", "coalesce(r.quorum_group, '')"),
	relationship.TypeConnection: componentRelationshipRead(relationship.TypeConnection, "''", "coalesce(r.quorum_group, '')"),
	relationship.TypeHost:       componentRelationshipRead(relationship.TypeHost, "''", "''"),
	relationship.TypeSignal:     componentRelationshipRead(relationship.TypeSignal, "r.carries", "coalesce(r.quorum_group, '')"),
	relationship.TypeObservation: {
		cols: `r.id::text as rel_id, 'observation' as rel_type, 'component', r.upstream_component_id::text, uc.name as up_name, coalesce(uc.label, ''), r.upstream_instance as up_instance,
	case when r.downstream_system_id is not null then 'system' else 'component' end,
	coalesce(r.downstream_component_id, r.downstream_system_id)::text, coalesce(ds.name, dc.name) as down_name, coalesce(ds.label, dc.label, ''), r.downstream_instance,
	pt.name as key_name, r.value, r.by, r.created_at, r.ended_at, l.last_reported_at, l.missing_since,
	case when r.ended_at is not null then '` + presenceEnded + `' when l.last_reported_at is null then '` + presenceNeverReported + `'
		when l.missing_since is not null then '` + presenceMissing + `' else '` + presenceLive + `' end, '', ''`,
		from: ` from observation_relationship r
	join component uc on uc.id = r.upstream_component_id
	left join component dc on dc.id = r.downstream_component_id
	left join system ds on ds.id = r.downstream_system_id
	join property_type pt on pt.id = r.key_id
	left join observation_relationship_live l on l.relationship_id = r.id`,
	},
	relationship.TypeManagement: {
		cols: `r.id::text as rel_id, 'management' as rel_type, 'component', r.upstream_component_id::text, uc.name as up_name, coalesce(uc.label, ''), r.upstream_instance as up_instance,
	'component', r.downstream_component_id::text, dc.name as down_name, coalesce(dc.label, ''), r.downstream_instance,
	coalesce(pt.name, '') as key_name, coalesce(r.value, ''), r.by, r.created_at, r.ended_at, null::timestamptz, null::timestamptz,
	case when r.ended_at is not null then '` + presenceEnded + `' else '` + presenceUnknown + `' end, '', ''`,
		from: ` from management_relationship r
	join component uc on uc.id = r.upstream_component_id
	join component dc on dc.id = r.downstream_component_id
	left join property_type pt on pt.id = r.key_id`,
	},
}

// componentRelationshipRead is the read of a type that joins one component to
// another and is on no record: its presence is read beside it
// (readRelationshipRows). carries and quorum are the SQL of those two columns.
func componentRelationshipRead(name, carries, quorum string) relationshipSQL {
	return relationshipSQL{
		cols: `r.id::text as rel_id, '` + name + `' as rel_type, 'component', r.upstream_component_id::text, uc.name as up_name, coalesce(uc.label, ''), coalesce(r.upstream_instance, '') as up_instance,
	'component', r.downstream_component_id::text, dc.name as down_name, coalesce(dc.label, ''), r.downstream_instance,
	'' as key_name, '', r.by, r.created_at, r.ended_at, null::timestamptz, null::timestamptz,
	case when r.ended_at is not null then '` + presenceEnded + `' else '' end, ` + carries + `, ` + quorum,
		from: ` from ` + name + `_relationship r
	join component uc on uc.id = r.upstream_component_id
	join component dc on dc.id = r.downstream_component_id`,
	}
}

// readRelationshipState fills what the rows alone do not say of a list: the
// presence of each, and the word for the row it is on. Each reads the whole
// list at once, never one relationship at a time.
func readRelationshipState(ctx context.Context, q querier, rels []*Relationship) error {
	for _, read := range []func(context.Context, querier, []*Relationship) error{readManagedPresence, readRelationshipRows, readUnheardPresence, readRelationshipStates} {
		if err := read(ctx, q, rels); err != nil {
			return err
		}
	}
	return nil
}

// readManagedPresence fills the presence of each live management relationship:
// that of the record it is on, as the observation relationships on the same
// record and the upstream's table rows say (managedPresenceSQL says how). It
// reads them all in one statement, joined, and not one lookup for each
// relationship.
func readManagedPresence(ctx context.Context, q querier, rels []*Relationship) error {
	var at []int
	var up, key, inst []string
	for i, r := range rels {
		if r.Type == relationship.TypeManagement && r.EndedAt == nil {
			at = append(at, i)
			up, key, inst = append(up, r.UpstreamID), append(key, r.Key), append(inst, r.UpstreamInstance)
		}
	}
	if len(at) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `
		with m as (
			select m.n, m.up, t.id as key_id, m.inst
			from unnest($1::uuid[], $2::text[], $3::text[]) with ordinality as m(up, key, inst, n)
			left join property_type_in_effect() t on t.name = m.key and m.key <> ''
		), obs as (
			select m.n, case
				when bool_or(ro.ended_at is null and lo.last_reported_at is not null and lo.missing_since is null) then '`+presenceLive+`'
				when bool_or(ro.ended_at is null and lo.missing_since is not null) then '`+presenceMissing+`'
				when bool_or(ro.ended_at is null) then '`+presenceNeverReported+`'
				else '`+presenceEnded+`' end as presence
			from m join observation_relationship ro on ro.upstream_component_id = m.up and ro.key_id = m.key_id and ro.value = m.inst
			left join observation_relationship_live lo on lo.relationship_id = ro.id
			group by m.n
		), tab as (
			select m.n, case
				when bool_or(ti.ended_at is null and ti.missing_since is null) then '`+presenceLive+`'
				when bool_or(ti.ended_at is null) then '`+presenceMissing+`'
				else '`+presenceEnded+`' end as presence
			from m join endpoint eo on eo.component = m.up join table_instance ti on ti.endpoint_id = eo.id and ti.instance = m.inst
			group by m.n
		)
		select m.n, coalesce(obs.presence, tab.presence, '`+presenceUnknown+`')
		from m left join obs on obs.n = m.n left join tab on tab.n = m.n`, up, key, inst)
	if err != nil {
		return fmt.Errorf("storage: the presence of what is managed: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var presence string
		if err := rows.Scan(&n, &presence); err != nil {
			return fmt.Errorf("storage: the presence of what is managed: %w", err)
		}
		rels[at[n-1]].Presence = presence
	}
	return rows.Err()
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
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `select s.id::text from unnest($1::uuid[]) s(id) where `+serviceUnheardSQL("s.id"), ids)
	if err != nil {
		return fmt.Errorf("storage: which services are not heard: %w", err)
	}
	defer rows.Close()
	unheard := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("storage: which services are not heard: %w", err)
		}
		unheard[id] = true
	}
	if err := rows.Err(); err != nil {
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
	if err := readRelationshipState(ctx, q, []*Relationship{r}); err != nil {
		return nil, err
	}
	return r, nil
}

func scanRelationship(row pgx.Row, extra ...any) (*Relationship, error) {
	var r Relationship
	dest := append([]any{&r.ID, &r.Type, &r.UpstreamKind, &r.UpstreamID, &r.UpstreamName, &r.UpstreamLabel, &r.UpstreamInstance,
		&r.DownstreamKind, &r.DownstreamID, &r.DownstreamName, &r.DownstreamLabel, &r.DownstreamInstance,
		&r.Key, &r.Value, &r.By, &r.CreatedAt, &r.EndedAt, &r.LastReportedAt, &r.MissingSince, &r.Presence, &r.Carries, &r.QuorumGroup}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	return &r, nil
}

// ListRelationshipTypes reads the relationship type catalog, by name.
func (p *PG) ListRelationshipTypes(ctx context.Context) ([]relationship.Type, error) {
	rows, err := p.pool.Query(ctx, `select name, upstream_verb, downstream_verb, upstream_kinds, downstream_kinds,
		upstream_instances, upstream_instance_required, downstream_instances, per_upstream_instance, per_downstream, extra_columns,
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
			&t.UpstreamInstances, &t.UpstreamInstanceRequired, &t.DownstreamInstances, &t.PerUpstreamInstance, &t.PerDownstream, &t.ExtraColumns,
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
				freshness, behaviors, upstream_instance_required)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18::jsonb, $19)
			on conflict (name) do update set upstream_verb = excluded.upstream_verb, downstream_verb = excluded.downstream_verb,
				upstream_kinds = excluded.upstream_kinds, downstream_kinds = excluded.downstream_kinds,
				upstream_instances = excluded.upstream_instances, downstream_instances = excluded.downstream_instances,
				per_upstream_instance = excluded.per_upstream_instance, per_downstream = excluded.per_downstream,
				extra_columns = excluded.extra_columns, upstream_permission = excluded.upstream_permission,
				on_delete_upstream = excluded.on_delete_upstream, on_delete_downstream = excluded.on_delete_downstream,
				quorum_allowed = excluded.quorum_allowed, fills_slots = excluded.fills_slots, proposals = excluded.proposals,
				freshness = excluded.freshness, behaviors = excluded.behaviors,
				upstream_instance_required = excluded.upstream_instance_required`,
			t.Name, t.UpstreamVerb, t.DownstreamVerb, t.UpstreamKinds, t.DownstreamKinds,
			t.UpstreamInstances, t.DownstreamInstances, t.PerUpstreamInstance, t.PerDownstream, t.ExtraColumns,
			t.UpstreamPermission, t.OnDelete.Upstream, t.OnDelete.Downstream, t.QuorumAllowed, t.FillsSlots, t.Proposals,
			t.Freshness, string(behaviors), t.UpstreamInstanceRequired); err != nil {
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
// audit row when a person or a token makes it. The downstream resolves in its
// kind's read then update; the upstream in its kind's read, then in the type's
// upstream_permission. Each refusal from an end is wrapped in
// RelationshipEndError. What the type itself refuses is its catalog row's to
// say (RelationshipSpec.check) and its insert's.
func (p *PG) CreateRelationship(ctx context.Context, actorID string, spec RelationshipSpec, sc RelationshipScopes) (*Relationship, error) {
	t, ok := relationship.ByName(spec.Type)
	if !ok {
		return nil, ErrRelationshipTypeUnknown
	}
	if spec.UpstreamKind == "" {
		spec.UpstreamKind = relationship.KindComponent
	}
	if t.Name == relationship.TypeManagement && spec.DownstreamKind == relationship.KindSystem {
		return nil, ErrRelationshipManagesComponents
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
	if err := spec.check(t); err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create relationship: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	downID, err := resolveRelationshipEnd(ctx, tx, "downstream", spec.DownstreamKind, spec.Downstream, sc.read(spec.DownstreamKind), sc.update(spec.DownstreamKind))
	if err != nil {
		return nil, err
	}
	upID, err := resolveRelationshipEnd(ctx, tx, "upstream", spec.UpstreamKind, spec.Upstream, sc.read(spec.UpstreamKind), sc.upstream(t, spec.UpstreamKind))
	if err != nil {
		return nil, err
	}
	after, err := insertRelationship(ctx, tx, actorID, t, upID, downID, spec)
	if err != nil {
		return nil, err
	}
	if err := p.relationshipsMoving(ctx, tx, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create relationship: %w", err)
	}
	p.relationshipsMoved(ctx, after)
	return after, nil
}

// insertRelationship writes one relationship in tx, its ends resolved in the
// caller's scope and spec checked against the type, with its audit row when a
// person or a token makes it, and tells the outposts whose worklist carries
// it. A person's create and an accepted proposal both come through here, and
// both call relationshipsMoved once they commit.
func insertRelationship(ctx context.Context, tx pgx.Tx, actorID string, t relationship.Type, upID, downID string, spec RelationshipSpec) (*Relationship, error) {
	keyID := ""
	if spec.Key != "" {
		var err error
		if keyID, err = recordKeyID(ctx, tx, spec.Key); err != nil {
			return nil, err
		}
	}
	// Before the type's lock, so the locks go the way an accept's do. An
	// accept's own proposal is taken off the open ones by its decision.
	if spec.By != relationship.ByProposal {
		if err := withdrawRelationshipProposals(ctx, tx, upID, downID, keyID, spec); err != nil {
			return nil, err
		}
	}
	var id string
	var err error
	switch t.Name {
	case relationship.TypeObservation:
		id, err = insertObservation(ctx, tx, upID, downID, keyID, spec)
	case relationship.TypeManagement:
		id, err = insertManagement(ctx, tx, t, upID, downID, keyID, spec)
	default:
		id, err = insertComponentRelationship(ctx, tx, t, upID, downID, spec)
	}
	if err != nil {
		return nil, err
	}
	after, err := readRelationship(ctx, tx, t.Name, id)
	if err != nil {
		return nil, fmt.Errorf("storage: read new %s relationship: %w", t.Name, err)
	}
	if err := announceConnection(ctx, tx, t.Name, downID, upID); err != nil {
		return nil, err
	}
	if relationship.Audited(spec.By) {
		if err := writeAuditRes(ctx, tx, actorID, "create", "relationship", after.ID, nil, after.audit()); err != nil {
			return nil, err
		}
	}
	return after, nil
}

// nameRecord holds the upstream instance of a type on records. An observation
// is on a record, whose value is its instance. A management relationship is on
// a record the same way, or on a port: an instance with neither key nor value.
func (spec *RelationshipSpec) nameRecord() error {
	if spec.Type == relationship.TypeManagement && spec.Key == "" && spec.Value == "" {
		if spec.UpstreamInstance == "" {
			return ErrRelationshipManagementInstance
		}
		return validRecordValue(spec.UpstreamInstance)
	}
	if spec.Type == relationship.TypeManagement && (spec.Key == "" || spec.Value == "") {
		return ErrRelationshipManagementInstance
	}
	if err := validRecordValue(spec.Value); err != nil {
		return err
	}
	if spec.UpstreamInstance == "" {
		spec.UpstreamInstance = spec.Value
	}
	if spec.UpstreamInstance != spec.Value {
		if spec.Type == relationship.TypeManagement {
			return ErrRelationshipManagementInstance
		}
		return ErrRelationshipInstance
	}
	return nil
}

// insertObservation writes an observation relationship, its ends resolved. A
// service does not observe itself (ErrRelationshipItself), and a record a live
// observation relationship on this upstream already places is refused
// (ErrRelationshipRecordTaken). It lets go of the upstream's unmatched record,
// if it had one.
func insertObservation(ctx context.Context, tx pgx.Tx, upID, downID, keyID string, spec RelationshipSpec) (string, error) {
	if spec.UpstreamKind == spec.DownstreamKind && upID == downID {
		return "", ErrRelationshipItself
	}
	// The record's lock, so two writes racing on one record run one after the
	// other, and the second sees the first's row.
	if err := lockAdvisory(ctx, tx, recordLockKey(upID, keyID, spec.Value)); err != nil {
		return "", err
	}
	var taken bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from observation_relationship
			where upstream_component_id = $1 and key_id = $2 and value = $3 and ended_at is null)`,
		upID, keyID, spec.Value).Scan(&taken); err != nil {
		return "", fmt.Errorf("storage: read the record's relationship: %w", err)
	}
	if taken {
		return "", ErrRelationshipRecordTaken
	}
	componentID, systemID := relationshipEndArc(spec.DownstreamKind, downID)
	var id string
	if err := tx.QueryRow(ctx, `insert into observation_relationship
			(upstream_component_id, upstream_instance, downstream_component_id, downstream_system_id, key_id, value, by)
		values ($1, $2, $3, $4, $5, $6, $7) returning id`,
		upID, spec.UpstreamInstance, componentID, systemID, keyID, spec.Value, spec.By).Scan(&id); err != nil {
		// The lock and the check above make this unreachable today; a
		// unique violation still reads as the record being taken, a 409,
		// never a raw database error.
		if isUniqueViolation(err) {
			return "", ErrRelationshipRecordTaken
		}
		return "", fmt.Errorf("storage: insert observation relationship: %w", err)
	}
	// The record is placed now, so its unmatched record goes in the same
	// transaction.
	if _, err := tx.Exec(ctx, `delete from unmatched_record where observed_by_id = $1 and key_id = $2 and value = $3`,
		upID, keyID, spec.Value); err != nil {
		return "", fmt.Errorf("storage: let go of the unmatched record: %w", err)
	}
	return id, nil
}

// insertManagement writes a management relationship, its ends resolved and the
// type's lock taken before the loop check. It routes no values, so the record may
// also be observed.
func insertManagement(ctx context.Context, tx pgx.Tx, t relationship.Type, upID, downID, keyID string, spec RelationshipSpec) (string, error) {
	if upID == downID {
		return "", ErrRelationshipCycle
	}
	if err := lockRelationshipType(ctx, tx, t.Name); err != nil {
		return "", err
	}
	loop, err := closesRelationshipLoop(ctx, tx, t, upID, downID)
	if err != nil {
		return "", err
	}
	if loop {
		return "", ErrRelationshipCycle
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into management_relationship
			(upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
		values ($1, $2, $3, nullif($4, '')::uuid, nullif($5, ''), $6) returning id`,
		upID, spec.UpstreamInstance, downID, keyID, spec.Value, spec.By).Scan(&id); err != nil {
		if isUniqueViolation(err) {
			return "", ErrRelationshipManaged
		}
		return "", fmt.Errorf("storage: insert management relationship: %w", err)
	}
	return id, nil
}

// EndRelationship ends a live relationship: ended_at is set and the row
// stays, so it reads in relationship history as true until now. Both ends
// must be inside the caller's read (a non-disclosing not-found otherwise),
// the downstream inside its update, and the upstream inside the type's
// upstream_permission. A person's or a token's end writes one audit row.
func (p *PG) EndRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin end relationship: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before, err := lockRelationshipForWrite(ctx, tx, id, sc)
	if err != nil {
		return err
	}
	if before.EndedAt != nil {
		return ErrRelationshipEnded
	}
	ended, err := endRelationship(ctx, tx, actorID, before)
	if err != nil {
		return err
	}
	if err := p.relationshipsMoving(ctx, tx, ended); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit end relationship: %w", err)
	}
	p.relationshipsMoved(ctx, ended)
	return nil
}

// endRelationship ends a live relationship in tx, its row locked, with the
// audit row of the person who ended it, and tells the outposts whose worklist
// carried it. Its caller calls relationshipsMoving before it commits, and
// relationshipsMoved once it has.
func endRelationship(ctx context.Context, tx pgx.Tx, actorID string, before *Relationship) (*Relationship, error) {
	if _, err := tx.Exec(ctx, `update `+relationshipTable(before.Type)+` set ended_at = greatest(now(), created_at) where id = $1`, before.ID); err != nil {
		return nil, fmt.Errorf("storage: end relationship: %w", err)
	}
	after, err := readRelationship(ctx, tx, before.Type, before.ID)
	if err != nil {
		return nil, fmt.Errorf("storage: read ended relationship: %w", err)
	}
	if err := announceConnection(ctx, tx, after.Type, after.DownstreamID, after.UpstreamID); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "relationship", before.ID, before.audit(), after.audit()); err != nil {
		return nil, err
	}
	return after, nil
}

// PurgeRelationship removes an ended relationship and every history row of
// it, in one transaction with an audit row naming who purged it: a
// relationship that was never true goes with its history. It deletes the row
// first, then the history, so the history row the delete's own trigger writes
// goes too. A live relationship is refused (ErrRelationshipNotEnded): end it
// first, as purge removes only what is already deleted elsewhere. One that a
// command not yet settled was sent through is refused, naming each command
// (RelationshipInUseError). The checks are EndRelationship's.
func (p *PG) PurgeRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin purge relationship: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before, err := lockRelationshipForWrite(ctx, tx, id, sc)
	if err != nil {
		return err
	}
	if before.EndedAt == nil {
		return ErrRelationshipNotEnded
	}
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

// lockRelationshipForWrite reads and locks one relationship by id for a
// write, and holds the caller to it: both ends inside read (else not found),
// the downstream inside update and the upstream inside the type's
// upstream_permission (else the refusing end's forbidden, wrapped).
func lockRelationshipForWrite(ctx context.Context, tx pgx.Tx, id string, sc RelationshipScopes) (*Relationship, error) {
	if !isUUID(id) {
		return nil, ErrRelationshipNotFound
	}
	var r *Relationship
	for _, name := range relationship.Names() {
		tag, err := tx.Exec(ctx, `select 1 from `+relationshipTable(name)+` where id = $1 for update`, id)
		if err != nil {
			return nil, fmt.Errorf("storage: lock relationship: %w", err)
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		if r, err = readRelationship(ctx, tx, name, id); err != nil {
			return nil, fmt.Errorf("storage: read relationship: %w", err)
		}
		break
	}
	if r == nil {
		return nil, ErrRelationshipNotFound
	}
	ends := relationshipEnds{r.UpstreamKind, r.UpstreamID, r.DownstreamKind, r.DownstreamID}
	if err := ends.checkWrite(ctx, tx, r.Type, sc, ErrRelationshipNotFound); err != nil {
		return nil, err
	}
	return r, nil
}

// relationshipEnds is the two ends of a relationship, or of a proposed one.
type relationshipEnds struct{ upKind, upID, downKind, downID string }

// checkWrite holds a caller to both ends of a relationship already resolved:
// each inside its kind's read, else notFound (which end is not said), then the
// downstream inside update and the upstream inside the type's
// upstream_permission, else the refusing end's forbidden, wrapped.
func (e relationshipEnds) checkWrite(ctx context.Context, tx pgx.Tx, relType string, sc RelationshipScopes, notFound error) error {
	t, _ := relationship.ByName(relType)
	for _, end := range []struct{ kind, id string }{{e.downKind, e.downID}, {e.upKind, e.upID}} {
		ok, err := inScopeTree(ctx, tx, relationshipEndTable(end.kind), end.id, sc.read(end.kind))
		if err != nil {
			return err
		}
		if !ok {
			return notFound
		}
	}
	for _, end := range []struct {
		name, kind, id string
		set            scope.Set
	}{{"downstream", e.downKind, e.downID, sc.update(e.downKind)}, {"upstream", e.upKind, e.upID, sc.upstream(t, e.upKind)}} {
		ok, err := inScopeTree(ctx, tx, relationshipEndTable(end.kind), end.id, end.set)
		if err != nil {
			return err
		}
		if !ok {
			return &RelationshipEndError{End: end.name, Kind: end.kind, Err: relationshipEndForbidden(end.kind)}
		}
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

// ListRelationships is the fleet list: every live relationship whose
// downstream the caller can read, narrowed by the filter. A row whose
// upstream the caller cannot read is counted in Hidden, not named.
func (p *PG) ListRelationships(ctx context.Context, f RelationshipFilter, sc RelationshipScopes) (*RelationshipList, error) {
	if !knownRelationshipType(f.Type) {
		return nil, ErrRelationshipTypeUnknown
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
	return p.runRelationshipList(ctx, q)
}

// ListSystemRelationships is one system's relationships: the system resolves
// in system read (a non-disclosing not-found outside it), and each live
// relationship it is an end of is named when the caller can read its other
// end, else counted in Hidden.
func (p *PG) ListSystemRelationships(ctx context.Context, system string, sc RelationshipScopes) (*RelationshipList, error) {
	s, err := scopedByNameInScope(ctx, p.pool, systemConfig, system, "system", sc.SystemRead)
	if err != nil {
		return nil, err
	}
	return p.runRelationshipList(ctx, systemRelationshipsQuery(s.ID, sc))
}

// ListComponentRelationships is one component's relationships, at either end,
// of relType when it is named: the component resolves in component read (a
// non-disclosing not-found outside it), and each live relationship is named
// when the caller can read its other end, else counted in Hidden.
func (p *PG) ListComponentRelationships(ctx context.Context, component, relType string, sc RelationshipScopes) (*RelationshipList, error) {
	if !knownRelationshipType(relType) {
		return nil, ErrRelationshipTypeUnknown
	}
	c, err := scopedByNameInScope(ctx, p.pool, componentConfig, component, "component", sc.ComponentRead)
	if err != nil {
		return nil, err
	}
	q, ok := componentRelationshipsQuery(c.ID, relType, sc)
	if !ok {
		return &RelationshipList{Relationships: []Relationship{}}, nil
	}
	return p.runRelationshipList(ctx, q)
}

// knownRelationshipType is whether a list may be narrowed to a type: one the
// catalog holds, or none.
func knownRelationshipType(name string) bool {
	if name == "" {
		return true
	}
	_, ok := relationship.ByName(name)
	return ok
}

// relationshipListQuery is a relationship list's two statements over the
// types' own tables: Rows names the live rows whose both ends the caller can
// read, and Hidden counts the rest the list selects, then how many of those
// have a downstream the caller cannot read. Both carry the caller's read scope in their WHERE, so the database never returns a row or a name
// outside it. Args binds both.
type relationshipListQuery struct {
	Rows, Hidden string
	Args         []any
}

// relationshipEndIs narrows a list to the rows one end of which is an id.
type relationshipEndIs struct{ end, kind, id string }

// fleetRelationshipsQuery is the fleet list's statements: every live
// relationship (of relType, when named) whose downstream the caller can read,
// narrowed to the ends given by id (each of the kind named beside it). false
// when no type can hold such a row.
func fleetRelationshipsQuery(relType, upstreamKind, upstreamID, downstreamKind, downstreamID string, sc RelationshipScopes) (relationshipListQuery, bool) {
	var ends []relationshipEndIs
	for _, e := range []relationshipEndIs{{"upstream", upstreamKind, upstreamID}, {"downstream", downstreamKind, downstreamID}} {
		if e.id != "" {
			ends = append(ends, e)
		}
	}
	return relationshipsQuery(relType, [][]relationshipEndIs{ends}, true, sc)
}

// systemRelationshipsQuery is one system's list statements. No type built has
// a system as its upstream, so the system is the downstream, read by the
// table's own column so the downstream index serves it.
func systemRelationshipsQuery(systemID string, sc RelationshipScopes) relationshipListQuery {
	q, _ := relationshipsQuery("", [][]relationshipEndIs{{{"downstream", relationship.KindSystem, systemID}}}, false, sc)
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
	}, false, sc)
}

// relationshipsQuery renders a list's statements as one arm for each type that
// can hold the rows asked for (relType alone when it is named) and each set of
// ends in either: a row is listed when every end of one set is the id given.
// With anchorDownstream, a row whose downstream the caller cannot read is left
// out of both statements; a row whose other end it cannot read is counted,
// never named. false when no type has an arm.
func relationshipsQuery(relType string, either [][]relationshipEndIs, anchorDownstream bool, sc RelationshipScopes) (relationshipListQuery, bool) {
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
			fits := relType == "" || t.Name == relType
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
	readable := func(end string, kinds []string) string {
		var or []string
		for _, k := range kinds {
			col, f := "r."+relationship.EndColumn(end, k), cf
			if k == relationship.KindSystem {
				f = sf
			}
			or = append(or, "("+col+" is not null and "+f.Pred(col)+")")
		}
		return "(" + strings.Join(or, " or ") + ")"
	}
	var rows, hidden []string
	for _, a := range arms {
		where := "r.ended_at is null"
		for _, e := range a.ends {
			where += fmt.Sprintf(" and r.%s = $%d::uuid", relationship.EndColumn(e.end, e.kind), param[e.id])
		}
		up, down := readable("upstream", a.t.UpstreamKinds), readable("downstream", a.t.DownstreamKinds)
		if anchorDownstream {
			where += " and " + down
		}
		visible := "(" + up + " and " + down + ")"
		rd := relationshipReads[a.t.Name]
		rows = append(rows, "select "+rd.cols+rd.from+" where "+where+" and "+visible)
		hidden = append(hidden, "select count(*) as n, count(*) filter (where not "+down+") as downs from "+a.t.Table()+" r where "+where+" and not "+visible)
	}
	with := joinReadFilters(cf, sf)
	return relationshipListQuery{
		Rows: with + `
		` + strings.Join(rows, `
		union all `) + `
		order by down_name, up_name, key_name, up_instance, rel_type, rel_id`,
		Hidden: with + `
		select coalesce(sum(h.n), 0)::bigint, coalesce(sum(h.downs), 0)::bigint from (` + strings.Join(hidden, `
		union all `) + `) h`,
		Args: args,
	}, true
}

// relationshipTable is a built type's own table.
func relationshipTable(relType string) string {
	t, _ := relationship.ByName(relType)
	return t.Table()
}

// runRelationshipList runs a list's two statements in one round trip.
func (p *PG) runRelationshipList(ctx context.Context, q relationshipListQuery) (*RelationshipList, error) {
	b := &pgx.Batch{}
	b.Queue(q.Hidden, q.Args...)
	b.Queue(q.Rows, q.Args...)
	br := p.pool.SendBatch(ctx, b)
	defer func() { _ = br.Close() }()
	out := &RelationshipList{Relationships: []Relationship{}}
	if err := br.QueryRow().Scan(&out.Hidden, &out.HiddenDownstreams); err != nil {
		return nil, fmt.Errorf("storage: count hidden relationships: %w", err)
	}
	rows, err := br.Query()
	if err != nil {
		return nil, fmt.Errorf("storage: list relationships: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRelationship(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan relationship: %w", err)
		}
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
	if err := readRelationshipState(ctx, p.pool, ptrs); err != nil {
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
