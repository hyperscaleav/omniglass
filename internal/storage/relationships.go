package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Relationships (#3632, Epic #3624): how two things in the fleet are joined.
// Each type keeps its own table (<type>_relationship); phase 0 builds the
// observation type, a component (a service such as a UCC platform) observing a
// system or another component on one record it reports. A relationship is made, listed, ended (its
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
	// ErrRelationshipItself is a relationship whose two ends are one thing: a
	// service's value with no record already lands on the service.
	ErrRelationshipItself = errors.New("storage: a relationship does not point back at its own upstream")
	// ErrRelationshipInstance is an upstream instance that is not the record
	// the relationship names: an observation names its record by its value.
	ErrRelationshipInstance = errors.New("storage: an observation relationship's upstream instance is its record's value")
	// ErrRelationshipRecordTaken is a record that already has a live
	// observation relationship on this upstream: one subject per record.
	ErrRelationshipRecordTaken = errors.New("storage: this record already has a live observation relationship")
	// ErrRelationshipIdentityBound is a record an identity binding already
	// routes: an identity is held in one store or the other, never both.
	ErrRelationshipIdentityBound = errors.New("storage: an identity binding already routes this record")
	// ErrIdentityBindingHeldByRelationship is the reverse: a binding naming an
	// identity a live observation relationship already routes.
	ErrIdentityBindingHeldByRelationship = errors.New("storage: an observation relationship already routes this identity")
	// ErrRelationshipEnded is an end of a relationship already ended.
	ErrRelationshipEnded = errors.New("storage: the relationship has already ended")
	// ErrRelationshipNotEnded is a purge of a relationship still live: purge
	// removes only what is already ended.
	ErrRelationshipNotEnded = errors.New("storage: a relationship is purged only once it has ended")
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
	// Key and Value name an observation's record: the key a registered
	// property type, the value the service's own id for it.
	Key, Value string
	By         string
	CreatedAt  time.Time
	EndedAt    *time.Time
	// LastReportedAt is when the upstream last reported the record (an
	// observation's), nil until it has.
	LastReportedAt *time.Time
}

// RelationshipList is relationships as the caller may see them: those whose
// both ends it can read, and a count of the rest it is owed (an end it
// cannot read, counted, never named).
type RelationshipList struct {
	Relationships []Relationship
	Hidden        int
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

// observationCols reads one observation_relationship row (alias r) with both
// ends' names and labels, its key's name and when its record was last reported.
const observationCols = `r.id::text, 'observation', 'component', r.upstream_component_id::text, uc.name, coalesce(uc.label, ''), r.upstream_instance,
	case when r.downstream_system_id is not null then 'system' else 'component' end,
	coalesce(r.downstream_component_id, r.downstream_system_id)::text, coalesce(ds.name, dc.name), coalesce(ds.label, dc.label, ''), r.downstream_instance,
	pt.name, r.value, r.by, r.created_at, r.ended_at, l.last_reported_at`

const observationFrom = ` from observation_relationship r` + observationJoins

const observationJoins = `
	join component uc on uc.id = r.upstream_component_id
	left join component dc on dc.id = r.downstream_component_id
	left join system ds on ds.id = r.downstream_system_id
	join property_type pt on pt.id = r.key_id
	left join observation_relationship_live l on l.relationship_id = r.id`

func scanRelationship(row pgx.Row, extra ...any) (*Relationship, error) {
	var r Relationship
	dest := append([]any{&r.ID, &r.Type, &r.UpstreamKind, &r.UpstreamID, &r.UpstreamName, &r.UpstreamLabel, &r.UpstreamInstance,
		&r.DownstreamKind, &r.DownstreamID, &r.DownstreamName, &r.DownstreamLabel, &r.DownstreamInstance,
		&r.Key, &r.Value, &r.By, &r.CreatedAt, &r.EndedAt, &r.LastReportedAt}, extra...)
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
// audit row when a person or a token makes it. Observation is the type built:
// a component observing a system or another component on one record, named by
// its key (a registered property type) and value. The downstream resolves in its kind's
// read then update; the upstream in component read, then the type's
// upstream_permission (update for an observation). Each refusal from an end
// is wrapped in RelationshipEndError. The record is locked as an identity
// binding's write locks it, and a record an identity binding already routes
// is refused (ErrRelationshipIdentityBound), as is one a live observation
// relationship on this upstream already routes (ErrRelationshipRecordTaken).
// A new relationship lets go of the record's row in the upstream's inbox of
// unbound identities.
func (p *PG) CreateRelationship(ctx context.Context, actorID string, spec RelationshipSpec, sc RelationshipScopes) (*Relationship, error) {
	t, ok := relationship.ByName(spec.Type)
	if !ok {
		return nil, ErrRelationshipTypeUnknown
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
	if err := validIdentityValue(spec.Value); err != nil {
		return nil, err
	}
	if spec.UpstreamInstance == "" {
		spec.UpstreamInstance = spec.Value
	}
	if spec.UpstreamInstance != spec.Value {
		return nil, ErrRelationshipInstance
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
	upAction := sc.update(spec.UpstreamKind)
	if t.UpstreamPermission == relationship.PermissionRead {
		upAction = sc.read(spec.UpstreamKind)
	}
	upID, err := resolveRelationshipEnd(ctx, tx, "upstream", spec.UpstreamKind, spec.Upstream, sc.read(spec.UpstreamKind), upAction)
	if err != nil {
		return nil, err
	}
	if spec.UpstreamKind == spec.DownstreamKind && upID == downID {
		return nil, ErrRelationshipItself
	}
	keyID, err := identityKeyID(ctx, tx, spec.Key)
	if err != nil {
		return nil, err
	}
	// The record's identity lock, the one an identity binding's write takes,
	// so a binding and a relationship racing on one record serialize.
	if err := lockAdvisory(ctx, tx, identityLockKey(upID, keyID, spec.Value)); err != nil {
		return nil, err
	}
	var bound, taken bool
	if err := tx.QueryRow(ctx, `select
			exists (select 1 from identity_binding where observed_by_id = $1 and property_type_id = $2 and value = $3),
			exists (select 1 from observation_relationship where upstream_component_id = $1 and key_id = $2 and value = $3 and ended_at is null)`,
		upID, keyID, spec.Value).Scan(&bound, &taken); err != nil {
		return nil, fmt.Errorf("storage: read the record's routes: %w", err)
	}
	switch {
	case bound:
		return nil, ErrRelationshipIdentityBound
	case taken:
		return nil, ErrRelationshipRecordTaken
	}
	componentID, systemID := identityOwnerArc(spec.DownstreamKind, downID)
	var id string
	if err := tx.QueryRow(ctx, `insert into observation_relationship
			(upstream_component_id, upstream_instance, downstream_component_id, downstream_system_id, key_id, value, by)
		values ($1, $2, $3, $4, $5, $6, $7) returning id`,
		upID, spec.UpstreamInstance, componentID, systemID, keyID, spec.Value, spec.By).Scan(&id); err != nil {
		// The lock and the check above make this unreachable today; a
		// unique violation still reads as the record being taken, a 409,
		// never a raw database error.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrRelationshipRecordTaken
		}
		return nil, fmt.Errorf("storage: insert observation relationship: %w", err)
	}
	// The record is placed now: its row in the upstream's inbox of unbound
	// identities is let go in the same transaction, as a binding's is.
	if _, err := tx.Exec(ctx, `delete from unbound_identity where observed_by_id = $1 and property_type_id = $2 and value = $3`,
		upID, keyID, spec.Value); err != nil {
		return nil, fmt.Errorf("storage: let go of the unbound identity: %w", err)
	}
	after, err := scanRelationship(tx.QueryRow(ctx, `select `+observationCols+observationFrom+` where r.id = $1`, id))
	if err != nil {
		return nil, fmt.Errorf("storage: read observation relationship: %w", err)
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
	if _, err := tx.Exec(ctx, `update observation_relationship set ended_at = greatest(now(), created_at) where id = $1`, before.ID); err != nil {
		return fmt.Errorf("storage: end relationship: %w", err)
	}
	after, err := scanRelationship(tx.QueryRow(ctx, `select `+observationCols+observationFrom+` where r.id = $1`, before.ID))
	if err != nil {
		return fmt.Errorf("storage: read ended relationship: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "relationship", before.ID, before.audit(), after.audit()); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit end relationship: %w", err)
	}
	return nil
}

// PurgeRelationship removes an ended relationship and every history row of
// it, in one transaction with an audit row naming who purged it: a
// relationship that was never true goes with its history. It deletes the row
// first, then the history, so the history row the delete's own trigger writes
// goes too. A live relationship is refused (ErrRelationshipNotEnded): end it
// first, as purge removes only what is already deleted elsewhere. The checks
// are EndRelationship's.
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
	if _, err := tx.Exec(ctx, `delete from observation_relationship where id = $1`, before.ID); err != nil {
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
	if _, err := tx.Exec(ctx, `select 1 from observation_relationship where id = $1 for update`, id); err != nil {
		return nil, fmt.Errorf("storage: lock relationship: %w", err)
	}
	r, err := scanRelationship(tx.QueryRow(ctx, `select `+observationCols+observationFrom+` where r.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrRelationshipNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read relationship: %w", err)
	}
	t, _ := relationship.ByName(r.Type)
	for _, end := range []struct{ name, kind, id string }{{"downstream", r.DownstreamKind, r.DownstreamID}, {"upstream", r.UpstreamKind, r.UpstreamID}} {
		ok, err := inScopeTree(ctx, tx, identityOwnerTable(end.kind), end.id, sc.read(end.kind))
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
		ok, err := inScopeTree(ctx, tx, identityOwnerTable(end.kind), end.id, end.set)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, &RelationshipEndError{End: end.name, Kind: end.kind, Err: identityOwnerForbidden(end.kind)}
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

// ListRelationships is the fleet list: every live relationship whose
// downstream the caller can read, narrowed by the filter. A row whose
// upstream the caller cannot read is counted in Hidden, not named.
func (p *PG) ListRelationships(ctx context.Context, f RelationshipFilter, sc RelationshipScopes) (*RelationshipList, error) {
	if f.Type != "" {
		if _, ok := relationship.ByName(f.Type); !ok {
			return nil, ErrRelationshipTypeUnknown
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
	// Observation is the one type built (phase 0): a filter on another type,
	// or on an end kind observation never has, selects nothing.
	obs, _ := relationship.ByName(relationship.TypeObservation)
	if (f.Type != "" && f.Type != obs.Name) ||
		(ids["upstream"] != "" && !obs.AllowsEnd("upstream", f.UpstreamKind)) ||
		(ids["downstream"] != "" && !obs.AllowsEnd("downstream", f.DownstreamKind)) {
		return &RelationshipList{Relationships: []Relationship{}}, nil
	}
	return p.runRelationshipList(ctx, fleetRelationshipsQuery(f.UpstreamKind, ids["upstream"], f.DownstreamKind, ids["downstream"], sc))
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

// ListComponentRelationships is one component's relationships, at either end:
// the component resolves in component read (a non-disclosing not-found outside
// it), and each live relationship is named when the caller can read its other
// end, else counted in Hidden.
func (p *PG) ListComponentRelationships(ctx context.Context, component string, sc RelationshipScopes) (*RelationshipList, error) {
	c, err := scopedByNameInScope(ctx, p.pool, componentConfig, component, "component", sc.ComponentRead)
	if err != nil {
		return nil, err
	}
	return p.runRelationshipList(ctx, componentRelationshipsQuery(c.ID, sc))
}

// relationshipListQuery is a relationship list's two statements over one
// type's own table: Rows names the live rows whose both ends the caller can
// read, and Hidden counts the rest the list selects. Both carry the caller's
// read scope in their WHERE, so the database never returns a row or a name
// outside it. Args binds both.
type relationshipListQuery struct {
	Rows, Hidden string
	Args         []any
}

// fleetRelationshipsQuery is the fleet list's statements: every live
// observation whose downstream the caller can read, narrowed to the ends
// given by id (each of the kind named beside it).
func fleetRelationshipsQuery(upstreamKind, upstreamID, downstreamKind, downstreamID string, sc RelationshipScopes) relationshipListQuery {
	var conds []string
	var args []any
	for _, e := range []struct{ end, kind, id string }{{"upstream", upstreamKind, upstreamID}, {"downstream", downstreamKind, downstreamID}} {
		if e.id == "" {
			continue
		}
		args = append(args, e.id)
		conds = append(conds, fmt.Sprintf("r.%s = $%d::uuid", relationship.EndColumn(e.end, e.kind), len(args)))
	}
	return observationListQuery("observation_relationship", conds, args, true, sc)
}

// systemRelationshipsQuery is one system's list statements. An observation's
// upstream is always a component, so the system is its downstream, read by
// the table's own column so the downstream index serves it.
func systemRelationshipsQuery(systemID string, sc RelationshipScopes) relationshipListQuery {
	return observationListQuery("observation_relationship", []string{"r.downstream_system_id = $1::uuid"}, []any{systemID}, false, sc)
}

// componentRelationshipsQuery is one component's list statements: the records
// it reports about others, and the records others report about it, each read by
// that end's own index.
func componentRelationshipsQuery(componentID string, sc RelationshipScopes) relationshipListQuery {
	return observationListQuery(`(select * from observation_relationship where upstream_component_id = $1::uuid and ended_at is null
		union all select * from observation_relationship where downstream_component_id = $1::uuid and ended_at is null)`, nil, []any{componentID}, false, sc)
}

// observationListQuery renders a list's statements over source, the
// observation_relationship rows to list (the table, or a part of it), for the
// conditions conds (bound from $1 by args). With anchorDownstream, a
// row whose downstream the caller cannot read is left out of both statements;
// a row whose other end it cannot read is counted, never named.
func observationListQuery(source string, conds []string, args []any, anchorDownstream bool, sc RelationshipScopes) relationshipListQuery {
	cf := newNamedReadFilter(componentTable, sc.ComponentRead, len(args)+1, "vis_comp")
	sf := newNamedReadFilter(systemTable, sc.SystemRead, len(args)+1+len(cf.Args), "vis_sys")
	args = append(append(args, cf.Args...), sf.Args...)
	up := cf.Pred("r.upstream_component_id")
	down := `((r.downstream_component_id is not null and ` + cf.Pred("r.downstream_component_id") + `)
		or (r.downstream_system_id is not null and ` + sf.Pred("r.downstream_system_id") + `))`
	where := "r.ended_at is null"
	for _, c := range conds {
		where += " and " + c
	}
	if anchorDownstream {
		where += " and " + down
	}
	visible := "(" + up + " and " + down + ")"
	with := joinReadFilters(cf, sf)
	return relationshipListQuery{
		Rows: with + `
		select ` + observationCols + ` from ` + source + ` r` + observationJoins + `
		where ` + where + ` and ` + visible + `
		order by coalesce(ds.name, dc.name), uc.name, pt.name, r.value, r.id`,
		Hidden: with + `
		select count(*) from ` + source + ` r
		where ` + where + ` and not ` + visible,
		Args: args,
	}
}

// runRelationshipList runs a list's two statements in one round trip.
func (p *PG) runRelationshipList(ctx context.Context, q relationshipListQuery) (*RelationshipList, error) {
	b := &pgx.Batch{}
	b.Queue(q.Hidden, q.Args...)
	b.Queue(q.Rows, q.Args...)
	br := p.pool.SendBatch(ctx, b)
	defer func() { _ = br.Close() }()
	out := &RelationshipList{Relationships: []Relationship{}}
	if err := br.QueryRow().Scan(&out.Hidden); err != nil {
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
	return out, rows.Err()
}

func validBy(by string) bool {
	for _, b := range relationship.Bys {
		if b == by {
			return true
		}
	}
	return false
}
