package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Relationships (#3632, Epic #3624): how two things in the fleet are joined.
// Each type keeps its own table (<type>_relationship): manages, a component
// (a UCC platform, a control processor) managing a system or another
// component on one record it reports, and schedules (#3633), a booking service
// scheduling a system on one record it reports. A relationship is made, listed, ended (its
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
	// ErrMembershipListNeedsEnd is a fleet list of memberships that names no
	// end: every component is a member of some system, so it would be one
	// unpaged answer with a row per component (#3755).
	ErrMembershipListNeedsEnd = errors.New("storage: a list of memberships must name an end")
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
	By         string
	CreatedAt  time.Time
	EndedAt    *time.Time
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

// RelationshipList is relationships as the caller may see them: those whose
// both ends it can read. A relationship with an end it cannot read is left
// out, and not counted (ADR-3624 decision 9).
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
	// By is how it is made: hand for a person or a token, seed for the lab
	// seed. Only a person's or a token's write is audited.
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
	Type             string     `json:"relationship_type"`
	UpstreamKind     string     `json:"upstream_kind"`
	Upstream         string     `json:"upstream"`
	UpstreamInstance string     `json:"upstream_instance"`
	DownstreamKind   string     `json:"downstream_kind"`
	Downstream       string     `json:"downstream"`
	Key              string     `json:"key,omitempty"`
	Value            string     `json:"value,omitempty"`
	By               string     `json:"by"`
	EndedAt          *time.Time `json:"ended_at,omitempty"`
}

func (r *Relationship) audit() relationshipAudit {
	return relationshipAudit{Type: r.Type, UpstreamKind: r.UpstreamKind, Upstream: r.UpstreamName, UpstreamInstance: r.UpstreamInstance,
		DownstreamKind: r.DownstreamKind, Downstream: r.DownstreamName, Key: r.Key, Value: r.Value, By: r.By, EndedAt: r.EndedAt}
}

// relationshipSQL is how one type's table reads as a Relationship: the read
// shape scanRelationship scans, over the table (alias r) joined to both ends
// and the record's key. The order columns carry names a union sorts by.
type relationshipSQL struct{ cols, from string }

// relationshipReads is every built type's read, by type name.
// TestEveryRelationshipTypeHasItsRead holds it to the catalog.
var relationshipReads = map[string]relationshipSQL{
	relationship.TypeManages: {
		cols: `r.id::text as rel_id, 'manages' as rel_type, 'component', r.upstream_component_id::text, uc.name as up_name, coalesce(uc.label, ''), r.upstream_instance as up_instance,
	case when r.downstream_system_id is not null then 'system' else 'component' end,
	coalesce(r.downstream_component_id, r.downstream_system_id)::text, coalesce(ds.name, dc.name) as down_name, coalesce(ds.label, dc.label, ''), r.downstream_instance,
	pt.name as key_name, r.value, r.by, r.created_at, r.ended_at, l.last_reported_at, l.missing_since,
	case when r.ended_at is not null then '` + presenceEnded + `' when l.last_reported_at is null then '` + presenceNeverReported + `'
		when l.missing_since is not null then '` + presenceMissing + `' else '` + presenceLive + `' end`,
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
	case when r.ended_at is not null then '` + presenceEnded + `' else '` + presenceUnknown + `' end`,
		from: ` from membership_relationship r
	left join component uc on uc.id = r.upstream_component_id
	left join system us on us.id = r.upstream_system_id
	join system ds on ds.id = r.downstream_system_id`,
	},
	relationship.TypeSchedules: {
		cols: `r.id::text as rel_id, 'schedules' as rel_type, 'component', r.upstream_component_id::text, uc.name as up_name, coalesce(uc.label, ''), r.upstream_instance as up_instance,
	'system', r.downstream_system_id::text, ds.name as down_name, coalesce(ds.label, ''), r.downstream_instance,
	pt.name as key_name, r.value, r.by, r.created_at, r.ended_at, null::timestamptz, null::timestamptz,
	case when r.ended_at is not null then '` + presenceEnded + `' else '` + presenceUnknown + `' end`,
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
	if err := readUnheardPresence(ctx, q, []*Relationship{r}); err != nil {
		return nil, err
	}
	return r, nil
}

func scanRelationship(row pgx.Row, extra ...any) (*Relationship, error) {
	var r Relationship
	dest := append([]any{&r.ID, &r.Type, &r.UpstreamKind, &r.UpstreamID, &r.UpstreamName, &r.UpstreamLabel, &r.UpstreamInstance,
		&r.DownstreamKind, &r.DownstreamID, &r.DownstreamName, &r.DownstreamLabel, &r.DownstreamInstance,
		&r.Key, &r.Value, &r.By, &r.CreatedAt, &r.EndedAt, &r.LastReportedAt, &r.MissingSince, &r.Presence}, extra...)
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
// audit row when a person or a token makes it. The downstream resolves in its
// kind's read then update; the upstream in component read, then the type's
// upstream_permission (update for both types built). Each refusal from an end
// is wrapped in RelationshipEndError. What else a type asks of its instance,
// and what it refuses, is insertRecordRelationship's.
func (p *PG) CreateRelationship(ctx context.Context, actorID string, spec RelationshipSpec, sc RelationshipScopes) (*Relationship, error) {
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
	if err := spec.nameInstance(); err != nil {
		return nil, err
	}
	return retryDeadlock(ctx, func() (*Relationship, error) { return p.createRelationshipOnce(ctx, actorID, t, spec, sc) })
}

func (p *PG) createRelationshipOnce(ctx context.Context, actorID string, t relationship.Type, spec RelationshipSpec, sc RelationshipScopes) (*Relationship, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create relationship: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	downID, err := resolveRelationshipEnd(ctx, tx, "downstream", spec.DownstreamKind, spec.Downstream, sc.read(spec.DownstreamKind), sc.update(spec.DownstreamKind))
	if err != nil {
		return nil, err
	}
	upAction := sc.update(spec.UpstreamKind)
	if t.UpstreamPermission == relationship.PermissionRead {
		upAction = sc.read(spec.UpstreamKind)
	}
	upID, err := resolveRelationshipEnd(ctx, tx, "upstream", spec.UpstreamKind, spec.Upstream, sc.read(spec.UpstreamKind), upAction)
	if err != nil {
		return nil, err
	}
	if err := lockServiceRows(ctx, tx, upID); err != nil {
		return nil, err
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
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create relationship: %w", err)
	}
	return after, nil
}

// nameInstance holds a new relationship's upstream instance to its type:
// both types built are on a record, named by its key and its value, and the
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
// unmatched record, if it had one.
func insertRecordRelationship(ctx context.Context, tx pgx.Tx, t relationship.Type, upID, downID string, spec RelationshipSpec) (string, error) {
	if spec.UpstreamKind == spec.DownstreamKind && upID == downID {
		return "", ErrRelationshipItself
	}
	keyID, err := recordKeyID(ctx, tx, spec.Key)
	if err != nil {
		return "", err
	}
	// The record's lock, so two writes racing on one record run one after the
	// other, and the second sees the first's row.
	if err := lockAdvisory(ctx, tx, recordLockKey(upID, keyID, spec.Value)); err != nil {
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
	var id string
	if err := tx.QueryRow(ctx, `insert into `+t.Table()+`
			(upstream_component_id, upstream_instance, `+relationship.EndColumn("downstream", spec.DownstreamKind)+`, key_id, value, by)
		values ($1, $2, $3, $4, $5, $6) returning id`,
		upID, spec.UpstreamInstance, downID, keyID, spec.Value, spec.By).Scan(&id); err != nil {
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
	// It is linked now, so the values kept for the unmatched list go, as they
	// do when the match links it. The record's history stays on the service,
	// read through the link (#3820).
	if _, err := tx.Exec(ctx, `delete from service_record_field where service_id = $1 and key_id = $2 and value = $3 and not compared`,
		upID, keyID, spec.Value); err != nil {
		return "", fmt.Errorf("storage: let go of the values kept to read: %w", err)
	}
	// The component's rules evaluate the record's current value.
	if err := wakeLinkedComponents(ctx, tx, []string{id}); err != nil {
		return "", err
	}
	return id, nil
}

// EndRelationship ends a live relationship: ended_at is set and the row
// stays, so it reads in relationship history as true until now. Both ends
// must be inside the caller's read (a non-disclosing not-found otherwise),
// the downstream inside its update, and the upstream inside the type's
// upstream_permission. A person's or a token's end writes one audit row.
func (p *PG) EndRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) error {
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.endRelationshipOnce(ctx, actorID, id, sc)
	})
	return err
}

func (p *PG) endRelationshipOnce(ctx context.Context, actorID, id string, sc RelationshipScopes) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin end relationship: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockRuleKeys(ctx, tx, true); err != nil {
		return err
	}
	if err := lockLinkEnds(ctx, tx, id); err != nil {
		return err
	}
	before, err := lockRelationshipForWrite(ctx, tx, id, "no key update", sc)
	if err != nil {
		return err
	}
	if err := p.endLockedRelationship(ctx, tx, actorID, before); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit end relationship: %w", err)
	}
	return nil
}

// lockLinkEnds takes, in tx, the rows of the components at either end of a
// relationship (by id) FOR KEY SHARE, by id, before the relationship's own row
// (Locking, #3820): what an end and a purge write names them. An id that names
// no relationship locks nothing.
func lockLinkEnds(ctx context.Context, tx pgx.Tx, id string) error {
	if !isUUID(id) {
		return nil
	}
	for _, name := range relationship.Names() {
		t, _ := relationship.ByName(name)
		var ends []string
		for _, end := range []string{"upstream", "downstream"} {
			if t.AllowsEnd(end, relationship.KindComponent) {
				ends = append(ends, `select `+relationship.EndColumn(end, relationship.KindComponent)+` from `+t.Table()+` where id = $1`)
			}
		}
		if len(ends) == 0 {
			continue
		}
		if _, err := tx.Exec(ctx, `select 1 from component where id in (`+strings.Join(ends, " union all ")+`) order by id for key share`, id); err != nil {
			return fmt.Errorf("storage: lock the relationship's ends: %w", err)
		}
	}
	return nil
}

// endLockedRelationship ends a relationship lockRelationshipForWrite holds,
// as a person does: the row stays as history, a manages one is remembered so
// the match never makes it again, and one audit row says who ended it.
func (p *PG) endLockedRelationship(ctx context.Context, tx pgx.Tx, actorID string, before *Relationship) error {
	if before.EndedAt != nil {
		return ErrRelationshipEnded
	}
	_, err := p.endRecordLinks(ctx, tx, actorID, []*Relationship{before}, 0)
	return err
}

// endRecordLinks ends, in tx, the live relationships rels, whose rows the
// caller holds, and settles what each one's record held on its component
// (#3820). Every way a live link goes comes through here: a person's end, and
// the delete of the service that kept the record. It takes the first of rels
// whose series fit in limit (0 for no limit) and says how many it took. The
// caller holds the rules' keys, the services' rows and the relationships'
// (Locking); this takes the rest.
//
// The steps, in order:
//
//  1. Lock what the records' values hold, then read it (lockLinkedHolds).
//  2. Pay what the sweep owes the components from them, while they still
//     describe them.
//  3. End the relationships: each row stays, as history, with ended_at set, a
//     manages one is remembered so the match never makes it again, and each
//     writes one audit row naming who ended it (endLinkRows).
//  4. Evaluate each series a record held again without it, so an alarm that
//     stood on a record's value alone ends with the link.
//  5. Wake the systems of the components they linked. The components' calc
//     rules were marked in step 1, where the order has them.
//
// The health locks wait for the end, after every mark, as the sweep's batch
// takes them (#3489).
func (p *PG) endRecordLinks(ctx context.Context, tx pgx.Tx, actorID string, rels []*Relationship, limit int) (int, error) {
	holds, taken, err := p.lockLinkedHolds(ctx, tx, rels, limit)
	if err != nil {
		return 0, err
	}
	rels = rels[:taken]
	hctx, deferred := deferHealth(ctx)
	jctx, tb := withTransitions(hctx)
	now := time.Now().UTC()
	for _, r := range rels {
		if err := p.sweepLinkedDueStreaks(jctx, tx, holds[r.ID], now); err != nil {
			return 0, err
		}
	}
	// What the sweep owed is written now, so the judging below sees it.
	if err := p.flushComponentTransitions(hctx, tx, tb); err != nil {
		return 0, err
	}
	if err := endLinkRows(ctx, tx, actorID, rels); err != nil {
		return 0, err
	}
	for _, r := range rels {
		if err := p.endLinkedHold(hctx, tx, actorID, r, holds[r.ID]); err != nil {
			return 0, err
		}
	}
	if err := wakeLinkedSystems(ctx, tx, linkedComponents(rels)); err != nil {
		return 0, err
	}
	return taken, deferred.flush(ctx, p, tx)
}

// linkedComponents is the components the relationships rels link a record to,
// once each, in id order. Pure.
func linkedComponents(rels []*Relationship) []string {
	var comps []string
	for _, r := range rels {
		if r.DownstreamKind == relationship.KindComponent {
			comps = append(comps, r.DownstreamID)
		}
	}
	slices.Sort(comps)
	return slices.Compact(comps)
}

// endLinkRows sets, in tx, ended_at on the live relationships rels, remembers
// the manages ones (keepEnded) and audits each, one statement a type for
// each, however many there are.
func endLinkRows(ctx context.Context, tx pgx.Tx, actorID string, rels []*Relationship) error {
	byType := map[string][]string{}
	at := map[string]int{}
	ids, olds, news := make([]string, len(rels)), make([]any, len(rels)), make([]any, len(rels))
	for i, r := range rels {
		byType[r.Type] = append(byType[r.Type], r.ID)
		ids[i], olds[i], at[r.ID] = r.ID, r.audit(), i
	}
	for _, t := range slices.Sorted(maps.Keys(byType)) {
		rows, err := tx.Query(ctx, `update `+relationshipTable(t)+` set ended_at = greatest(now(), created_at) where id = any($1::uuid[])
			returning id::text, ended_at`, byType[t])
		if err != nil {
			return fmt.Errorf("storage: end relationships: %w", err)
		}
		var id string
		var ended time.Time
		if _, err := pgx.ForEachRow(rows, []any{&id, &ended}, func() error {
			image := rels[at[id]].audit()
			when := ended
			image.EndedAt = &when
			news[at[id]] = image
			return nil
		}); err != nil {
			return fmt.Errorf("storage: end relationships: %w", err)
		}
		if t == relationship.TypeManages {
			if err := keepEnded(ctx, tx, byType[t]); err != nil {
				return err
			}
		}
	}
	return writeAuditEach(ctx, tx, actorID, "end", "relationship", ids, olds, news)
}

// errDeleteInParts is what a delete's beforeDelete returns when it did only
// part of its work, a part that must be kept: scopedDelete commits that part
// and returns this, and the caller runs the delete again for the rest. A
// service's links end before its row goes, each part its own transaction
// (endServiceLinks).
var errDeleteInParts = errors.New("storage: the delete goes on in another transaction")

// endServiceLinks ends, in tx, live relationships the component service is the
// upstream of, before its delete takes them (#3820). The delete would cascade
// them away, and nothing would then settle what their records held on the
// components they link. It reports whether there were any: true means the
// caller keeps this transaction and runs again, false that none is left.
//
// They are ended, as a person ends one, and not deleted: the delete can stop
// before the service's row goes (the server stops, the caller goes away, an
// endpoint is added in between), and the service then still stands with its
// history, on its own page and on the components', until the delete is run
// again. The last run's cascade takes the ended rows with the service.
//
// One transaction locks at most linkSeriesLimit series, so a service whose
// records reach more ends them in parts. It never holds the service's row
// against another's insert (Locking).
func (p *PG) endServiceLinks(ctx context.Context, tx pgx.Tx, actorID, service string) (bool, error) {
	if live, err := hasLiveServiceLinks(ctx, tx, service); err != nil || !live {
		return false, err
	}
	if err := lockRuleKeys(ctx, tx, true); err != nil {
		return false, err
	}
	limit := p.linkSeriesLimit()
	if err := lockServiceLinkEnds(ctx, tx, service, limit); err != nil {
		return false, err
	}
	rels, err := liveServiceLinks(ctx, tx, service, limit)
	if err != nil {
		return false, err
	}
	if len(rels) > 0 {
		if _, err := p.endRecordLinks(ctx, tx, actorID, rels, limit); err != nil {
			return false, err
		}
	}
	return true, nil
}

// lockServiceLinkEnds is lockLinkEnds for the next limit live links of the
// component service, the ones endServiceLinks goes on to hold: the service's
// row and those of the components they link, in one statement.
func lockServiceLinkEnds(ctx context.Context, tx pgx.Tx, service string, limit int) error {
	if _, err := tx.Exec(ctx, `select 1 from component where id = $1::uuid or id in (
			select r.downstream_component_id from manages_relationship r
			where r.upstream_component_id = $1::uuid and r.ended_at is null order by r.id limit $2)
		order by id for key share`, service, limit); err != nil {
		return fmt.Errorf("storage: lock the ends of the service's links: %w", err)
	}
	return nil
}

// hasLiveServiceLinks is whether the component service is the upstream of any
// live relationship.
func hasLiveServiceLinks(ctx context.Context, q txQuerier, service string) (bool, error) {
	var live bool
	if err := q.QueryRow(ctx, `select exists (select 1 from manages_relationship where upstream_component_id = $1::uuid and ended_at is null)
		or exists (select 1 from schedules_relationship where upstream_component_id = $1::uuid and ended_at is null)`, service).Scan(&live); err != nil {
		return false, fmt.Errorf("storage: whether %s has live relationships: %w", service, err)
	}
	return live, nil
}

// liveServiceLinks reads, in tx, up to limit live relationships the
// component service is the upstream of, manages before schedules and each in
// id order, with their rows locked FOR NO KEY UPDATE (Locking): one statement a type.
func liveServiceLinks(ctx context.Context, tx pgx.Tx, service string, limit int) ([]*Relationship, error) {
	var rels []*Relationship
	for _, t := range []string{relationship.TypeManages, relationship.TypeSchedules} {
		if len(rels) >= limit {
			break
		}
		rows, err := tx.Query(ctx, liveServiceLinksSQL(t), service, limit-len(rels))
		if err != nil {
			return nil, fmt.Errorf("storage: the service's live relationships: %w", err)
		}
		got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Relationship, error) { return scanRelationship(row) })
		if err != nil {
			return nil, fmt.Errorf("storage: the service's live relationships: %w", err)
		}
		rels = append(rels, got...)
	}
	return rels, nil
}

// liveServiceLinksSQL reads up to $2 live relationships of type t the
// component service $1 is the upstream of, in id order, their rows locked.
// Each part of a delete reads it again, so it searches the live rows by the
// service and id (the *_relationship_live_upstream_idx partial indexes) and
// stops after the rows it takes.
func liveServiceLinksSQL(t string) string {
	rd := relationshipReads[t]
	return `select ` + rd.cols + rd.from + `
		where r.upstream_component_id = $1 and r.ended_at is null order by r.id limit $2 for no key update of r`
}

// keepEnded remembers the manages relationships ids a person ended, whoever
// made them, so the driver's match never makes them again, even once an ended
// row is purged (#3760). A match makes no other type, so a schedules
// relationship has nothing to remember.
func keepEnded(ctx context.Context, tx pgx.Tx, ids []string) error {
	if _, err := tx.Exec(ctx, `insert into match_ended (service_id, key_id, value, component_id, system_id)
		select upstream_component_id, key_id, value, downstream_component_id, downstream_system_id from manages_relationship
		where id = any($1::uuid[]) order by id
		on conflict do nothing`, ids); err != nil {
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
// (RelationshipInUseError). The checks are EndRelationship's.
func (p *PG) PurgeRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) error {
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.purgeRelationshipOnce(ctx, actorID, id, sc)
	})
	return err
}

func (p *PG) purgeRelationshipOnce(ctx context.Context, actorID, id string, sc RelationshipScopes) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin purge relationship: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// A purge writes a row naming the service (kept_record), so it takes the
	// service's row before the relationship's, as an end does.
	if err := lockLinkEnds(ctx, tx, id); err != nil {
		return err
	}
	before, err := lockRelationshipForWrite(ctx, tx, id, "update", sc)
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
	// The relationship may be the only thing that marks its record a record
	// (#3820). Its note says so for good, that it was once linked too, so it is
	// there before the row goes.
	if before.UpstreamKind == "component" && before.Value != "" {
		if _, err := tx.Exec(ctx, `insert into kept_record (service_id, key_id, value, linked)
			select upstream_component_id, key_id, value, true from `+relationshipTable(before.Type)+`
			where id = $1 and upstream_component_id is not null and key_id is not null and value is not null
			on conflict do nothing`, before.ID); err != nil {
			return fmt.Errorf("storage: note the purged relationship's record: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `delete from `+relationshipTable(before.Type)+` where id = $1`, before.ID); err != nil {
		return fmt.Errorf("storage: purge relationship: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from relationship_history where relationship_id = $1`, before.ID); err != nil {
		return fmt.Errorf("storage: purge relationship history: %w", err)
	}
	// The next landing marks what a landing before the relationship's end left
	// unevaluated, by when that end was (dueMarkOnChangeSQL), and the end is
	// gone now. So the purge marks it: each record still linked to the component.
	if before.UpstreamKind == "component" && before.DownstreamKind == relationship.KindComponent {
		others, err := queryIDs(ctx, tx, `select k.id::text from `+componentRelationshipsSQL("$1::uuid", "$2::uuid")+` k where k.ended_at is null order by 1`, before.DownstreamID, before.UpstreamID)
		if err != nil {
			return err
		}
		if err := markLinkedRecordsDue(ctx, tx, others); err != nil {
			return err
		}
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
// write (strength "no key update" to end it, "update" to delete it, Locking), and holds the caller to it: both ends inside read (else not found),
// the downstream inside update and the upstream inside the type's
// upstream_permission (else the refusing end's forbidden, wrapped).
func lockRelationshipForWrite(ctx context.Context, tx pgx.Tx, id, strength string, sc RelationshipScopes) (out *Relationship, err error) {
	if !isUUID(id) {
		return nil, ErrRelationshipNotFound
	}
	var r *Relationship
	for _, name := range relationship.Names() {
		tag, err := tx.Exec(ctx, `select 1 from `+relationshipTable(name)+` where id = $1 for `+strength, id)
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
	t, _ := relationship.ByName(r.Type)
	defer func() {
		if err == nil && t.Name == relationship.TypeMembership {
			out, err = nil, ErrRelationshipMembership
		}
	}()
	for _, end := range []struct{ name, kind, id string }{{"downstream", r.DownstreamKind, r.DownstreamID}, {"upstream", r.UpstreamKind, r.UpstreamID}} {
		ok, err := inScopeTree(ctx, tx, relationshipEndTable(end.kind), end.id, sc.read(end.kind))
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrRelationshipNotFound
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
			return nil, err
		}
		if !ok {
			return nil, &RelationshipEndError{End: end.name, Kind: end.kind, Err: relationshipEndForbidden(end.kind)}
		}
	}
	return r, nil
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

// ListRelationships is the fleet list: every live relationship whose two ends
// the caller can read, narrowed by the filter. A row with an end it cannot
// read is left out.
func (p *PG) ListRelationships(ctx context.Context, f RelationshipFilter, sc RelationshipScopes) (*RelationshipList, error) {
	if f.Type != "" {
		if _, ok := relationship.ByName(f.Type); !ok {
			return nil, ErrRelationshipTypeUnknown
		}
	}
	if f.Type == relationship.TypeMembership && f.Upstream == "" && f.Downstream == "" {
		return nil, ErrMembershipListNeedsEnd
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
// in system read (a non-disclosing not-found outside it), and each live
// relationship it is an end of is listed when the caller can read its other
// end, else left out.
func (p *PG) ListSystemRelationships(ctx context.Context, system string, sc RelationshipScopes) (*RelationshipList, error) {
	s, err := scopedByNameInScope(ctx, p.pool, systemConfig, system, "system", sc.SystemRead)
	if err != nil {
		return nil, err
	}
	return p.runRelationshipList(ctx, systemRelationshipsQuery(s.ID, sc), sc)
}

// ListComponentRelationships is one component's relationships, at either end,
// of relType when it is named: the component resolves in component read (a
// non-disclosing not-found outside it), and each live relationship is listed
// when the caller can read its other end, else left out.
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
// own tables: the live rows whose both ends the caller can read. It carries
// the caller's read scope in its WHERE, so the database never returns a row
// or a name outside it. Args binds it.
type relationshipListQuery struct {
	Rows string
	Args []any
}

// relationshipEndIs narrows a list to the rows one end of which is an id.
type relationshipEndIs struct{ end, kind, id string }

// fleetRelationshipsQuery is the fleet list's statements: every live
// relationship (of relType, when named) whose downstream the caller can read,
// narrowed to the ends given by id (each of the kind named beside it), and
// membership only when an end is named. false when no type can
// hold such a row.
func fleetRelationshipsQuery(relType, upstreamKind, upstreamID, downstreamKind, downstreamID string, sc RelationshipScopes) (relationshipListQuery, bool) {
	var ends []relationshipEndIs
	for _, e := range []relationshipEndIs{{"upstream", upstreamKind, upstreamID}, {"downstream", downstreamKind, downstreamID}} {
		if e.id != "" {
			ends = append(ends, e)
		}
	}
	// Unnarrowed, the list leaves membership out: every component in the
	// fleet is a member of some system, so it would be a row per component
	// in one unpaged answer. Naming an end lists them; naming the type alone
	// is refused (ListRelationships).
	if relType == "" && len(ends) == 0 {
		return relationshipsQueryOf(func(t relationship.Type) bool { return t.Name != relationship.TypeMembership },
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
// A row is listed only when the caller can read both its ends; nothing counts
// the rest. false when no type has an arm.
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
	var rows []string
	for _, a := range arms {
		where := "r.ended_at is null"
		for _, e := range a.ends {
			where += fmt.Sprintf(" and r.%s = $%d::uuid", relationship.EndColumn(e.end, e.kind), param[e.id])
		}
		up, down := readable("upstream", a.t.UpstreamKinds), readable("downstream", a.t.DownstreamKinds)
		rd := relationshipReads[a.t.Name]
		rows = append(rows, "select "+rd.cols+rd.from+" where "+where+" and "+down+" and "+up)
	}
	with := joinReadFilters(cf, sf)
	return relationshipListQuery{
		Rows: with + `
		` + strings.Join(rows, `
		union all `) + `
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
	if err := readUnheardPresence(ctx, p.pool, ptrs); err != nil {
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
