package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Component dependency sentinels (#1648).
var (
	// ErrDependencyNotFound is a delete naming no edge of that kind between
	// the two components, or an upstream outside the caller's read.
	ErrDependencyNotFound = errors.New("storage: component dependency not found")
	// ErrDependencyUpstreamNotFound is an upstream that does not exist or is
	// outside the caller's read: the same answer for both, so a create never
	// discloses a component the caller cannot see.
	ErrDependencyUpstreamNotFound = errors.New("storage: upstream component not found")
	// ErrDependencyInvalid is an edge whose shape is wrong on its own: an
	// unknown kind, a power edge without an outlet, another kind with one, a
	// port on any kind but path, a signal edge without a known role, another
	// kind with one, or a component depending on itself.
	ErrDependencyInvalid = errors.New("storage: component dependency is invalid")
	// ErrDependencyCycle is an edge whose upstream already depends, through
	// edges of the same kind, on the dependent.
	ErrDependencyCycle = errors.New("storage: component dependency would close a cycle")
	// ErrDependencyExists is a second edge of the same kind between the same
	// two components.
	ErrDependencyExists = errors.New("storage: component dependency already exists")
)

// DependencyOutletMax is the longest outlet name a power edge holds, in
// characters; the table's CHECK holds the same bound. A path edge's port
// (#2875) has the same bound, DependencyPortMax.
const (
	DependencyOutletMax = 64
	DependencyPortMax   = 64
)

// The port states a path edge's port reads as (#2875): the upstream's own
// link-state of the port, up or down, or unknown while it reports none.
const (
	PortUp      = "up"
	PortDown    = "down"
	PortUnknown = ""
)

// ComponentDependency is one edge: Component depends on Upstream, of Kind
// (power, host, path or signal), with Outlet set on a power edge only, Port on
// a path edge that names the upstream's port it hangs off (#2875) and Role on
// a signal edge alone (#3099). Each end
// comes back as uuid and name. PortState is the port as the upstream last
// reported it (PortUp, PortDown, PortUnknown), filled by the list.
type ComponentDependency struct {
	ID            string
	ComponentID   string
	ComponentName string
	UpstreamID    string
	UpstreamName  string
	Kind          string
	Outlet        string
	Port          string
	PortState     string
	Role          string
	CreatedAt     time.Time
}

// ComponentDependencySpec is a create's input: the upstream (name or uuid),
// the kind and, for a power edge, the outlet, for a path edge, the port, or,
// for a signal edge, the role.
type ComponentDependencySpec struct {
	Upstream string
	Kind     string
	Outlet   string
	Port     string
	Role     string
}

// ComponentDependencyList is one component's edges in both directions as the
// caller may see them: Upstreams are what it depends on, Dependents what
// depends on it. Hidden counts the edges whose other end is outside the
// caller's read.
type ComponentDependencyList struct {
	Upstreams  []ComponentDependency
	Dependents []ComponentDependency
	Hidden     int
}

// ValidateDependencyEdge is the edge's shape on its own, before any row is
// read: a known kind, an outlet of 1 to 64 characters on a power edge and
// none on another kind, a port of at most 64 characters on a path edge
// alone (optional: a gateway names none), and a role (media, audio or
// control) on a signal edge, required there and refused elsewhere (#3099).
// Every refusal wraps ErrDependencyInvalid.
func ValidateDependencyEdge(spec ComponentDependencySpec) error {
	kind, outlet, port, role := spec.Kind, spec.Outlet, spec.Port, spec.Role
	if role != "" && kind != DependencySignal {
		return fmt.Errorf("%w: only a signal dependency names a role", ErrDependencyInvalid)
	}
	if port != "" && kind != DependencyPath {
		return fmt.Errorf("%w: only a path dependency names a port", ErrDependencyInvalid)
	}
	if utf8.RuneCountInString(port) > DependencyPortMax {
		return fmt.Errorf("%w: a port is at most %d characters", ErrDependencyInvalid, DependencyPortMax)
	}
	switch kind {
	case DependencyPower:
		if outlet == "" {
			return fmt.Errorf("%w: a power dependency names the outlet that feeds it", ErrDependencyInvalid)
		}
		if utf8.RuneCountInString(outlet) > DependencyOutletMax {
			return fmt.Errorf("%w: an outlet is at most %d characters", ErrDependencyInvalid, DependencyOutletMax)
		}
	case DependencyHost, DependencyPath:
		if outlet != "" {
			return fmt.Errorf("%w: only a power dependency names an outlet", ErrDependencyInvalid)
		}
	case DependencySignal:
		if outlet != "" {
			return fmt.Errorf("%w: only a power dependency names an outlet", ErrDependencyInvalid)
		}
		switch role {
		case SignalMedia, SignalAudio, SignalControl:
		case "":
			return fmt.Errorf("%w: a signal dependency names its role (media, audio or control)", ErrDependencyInvalid)
		default:
			return fmt.Errorf("%w: role %q is not media, audio or control", ErrDependencyInvalid, role)
		}
	default:
		return fmt.Errorf("%w: kind %q is not power, host, path or signal", ErrDependencyInvalid, kind)
	}
	return nil
}

type componentDependencyAudit struct {
	Component string `json:"component"`
	Upstream  string `json:"upstream"`
	Kind      string `json:"kind"`
	Outlet    string `json:"outlet,omitempty"`
	Port      string `json:"port,omitempty"`
	Role      string `json:"role,omitempty"`
	// MovedTo is the connection that took this one's place (#3752).
	MovedTo string `json:"moved_to,omitempty"`
}

func (d *ComponentDependency) audit() componentDependencyAudit {
	return componentDependencyAudit{Component: d.ComponentName, Upstream: d.UpstreamName, Kind: d.Kind, Outlet: d.Outlet, Port: d.Port, Role: d.Role}
}

const dependencyCols = `d.id, d.component_id, dc.name, d.upstream_id, uc.name, d.kind, coalesce(d.outlet, ''), coalesce(d.port, ''), coalesce(d.signal, ''), d.created_at`

const dependencyEnds = `
	join component dc on dc.id = d.component_id
	join component uc on uc.id = d.upstream_id`

var dependencyFrom = ` from ` + dependencyRowsSQL + ` d` + dependencyEnds

func scanDependency(row pgx.Row) (*ComponentDependency, error) {
	var d ComponentDependency
	if err := row.Scan(&d.ID, &d.ComponentID, &d.ComponentName, &d.UpstreamID, &d.UpstreamName, &d.Kind, &d.Outlet, &d.Port, &d.Role, &d.CreatedAt); err != nil {
		return nil, err
	}
	return &d, nil
}

// resolveUpstream resolves a dependency's upstream within the caller's read:
// absent or out of read is ErrDependencyUpstreamNotFound. An ambiguous name
// passes through with its in-scope candidates.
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

// CreateComponentDependency records that component depends on spec.Upstream,
// in one transaction with its audit row. The dependent resolves in read then
// update (the edge is a fact about it); the upstream in read only. An edge
// whose upstream already reaches the dependent through edges of the same kind
// is a cycle and refused: a lock on the kind serializes the check and the
// insert (lockLinks), so two racing creates cannot close one between them.
func (p *PG) CreateComponentDependency(ctx context.Context, actorID, component string, spec ComponentDependencySpec, read, update scope.Set) (*ComponentDependency, error) {
	if err := ValidateDependencyEdge(spec); err != nil {
		return nil, err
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
	after, err := insertDependency(ctx, tx, actorID, dep.ID, up.ID, spec)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create component dependency: %w", err)
	}
	p.rejudgePortRules(ctx, after)
	return after, nil
}

// rejudgePortRules judges every enabled rule on a port's link again for the
// port an edge names (#2895), after the edge's write commits: a rule reading
// component.dependent_ports decides differently once a dependent is declared
// on the port or removed from it, and a port whose link holds sends no
// further reading to judge it by. A re-judge that fails is logged; the
// reconcile takes the series from there, and the edge stands.
func (p *PG) rejudgePortRules(ctx context.Context, d *ComponentDependency) {
	if d == nil || d.Kind != DependencyPath || d.Port == "" {
		return
	}
	rows, err := p.pool.Query(ctx, `select id::text, name from component_event_rule where enabled and sample_key = $1`, PortLinkKey)
	if err != nil {
		slog.Warn("a port's rules could not be read to judge again", "facility", "rules", "port", d.Port, "error", err.Error())
		return
	}
	cands, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ruleCandidate, error) {
		c := ruleCandidate{component: d.UpstreamID, instance: d.Port}
		return c, r.Scan(&c.rule.ID, &c.rule.Name)
	})
	if err != nil {
		slog.Warn("a port's rules could not be read to judge again", "facility", "rules", "port", d.Port, "error", err.Error())
		return
	}
	for _, c := range cands {
		if err := p.rejudgeSeries(ctx, c, false); err != nil {
			slog.Warn("a port's rule could not be judged again after its edge changed; the event rule reconcile takes it from here",
				"facility", "rules", "rule", c.rule.Name, "port", d.Port, "error", err.Error())
		}
	}
}

// insertDependency declares the edge from dep to up, both already resolved in
// the caller's scope, with its audit row, inside tx: a host link as a row of
// component_dependency, any other as a connection (writeConnection). It
// withdraws any open proposal of the same edge. spec's shape is the caller's to
// have validated.
func insertDependency(ctx context.Context, tx pgx.Tx, actorID, depID, upID string, spec ComponentDependencySpec) (*ComponentDependency, error) {
	if depID == upID {
		return nil, fmt.Errorf("%w: a component does not depend on itself", ErrDependencyInvalid)
	}
	// The proposal source's lock first, as an accept (decideProposal) and a
	// discovery pass take it: a create then withdraws a proposal an accept
	// may hold, and without one order the two deadlock. It also keeps a pass
	// from proposing an edge a create is declaring.
	if err := lockAdvisory(ctx, tx, "dependency_proposal:"+SourceSwitchTables); err != nil {
		return nil, err
	}
	after, err := makeDependency(ctx, tx, actorID, depID, upID, spec)
	if err != nil {
		return nil, err
	}
	return after, withdrawDeclaredProposals(ctx, tx, after, "")
}

func makeDependency(ctx context.Context, tx pgx.Tx, actorID, depID, upID string, spec ComponentDependencySpec) (*ComponentDependency, error) {
	if spec.Kind == DependencyHost {
		return insertHostLink(ctx, tx, actorID, depID, upID)
	}
	made := connectionFor(depID, upID, spec, claimHand)
	kind, _ := connection.KindByName(made.Kind)
	protocols := make([]string, len(kind.Carries))
	for i, c := range kind.Carries {
		protocols[i] = c.Protocol
	}
	if err := lockLinks(ctx, tx, protocols); err != nil {
		return nil, err
	}
	// The routes hold one dependency of a kind between two components, so one
	// signal role is refused beside another, though the two cables share no
	// protocol and the write rule would take both.
	var exists bool
	if err := tx.QueryRow(ctx, `select exists (select 1`+dependencyFrom+` where d.component_id = $1::uuid and d.upstream_id = $2::uuid and d.kind = $3)`,
		depID, upID, spec.Kind).Scan(&exists); err != nil {
		return nil, fmt.Errorf("storage: read component dependency: %w", err)
	}
	if exists {
		return nil, ErrDependencyExists
	}
	_, after, err := writeConnection(ctx, tx, actorID, made)
	return after, err
}

// connectionFor is the connection a dependency other than a host link is
// stored as: from the upstream's outlet or port to the dependent, whose own
// port the routes do not name.
func connectionFor(depID, upID string, spec ComponentDependencySpec, source string) connectionSpec {
	return connectionSpec{Kind: connectionKindOf(spec.Kind, spec.Role), FromID: upID, FromPort: cmp.Or(spec.Outlet, spec.Port), ToID: depID, Source: source}
}

// insertHostLink records that dep runs on up, and its copy in the table the
// walks read.
func insertHostLink(ctx context.Context, tx pgx.Tx, actorID, depID, upID string) (*ComponentDependency, error) {
	if err := lockLinks(ctx, tx, []string{connection.ProtocolHost}); err != nil {
		return nil, err
	}
	if err := refuseLoop(ctx, tx, depID, upID, connection.ProtocolHost); err != nil {
		return nil, err
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into component_dependency (component_id, upstream_id, kind) values ($1, $2, $3) returning id`,
		depID, upID, DependencyHost).Scan(&id); err != nil {
		return nil, connectionWriteErr(err)
	}
	if _, err := tx.Exec(ctx, `insert into connection_edge (host_dependency_id, protocol, provider_component_id, dependent_component_id, reached_through)
		values ($1, $2, $3, $4, false)`, id, connection.ProtocolHost, upID, depID); err != nil {
		return nil, connectionWriteErr(err)
	}
	after, err := scanDependency(tx.QueryRow(ctx, `select `+dependencyCols+dependencyFrom+` where d.id = $1`, id))
	if err != nil {
		return nil, fmt.Errorf("storage: read component dependency: %w", err)
	}
	return after, recordDependencyMade(ctx, tx, actorID, after)
}

// recordDependencyMade writes a new link's audit row and, for one its
// dependent is reached through, tells the outposts that poll both ends.
func recordDependencyMade(ctx context.Context, tx pgx.Tx, actorID string, d *ComponentDependency) error {
	if d.Kind == DependencyPath {
		if err := announceOutpostsOf(ctx, tx, pathEdgeOutpostsSQL, d.ComponentID, d.UpstreamID); err != nil {
			return err
		}
	}
	return writeAuditRes(ctx, tx, actorID, "create", "component_dependency", d.ID, nil, d.audit())
}

// recordDependencyEnd is recordDependencyMade for a link that is gone.
func recordDependencyEnd(ctx context.Context, tx pgx.Tx, actorID string, d *ComponentDependency) error {
	if d.Kind == DependencyPath {
		if err := announceOutpostsOf(ctx, tx, pathEdgeOutpostsSQL, d.ComponentID, d.UpstreamID); err != nil {
			return err
		}
	}
	return writeAuditRes(ctx, tx, actorID, "delete", "component_dependency", d.ID, d.audit(), nil)
}

// withdrawDeclaredProposals deletes, in tx, every open proposal of exactly
// the edge d now declares (#2875): declared is not proposed, so the list
// stops offering it at once rather than at the source's next pass. A
// proposal of another shape (the same component on another port) stays, and
// so does keep, the proposal an accept is deciding. An open proposal is its
// source's state, never an operator's, so its withdrawal is not audited
// apart from the edge's own write.
func withdrawDeclaredProposals(ctx context.Context, tx pgx.Tx, d *ComponentDependency, keep string) error {
	if _, err := tx.Exec(ctx, `delete from dependency_proposal
		where component_id = $1 and upstream_id = $2 and kind = $3 and outlet = $4 and port = $5
		  and state = 'open' and id::text <> $6`, d.ComponentID, d.UpstreamID, d.Kind, d.Outlet, d.Port, keep); err != nil {
		return fmt.Errorf("storage: withdraw the declared edge's proposals: %w", err)
	}
	return nil
}

// ListComponentDependencies names one component's edges both ways, the
// component resolved in the caller's read. An edge whose other end is
// outside that read is counted in Hidden and not named.
func (p *PG) ListComponentDependencies(ctx context.Context, component string, read scope.Set) (*ComponentDependencyList, error) {
	c, err := scopedByNameInScope(ctx, p.pool, componentConfig, component, componentConfig.resource, read)
	if err != nil {
		return nil, err
	}
	// The other end's read scope is bound into the query (one round trip,
	// no unscoped row read): an edge is listed when the caller reads the end
	// that is not this component, and only counted when it does not.
	cf := newNamedReadFilter(componentTable, read, 2, "vis_comp")
	args := append([]any{c.ID}, cf.Args...)
	rows, err := p.pool.Query(ctx, joinReadFilters(cf)+`select `+dependencyCols+`, `+
		cf.Pred(`case when d.component_id = $1 then d.upstream_id else d.component_id end`)+dependencyFrom+`
		where d.component_id = $1 or d.upstream_id = $1
		order by d.kind, uc.name, dc.name`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list component dependencies: %w", err)
	}
	defer rows.Close()
	out := &ComponentDependencyList{Upstreams: []ComponentDependency{}, Dependents: []ComponentDependency{}}
	for rows.Next() {
		var d ComponentDependency
		var visible bool
		if err := rows.Scan(&d.ID, &d.ComponentID, &d.ComponentName, &d.UpstreamID, &d.UpstreamName, &d.Kind, &d.Outlet, &d.Port, &d.Role, &d.CreatedAt, &visible); err != nil {
			return nil, fmt.Errorf("storage: scan component dependency: %w", err)
		}
		switch {
		case !visible:
			out.Hidden++
		case d.ComponentID == c.ID:
			out.Upstreams = append(out.Upstreams, d)
		default:
			out.Dependents = append(out.Dependents, d)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list component dependencies: %w", err)
	}
	if err := p.fillPortStates(ctx, out.Upstreams); err != nil {
		return nil, err
	}
	if err := p.fillPortStates(ctx, out.Dependents); err != nil {
		return nil, err
	}
	return out, nil
}

// PortLinkKey is the property a switch reports each port's link on, one
// instance per port named as its port table names it (link-state[ge3]): the
// state a path edge's port reads as (#2875).
const PortLinkKey = correlate.LinkKey

// dependentPortsSQL is the ports of component col that a network link leaves
// from, sorted: a rule's component.dependent_ports (#2895).
func dependentPortsSQL(col string) string {
	return `array(select distinct d.provider_port from connection_edge d where d.provider_component_id = ` + col +
		` and d.protocol = '` + connection.ProtocolNetwork + `' and d.provider_port is not null order by d.provider_port)`
}

// PortLinkRule is the shipped event rule on PortLinkKey (#2895): a port with
// a declared dependent going down raises an alarm on the switch about that
// port, which roots the dependent's alarms (ADR-2895).
const PortLinkRule = "port-link-down"

// fillPortStates reads, for each listed edge naming a port, the port's link
// as its upstream last reported it: up, down, or unknown while it reports
// none. A port that is down explains the component plugged into it being
// dark, the way an outlet switched off does (#2875). Both ends of a listed
// edge are already within the caller's read.
func (p *PG) fillPortStates(ctx context.Context, edges []ComponentDependency) error {
	for i := range edges {
		d := &edges[i]
		if d.Port == "" {
			continue
		}
		s, err := p.LatestProperty(ctx, d.UpstreamID, PortLinkKey, d.Port)
		if err != nil {
			return fmt.Errorf("storage: port state of %s on %s: %w", d.Port, d.UpstreamName, err)
		}
		d.PortState = PortStateOf(s)
	}
	return nil
}

// PortStateOf reads a port's link-state sample as a port state: up or down
// as reported, unknown for no sample or any other word. Pure.
func PortStateOf(s *PropertySample) string {
	if s == nil {
		return PortUnknown
	}
	switch s.Value {
	case PortUp, PortDown:
		return s.Value
	}
	return PortUnknown
}

// DeleteComponentDependency removes component's edge of kind to upstream, in
// one transaction with its audit row. The dependent resolves in read then
// update; an upstream outside the caller's read is not found, like the edge.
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
	before, err := scanDependency(tx.QueryRow(ctx, `select `+dependencyCols+dependencyFrom+`
		where d.component_id = $1 and d.upstream_id = $2 and d.kind = $3`, dep.ID, up.ID, kind))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDependencyNotFound
	}
	if err != nil {
		return fmt.Errorf("storage: read component dependency: %w", err)
	}
	if kind == DependencyHost {
		// Its copy in connection_edge goes with it.
		tag, err := tx.Exec(ctx, `delete from component_dependency where id = $1`, before.ID)
		if err != nil {
			return fmt.Errorf("storage: delete component dependency: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrDependencyNotFound // another delete took it first
		}
	} else if err := endConnection(ctx, tx, before.ID); err != nil {
		return err
	}
	if err := recordDependencyEnd(ctx, tx, actorID, before); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete component dependency: %w", err)
	}
	p.rejudgePortRules(ctx, before)
	return nil
}
