package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Host links (#1648): a component that runs on another (a line card in its
// chassis, a virtual codec on its server), so what restarts the one takes the
// other down. They are the one dependency still kept apart from the
// relationships. #3635 makes them one, and these routes go then; every other
// link is a connection (connections.go).

// Host link sentinels.
var (
	// ErrDependencyNotFound is a delete naming no host link between the two
	// components, or an upstream outside the caller's read.
	ErrDependencyNotFound = errors.New("storage: component dependency not found")
	// ErrDependencyUpstreamNotFound is an upstream that does not exist or is
	// outside the caller's read: the same answer for both, so a create never
	// discloses a component the caller cannot see.
	ErrDependencyUpstreamNotFound = errors.New("storage: upstream component not found")
	// ErrDependencyInvalid is a link of another kind, or of a component to
	// itself.
	ErrDependencyInvalid = errors.New("storage: component dependency is invalid")
	// ErrDependencyCycle is a link whose upstream already runs, however far
	// down, on the dependent.
	ErrDependencyCycle = errors.New("storage: component dependency would close a cycle")
	// ErrDependencyExists is a second host link between the same two.
	ErrDependencyExists = errors.New("storage: component dependency already exists")
)

// DependencyHost is the one kind of dependency the dependency routes hold: the
// dependent runs on the upstream.
const DependencyHost = "host"

// ComponentDependency is one host link: Component runs on Upstream. Each end
// comes back as uuid, name and label. A list leaves the uuid of an end its
// reader cannot open empty (ADR-4472).
type ComponentDependency struct {
	ID             string
	ComponentID    string
	ComponentName  string
	ComponentLabel string
	UpstreamID     string
	UpstreamName   string
	UpstreamLabel  string
	Kind           string
	CreatedAt      time.Time
}

// ComponentDependencySpec is a create's input: the upstream (name or uuid) and
// the kind, which is host.
type ComponentDependencySpec struct {
	Upstream string
	Kind     string
}

// ComponentDependencyList is one component's host links in both directions:
// Upstreams are what it runs on, Dependents what runs on it. An end outside the
// caller's read is its name and label alone.
type ComponentDependencyList struct {
	Upstreams  []ComponentDependency
	Dependents []ComponentDependency
}

type componentDependencyAudit struct {
	Component string `json:"component"`
	Upstream  string `json:"upstream"`
	Kind      string `json:"kind"`
}

func (d *ComponentDependency) audit() componentDependencyAudit {
	return componentDependencyAudit{Component: d.ComponentName, Upstream: d.UpstreamName, Kind: d.Kind}
}

// dependencyCols is the read shape. componentOpen and upstreamOpen are the SQL
// conditions under which the reader may open each end.
func dependencyCols(componentOpen, upstreamOpen string) string {
	return `d.id, ` + openOnly(componentOpen, `d.component_id::text`, `''`) + `, dc.name, coalesce(dc.label, ''), ` +
		openOnly(upstreamOpen, `d.upstream_id::text`, `''`) + `, uc.name, coalesce(uc.label, ''), d.kind, d.created_at`
}

const dependencyFrom = ` from component_dependency d
	join component dc on dc.id = d.component_id
	join component uc on uc.id = d.upstream_id`

func scanDependency(row pgx.Row, extra ...any) (*ComponentDependency, error) {
	var d ComponentDependency
	if err := row.Scan(append([]any{&d.ID, &d.ComponentID, &d.ComponentName, &d.ComponentLabel, &d.UpstreamID, &d.UpstreamName, &d.UpstreamLabel, &d.Kind, &d.CreatedAt}, extra...)...); err != nil {
		return nil, err
	}
	return &d, nil
}

// resolveUpstream resolves a link's upstream within the caller's read: absent
// or out of read is ErrDependencyUpstreamNotFound. An ambiguous name passes
// through with its in-scope candidates.
func resolveUpstream(ctx context.Context, q querier, ref string, read scope.Set) (*Component, error) {
	c, err := scopedByNameInScope(ctx, q, componentConfig, ref, componentConfig.resource, read)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, ErrDependencyUpstreamNotFound
	}
	if err != nil {
		return nil, foldPathNotFound(err)
	}
	return c, nil
}

// CreateComponentDependency records that component runs on spec.Upstream, in
// one transaction with its audit row. The dependent resolves in read then
// update (the link is a fact about it); the upstream in read only. A link whose
// upstream already runs on the dependent is a cycle and refused: a lock
// serializes the check and the insert (lockLinks), so two racing creates cannot
// close one between them.
func (p *PG) CreateComponentDependency(ctx context.Context, actorID, component string, spec ComponentDependencySpec, read, update scope.Set) (*ComponentDependency, error) {
	if spec.Kind != DependencyHost {
		return nil, fmt.Errorf("%w: kind %q is not host", ErrDependencyInvalid, spec.Kind)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create component dependency: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	dep, err := resolveScoped(ctx, tx, componentConfig, component, read, update)
	if err != nil {
		return nil, err
	}
	up, err := resolveUpstream(ctx, tx, spec.Upstream, read)
	if err != nil {
		return nil, err
	}
	after, err := insertHostLink(ctx, tx, actorID, dep.ID, up.ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create component dependency: %w", err)
	}
	return after, nil
}

// insertHostLink records that dep runs on up, with its audit row and its copy
// in the table the walks read.
func insertHostLink(ctx context.Context, tx pgx.Tx, actorID, depID, upID string) (*ComponentDependency, error) {
	if depID == upID {
		return nil, fmt.Errorf("%w: a component does not depend on itself", ErrDependencyInvalid)
	}
	if err := lockLinks(ctx, tx, []string{connection.ProtocolHost}); err != nil {
		return nil, err
	}
	if loop, err := loops(ctx, tx, depID, upID, connection.ProtocolHost); err != nil {
		return nil, err
	} else if loop {
		return nil, ErrDependencyCycle
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into component_dependency (component_id, upstream_id, kind) values ($1, $2, $3) returning id`,
		depID, upID, DependencyHost).Scan(&id); err != nil {
		return nil, hostLinkWriteErr(err)
	}
	if _, err := tx.Exec(ctx, `insert into connection_edge (host_dependency_id, protocol, provider_component_id, dependent_component_id, reached_through)
		values ($1, $2, $3, $4, false)`, id, connection.ProtocolHost, upID, depID); err != nil {
		return nil, hostLinkWriteErr(err)
	}
	after, err := scanDependency(tx.QueryRow(ctx, `select `+dependencyCols(`true`, `true`)+dependencyFrom+` where d.id = $1`, id))
	if err != nil {
		return nil, fmt.Errorf("storage: read component dependency: %w", err)
	}
	return after, writeAuditRes(ctx, tx, actorID, "create", "component_dependency", after.ID, nil, after.audit())
}

func hostLinkWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrDependencyExists
		case "23514":
			return fmt.Errorf("%w: %s", ErrDependencyInvalid, pgErr.ConstraintName)
		}
	}
	return fmt.Errorf("storage: write a component dependency: %w", err)
}

// ListComponentDependencies names one component's host links both ways, the
// component resolved in the caller's read. The other end's read is bound into
// the query: a component the caller cannot open is named, with no id.
func (p *PG) ListComponentDependencies(ctx context.Context, component string, read scope.Set) (*ComponentDependencyList, error) {
	c, err := scopedByNameInScope(ctx, p.pool, componentConfig, component, componentConfig.resource, read)
	if err != nil {
		return nil, err
	}
	cf := newNamedReadFilter(componentTable, read, 2, "vis_comp")
	args := append([]any{c.ID}, cf.Args...)
	rows, err := p.pool.Query(ctx, joinReadFilters(cf)+`select `+dependencyCols(cf.Pred(`d.component_id`), cf.Pred(`d.upstream_id`))+dependencyFrom+`
		where d.component_id = $1 or d.upstream_id = $1
		order by uc.name, dc.name, d.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list component dependencies: %w", err)
	}
	defer rows.Close()
	out := &ComponentDependencyList{Upstreams: []ComponentDependency{}, Dependents: []ComponentDependency{}}
	for rows.Next() {
		d, err := scanDependency(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan component dependency: %w", err)
		}
		// The listed component is open to its reader, so its id is there.
		if d.ComponentID == c.ID {
			out.Upstreams = append(out.Upstreams, *d)
		} else {
			out.Dependents = append(out.Dependents, *d)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list component dependencies: %w", err)
	}
	return out, nil
}

// DeleteComponentDependency removes component's host link to upstream, in one
// transaction with its audit row. The dependent resolves in read then update;
// an upstream outside the caller's read is not found, like the link.
func (p *PG) DeleteComponentDependency(ctx context.Context, actorID, component, kind, upstream string, read, update scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete component dependency: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	dep, err := resolveScoped(ctx, tx, componentConfig, component, read, update)
	if err != nil {
		return err
	}
	up, err := resolveUpstream(ctx, tx, upstream, read)
	if errors.Is(err, ErrDependencyUpstreamNotFound) {
		return ErrDependencyNotFound
	}
	if err != nil {
		return err
	}
	before, err := scanDependency(tx.QueryRow(ctx, `select `+dependencyCols(`true`, `true`)+dependencyFrom+`
		where d.component_id = $1 and d.upstream_id = $2 and d.kind = $3`, dep.ID, up.ID, kind))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDependencyNotFound
	}
	if err != nil {
		return fmt.Errorf("storage: read component dependency: %w", err)
	}
	// Its copy in connection_edge goes with it.
	tag, err := tx.Exec(ctx, `delete from component_dependency where id = $1`, before.ID)
	if err != nil {
		return fmt.Errorf("storage: delete component dependency: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrDependencyNotFound // another delete took it first
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "component_dependency", before.ID, before.audit(), nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete component dependency: %w", err)
	}
	return nil
}
