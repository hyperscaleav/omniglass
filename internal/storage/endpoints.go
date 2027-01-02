package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
	"github.com/hyperscaleav/omniglass/internal/driver"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Endpoint-layer sentinel errors. An endpoint is not a scope-tree entity of its
// own; it hangs off a component (endpoint.component), so its scope cascades
// through that component (see componentInScope). NotFound doubles as the
// non-disclosing "out of read scope"; Forbidden is readable-but-not-actionable.
var (
	ErrEndpointNotFound  = errors.New("storage: endpoint not found")
	ErrEndpointForbidden = errors.New("storage: action not permitted on this endpoint")
	ErrEndpointExists    = errors.New("storage: endpoint name already exists on this component")
	ErrUnknownTransport  = errors.New("storage: unknown transport")
	// ErrSimAddressTaken refuses a driver attach aimed at a simulated address
	// another component's endpoint on the same outpost already targets (#2557).
	// A refusal is a *SimAddressTakenError wrapping it.
	ErrSimAddressTaken = errors.New("storage: simulated address not available")
	// ErrSimAddressOutOfReach refuses an endpoint aimed at a simulated address a
	// component outside the caller's reach already uses (ADR-4076). A refusal
	// is a *SimAddressOutOfReachError wrapping it.
	ErrSimAddressOutOfReach      = errors.New("storage: simulated address not available to the caller")
	ErrEndpointComponentNotFound = errors.New("storage: endpoint component not found")
	// ErrEndpointComponentOutOfScope refuses a create naming a component the
	// caller may read but not attach an endpoint to (outside endpoint:create).
	// It is only ever returned once the component resolved inside the caller's
	// own component:read; one outside it is ErrEndpointComponentNotFound, the
	// answer a component that does not exist gets (#3022, ADR-1964). It wraps
	// ErrEndpointForbidden, so a check for the generic refusal still holds.
	ErrEndpointComponentOutOfScope = fmt.Errorf("%w: the component is outside the endpoint:create scope", ErrEndpointForbidden)
	ErrEndpointOutpostNotFound     = errors.New("storage: endpoint outpost not found")
	// ErrEndpointPatchInvalid refuses an edit naming the field: a value the
	// driver's declared inputs refuse, an undeclared input, a transport the
	// driver does not speak, or a raw target on a driver-attached endpoint.
	ErrEndpointPatchInvalid = errors.New("storage: endpoint patch invalid")
	// ErrEndpointParamsInvalid refuses a bare endpoint's create or edit whose
	// params carry a value its transport cannot use: a missing or wrong target
	// on a dialed endpoint (#1187), host or port keys instead of target, a
	// timeout that is not a positive Go duration string, a count on icmp that is
	// not a non-negative integer, an invalid tls-mode on tls/https/wss, or an
	// invalid listen-port on udp; naming the field.
	ErrEndpointParamsInvalid = errors.New("storage: endpoint params invalid")
)

// checkBareParams reads what a bare endpoint's params hand its transport's
// dialer with meaning, refusing a value it cannot use: the target an outpost
// dials (required of every dialed transport when params are present, #1187),
// a timeout that is not a positive Go duration string, a count on an icmp endpoint
// that is not a non-negative integer, and the mode of an endpoint over the tls
// handshake (tls #1035, https #902), which a driver-attached one has checked
// as an input instead.
func checkBareParams(transportName string, params []byte) error {
	if transport.IsDialed(transportName) && len(params) > 0 {
		if err := checkTarget(transportName, params); err != nil {
			return err
		}
	}
	if len(params) == 0 {
		return nil
	}
	var p map[string]any
	if err := json.Unmarshal(params, &p); err != nil {
		return nil // params are passed through as given; their shape is not this check's
	}
	if transportName == "udp" {
		// udp dials no target, but the outpost parses its timeout as any probe's.
		if err := checkTimeout(p); err != nil {
			return err
		}
		return checkListenPort(p)
	}
	if transport.IsDialed(transportName) {
		if err := checkTimeout(p); err != nil {
			return err
		}
		if transportName == "icmp" {
			if err := checkCount(params); err != nil {
				return err
			}
		}
	}
	if !transport.UsesTLS(transportName) {
		return nil
	}
	raw, ok := p[driver.TLSModeInput]
	if !ok {
		return nil
	}
	mode, isString := raw.(string)
	if _, err := driver.ParseTLSMode(mode); err != nil || !isString {
		return fmt.Errorf("params.%s must be one of %s, and %v is not", driver.TLSModeInput, strings.Join(driver.TLSModes(), ", "), raw)
	}
	return nil
}

// checkTimeout refuses a bare endpoint's params whose timeout value is not a
// positive Go duration string (the outpost calls time.ParseDuration on it at
// probe time; a bad value would skip the task forever), the same rule a
// driver-attached endpoint's timeout input is held to.
func checkTimeout(p map[string]any) error {
	raw, ok := p["timeout"]
	if !ok {
		return nil
	}
	s, isString := raw.(string)
	if !isString {
		return fmt.Errorf("params.timeout must be a duration string (e.g. \"2s\"), and %v is not", raw)
	}
	if d, err := time.ParseDuration(s); err != nil || d <= 0 {
		return fmt.Errorf("params.timeout must be a positive duration string (e.g. \"2s\"), and %q is not", s)
	}
	return nil
}

// checkCount refuses a bare icmp endpoint's params whose count value is not a
// non-negative integer literal (the outpost unmarshals it into an int, which
// takes no other spelling: 3.0 or 1e1 faults the parse as 1.5 or -1 would, and
// the task would skip forever). The literal is read as written, not as a float.
func checkCount(params []byte) error {
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.UseNumber()
	var p map[string]any
	if err := dec.Decode(&p); err != nil {
		return nil // params are passed through as given; their shape is not this check's
	}
	raw, ok := p["count"]
	if !ok {
		return nil
	}
	n, isNumber := raw.(json.Number)
	if !isNumber {
		return fmt.Errorf("params.count must be a non-negative integer, and %v is not", raw)
	}
	if v, err := strconv.ParseInt(n.String(), 10, 0); err != nil || v < 0 {
		return fmt.Errorf("params.count must be a non-negative integer, and %s is not", n)
	}
	return nil
}

// portOptional is the dialed transports whose target may omit the port: icmp
// dials none and snmp defaults to 161.
var portOptional = map[string]bool{"icmp": true, "snmp": true}

// checkTarget refuses a dialed endpoint's params that carry no target the
// outpost can dial (#1187): the outpost reads the one `target` key as host[:port]
// and skips a task whose target is empty, forever, so the endpoint's
// reachability would never read. A create with params left out is held to it
// as {}, and an edit that carries none is held to the stored params; a host or port key is the likely mistake, and
// the message names the key to use instead. The target needs a port on every
// transport the outpost dials by host:port with no default: icmp dials no port,
// and snmp falls back to 161 (collection/snmp.go), so those two take a bare host.
// A bare host on any other transport would dial nothing and read down forever.
func checkTarget(transportName string, params []byte) error {
	var p map[string]any
	if err := json.Unmarshal(params, &p); err != nil {
		return fmt.Errorf("params must be a JSON object holding a %s", targetParam)
	}
	for _, k := range []string{"host", "port"} {
		if _, ok := p[k]; ok {
			return fmt.Errorf("params.%s is not a key: set params.%s as host[:port], the address the outpost dials", k, targetParam)
		}
	}
	raw, present := p[targetParam]
	target, isString := raw.(string)
	if present && !isString {
		return fmt.Errorf("params.%s must be a string, host:port, and %v is not", targetParam, raw)
	}
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("params.%s is required: the address the outpost dials, as host[:port]", targetParam)
	}
	if !portOptional[transportName] {
		if _, port, err := net.SplitHostPort(target); err != nil || port == "" {
			return fmt.Errorf("params.%s must be host:port on %s, and %q is not (did you omit the port?)", targetParam, transportName, target)
		}
	}
	return nil
}

// namesTarget reports whether params carry a non-blank string target, the
// least a dialed endpoint's probe needs to be dialed at all.
func namesTarget(params []byte) bool {
	var p map[string]any
	if err := json.Unmarshal(params, &p); err != nil {
		return false
	}
	target, ok := p[targetParam].(string)
	return ok && strings.TrimSpace(target) != ""
}

// targetParam is the params key the outpost reads a dialed endpoint's address
// from (endpointParams.Target in internal/outpost).
const targetParam = "target"

// checkListenPort refuses a bare udp endpoint's listen port the outpost could
// not bind (#1037), through the one reading the outpost itself uses.
func checkListenPort(p map[string]any) error {
	raw, ok := p[driver.ListenPortInput]
	if !ok {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return fmt.Errorf("params.%s: %w", driver.ListenPortInput, err)
	}
	if _, err := driver.ParseListenPort(b); err != nil {
		return fmt.Errorf("params.%s must be a port, 1 to 65535, and %v is not", driver.ListenPortInput, raw)
	}
	return nil
}

// Endpoint is a named, placement-bound connection: Transport names the wire it
// speaks over (a code-registry fact, internal/transport, ADR-0073), Component
// is the owner (nil for a server-hosted endpoint), Outpost is the server-assigned
// placement (nil until assigned), Params is the address/target jsonb. ID is the
// surrogate primary key (a uuidv7); Name is the friendly address, unique within
// the owning component.
type Endpoint struct {
	ID          string
	Name        string
	Label       string // the friendly string an operator reads; empty falls back to Name
	Transport   string
	Component   *string
	ComponentID *string
	// Outpost and OutpostID name the outpost the endpoint is placed on, nil when
	// it has none: the server collects it then (#3513).
	Outpost   *string
	OutpostID *string
	// PinnedToServer is true when the endpoint is held by the server on
	// purpose, so it stays the server's however placement later resolves.
	PinnedToServer bool
	Params         []byte
	// Driver and DriverID record the attachment that authored this endpoint
	// (#813): nil for a bare probe endpoint. Inputs is the effective input set
	// supplied at attach, defaults baked, each secret input as the secret's id
	// (#820). Secrets names those secrets; ShownInputs is what a person reads.
	Driver   *string
	DriverID *string
	Inputs   []byte
	// OutOfBand marks a management path to the device (a BMC, a management
	// port) that answers through a reboot of it (#1648): a reboot's hold
	// leaves its gate open, a power command on the outlet feeding the
	// device closes it.
	OutOfBand bool
	CreatedAt time.Time
	UpdatedAt time.Time
	// Placement is the effective collector and where it came from (the pin,
	// else the bindings, #3514); set by the reads that carry it. Outpost and
	// OutpostID above stay the pin.
	// It is a read, not the endpoint's own state, so audit images leave it out.
	Placement *Placement `json:"-"`
	// Secrets is each secret input with the secret it holds, set by the reads
	// (attachEndpointSecrets).
	Secrets []EndpointSecret `json:",omitempty"`
}

// EndpointSpec is the create input. The endpoint is transport-named: its name
// is DERIVED from the transport it speaks, unique within the owning component,
// never operator-typed. The id is server-generated. Transport must name a
// registry entry (internal/transport); an unknown one refuses at write.
//
// Which makes Label the ONE operator-typed identity string an endpoint has, and
// the reason it is here rather than only on the patch: on a component with three
// `ssh` endpoints the names collide by construction, so an endpoint that could
// only be labelled by a following call is one an operator cannot tell apart at
// the moment they make it (D2, #613).
type EndpointSpec struct {
	Transport string
	Label     string
	Component *string
	Outpost   *string
	// Server pins the endpoint to the server (#3513): it is collected there on
	// purpose. It cannot be set with Outpost.
	Server bool
	Params []byte
	// Driver switches the create into an attach (#813): the transport comes
	// from the driver's spec (setting both refuses), Inputs must satisfy the
	// spec's declared inputs, and the spec's functions derive the endpoint's
	// tasks in the same transaction.
	Driver *string
	Inputs map[string]string
	// OutOfBand marks the endpoint a management path (#1648).
	OutOfBand bool
	// SecretRead, SecretBind and SecretAdmin fence the attach's secret-reference
	// resolution to what the CALLER may bind: a reference resolves only to a
	// secret in the read scope (else it reads as absent), binds only one in the
	// bind scope (else forbidden), and an admin-sensitive one only where the
	// bind is held at the admin tier. Without them a bare-name lookup would let an operator bind
	// (and the worklist deliver) any tenant's credential; the API tier fills
	// them from secret:read and secret:bind (#2047).
	SecretRead, SecretBind, SecretAdmin scope.Set
	// ComponentRead is the caller's component:read. It grants nothing: it only
	// picks the refusal for a Component outside the create scope, a named 403
	// when the caller may read it and the not-found a missing one gets when it
	// may not (#3022). The zero value reads nothing, so it discloses nothing.
	ComponentRead scope.Set
	// SimulationUpdate is the caller's simulation:update, which decides with the
	// create scope what simulated address the endpoint may be aimed at (simReach).
	SimulationUpdate scope.Set
	// Choice decides which outposts the caller may name as Outpost.
	Choice OutpostChoice
	// SimAddressPlanned says the simulated address was picked as a free one, so
	// the create is refused when another component uses it by the time it lands.
	SimAddressPlanned bool
}

// EndpointPatch is the update input: nil fields unchanged. Type and component
// rebind are deferred (they cross the adapter kind and the scope boundary),
// mirroring the component tier's deferred reparent; the operationally useful
// Outpost (re)assignment and Params retarget move here.
type EndpointPatch struct {
	Outpost *string
	// Server pins the endpoint to the server when true (#3513), and clears a
	// pin when false (the endpoint is then unplaced). It cannot be true with
	// Outpost.
	Server *bool
	Params []byte
	// Label follows the platform's patch convention: nil leaves it alone, an
	// empty string clears it. It is the only identity field an operator may
	// move here, and moving it moves nothing else: the name stays derived.
	Label *string
	// Inputs patches a driver-attached endpoint's inputs in place (#1061):
	// the host, the port, the attached secret references, any declared
	// input. Merged over the stored ones and validated against the driver.
	Inputs map[string]string
	// Transport restates the transport; a driver-attached endpoint takes
	// only a transport its driver speaks.
	Transport *string
	// OutOfBand re-marks the endpoint a management path, or not (#1648).
	OutOfBand *bool
	// SecretRead, SecretBind and SecretAdmin are the caller's secret scopes: an edit re-resolves every attached secret under them, so it
	// cannot send a credential the caller may not bind to a new address.
	SecretRead, SecretBind, SecretAdmin scope.Set
	// SimulationUpdate is the caller's simulation:update, as on EndpointSpec.
	SimulationUpdate scope.Set
	// Choice decides which outposts the caller may name as Outpost. The one the
	// endpoint is pinned to already is no new choice.
	Choice OutpostChoice
}

// endpointCols is the bare select list (scan order), for the un-aliased
// insert/update RETURNING and the by-id load; endpointColsJoin is the same
// list aliased to `i` for the scoped join over the component table.
// The two arcs store primary keys (component.id, outpost.user_id), so each is
// selected alongside a scalar subquery for the owner's current name: the id is
// what the row points at, the name is what an operator reads and types. The
// subquery form works identically in a plain select and in a RETURNING list, so
// the insert and update paths need no join. Both derived columns are aliased,
// since an unaliased `... c.name ...` would emit a second output column called
// `name` and make `order by name` ambiguous.
const (
	endpointCols = `id, name, coalesce(label, ''), transport,
		(select c.name from component c where c.id = endpoint.component) as component_name, component,
		(select n.name from outpost n where n.user_id = endpoint.outpost_id) as outpost_name_ref, outpost_id,
		pinned_to_server,
		params,
		(select d.name from driver d where d.id = endpoint.driver_id) as driver_name, driver_id, inputs,
		out_of_band, created_at, updated_at`
	endpointColsJoin = `i.id, i.name, coalesce(i.label, ''), i.transport,
		(select c2.name from component c2 where c2.id = i.component) as component_name, i.component,
		(select n.name from outpost n where n.user_id = i.outpost_id) as outpost_name_ref, i.outpost_id,
		i.pinned_to_server,
		i.params,
		(select d2.name from driver d2 where d2.id = i.driver_id) as driver_name, i.driver_id, i.inputs,
		i.out_of_band, i.created_at, i.updated_at`
)

// endpointPlacementCols is the effective placement of the endpoint aliased i,
// read from the endpoint_placement row aliased pl, so a list reads its
// placements in the same statement (#3514). Scan order: outpost id, outpost
// name, source kind, source id, source name, source label.
const endpointPlacementCols = `pl.outpost_id::text,
		(select n.name from outpost n where n.user_id = pl.outpost_id),
		pl.source_kind, coalesce(pl.source_component_id, pl.source_location_id)::text,
		coalesce((select sc.name from component sc where sc.id = pl.source_component_id),
			(select sl.name from location sl where sl.id = pl.source_location_id), ''),
		coalesce((select coalesce(nullif(btrim(sc.label), ''), sc.name) from component sc where sc.id = pl.source_component_id),
			(select coalesce(nullif(btrim(sl.label), ''), sl.name) from location sl where sl.id = pl.source_location_id), '')`

func scanEndpoint(row pgx.Row) (*Endpoint, error) {
	var it Endpoint
	if err := row.Scan(&it.ID, &it.Name, &it.Label, &it.Transport, &it.Component, &it.ComponentID, &it.Outpost, &it.OutpostID, &it.PinnedToServer, &it.Params, &it.Driver, &it.DriverID, &it.Inputs, &it.OutOfBand, &it.CreatedAt, &it.UpdatedAt); err != nil {
		return nil, err
	}
	return &it, nil
}

// componentInScope reports whether an endpoint/task owning componentID is
// inside a component-tier scope, the cascade both entities share: an all scope
// always holds; a nil owner (a server-hosted endpoint with no component) is in
// scope ONLY for an all scope (there is no component to cascade through, so a
// component-scoped operator cannot reach it); otherwise the component's row is
// checked against the scope subtree via inScopeTree on the component table.
// Takes the id directly, not the name endpointCols also projects for display
// (Endpoint.Component): the two are read off the same endpoint.component
// column in one query, so passing the id here needs no lookup at all, and
// resolving from the name instead would risk landing on a different row
// sharing it once #627 lands.
func componentInScope(ctx context.Context, q querier, componentID *string, set scope.Set) (bool, error) {
	if set.All {
		return true, nil
	}
	if componentID == nil {
		return false, nil
	}
	return inScopeTree(ctx, q, componentTable, *componentID, set)
}

// endpointComponentID resolves an endpoint create's component reference
// (uuid-or-name, ADR-0062) through resolveCreateParentRef, the three-way split
// every parent a write names takes (ADR-1964), applied to the component the
// endpoint hangs off (#3022): under the create scope first, with ambiguity
// judged there (ruling 2, #627), and only on refusal under the caller's
// component:read to pick the refusal. A component that does not exist and one
// outside read are the one ErrEndpointComponentNotFound; one the caller may
// read but not attach to is ErrEndpointComponentOutOfScope. A nil reference
// stays nil (a server-hosted endpoint owns no component).
func endpointComponentID(ctx context.Context, q querier, ref *string, read, create scope.Set) (*string, error) {
	if ref == nil {
		return nil, nil
	}
	c, err := resolveCreateParentRef(ctx, q, componentConfig, *ref, "endpoint", read, create)
	switch {
	case errors.Is(err, ErrComponentNotFound):
		return nil, ErrEndpointComponentNotFound
	case errors.Is(err, ErrComponentForbidden):
		return nil, ErrEndpointComponentOutOfScope
	case err != nil:
		return nil, err
	}
	return &c.ID, nil
}

// loadEndpoint reads one endpoint by id with no scope check; callers layer
// scope on top (via componentInScope).
func (p *PG) loadEndpoint(ctx context.Context, q querier, id string) (*Endpoint, error) {
	it, err := scanEndpoint(q.QueryRow(ctx, `select `+endpointCols+` from endpoint where id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEndpointNotFound
	} else if err != nil {
		return nil, fmt.Errorf("storage: load endpoint %q: %w", id, err)
	}
	if err := attachEndpointPlacements(ctx, q, it); err != nil {
		return nil, err
	}
	if err := p.attachEndpointSecrets(ctx, q, it); err != nil {
		return nil, err
	}
	return it, nil
}

// ListEndpoints returns the endpoints whose owning component is in the caller's
// read scope, ordered by the label an operator reads with the unlabelled last
// and the derived name breaking ties (D4, #613); both arms order the same way. A component-scoped read (the cascade) expands the
// component subtree and matches endpoints joined onto it; an all read returns
// every endpoint (including component-less ones); an empty scope returns none.
func (p *PG) ListEndpoints(ctx context.Context, read scope.Set) ([]Endpoint, error) {
	if read.Empty() {
		return nil, nil
	}
	var (
		rows pgx.Rows
		err  error
	)
	if read.All {
		rows, err = p.pool.Query(ctx, `select `+endpointColsJoin+`, `+endpointPlacementCols+` from endpoint i
			join endpoint_placement pl on pl.endpoint_id = i.id
			order by i.label nulls last, i.name`)
	} else {
		// The component tier's read filter (read never excludes a root), so the
		// component subtree, the self roots, and the components placed under a
		// location grant's root (#2687) match as they do on the component list,
		// joined onto endpoint by its owning component; a component-less
		// endpoint has no join match and stays hidden outside an all scope.
		f := newReadFilter(componentTable, read, 1)
		if f.With == "" {
			return nil, nil // every scope root is malformed: nothing is in scope
		}
		rows, err = p.pool.Query(ctx, f.With+`
			select `+endpointColsJoin+`, `+endpointPlacementCols+` from endpoint i
			join component c on c.id = i.component
			join endpoint_placement pl on pl.endpoint_id = i.id
			where `+f.Pred("c.id")+`
			order by i.label nulls last, i.name`, f.Args...)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: list endpoints: %w", err)
	}
	defer rows.Close()
	var out []Endpoint
	for rows.Next() {
		var it Endpoint
		var pl Placement
		if err := rows.Scan(&it.ID, &it.Name, &it.Label, &it.Transport, &it.Component, &it.ComponentID, &it.Outpost, &it.OutpostID, &it.PinnedToServer, &it.Params, &it.Driver, &it.DriverID, &it.Inputs, &it.OutOfBand, &it.CreatedAt, &it.UpdatedAt,
			&pl.OutpostID, &pl.Outpost, &pl.SourceKind, &pl.SourceID, &pl.SourceName, &pl.SourceLabel); err != nil {
			return nil, fmt.Errorf("storage: scan endpoint: %w", err)
		}
		it.Placement = &pl
		out = append(out, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	its := make([]*Endpoint, len(out))
	for i := range out {
		its[i] = &out[i]
	}
	return out, p.attachEndpointSecrets(ctx, p.pool, its...)
}

// GetEndpoint resolves an endpoint by reference (its uuid, or
// `<component>/<endpoint name>`, #1133) within the caller's read scope; absent
// or out of scope is the same non-disclosing ErrEndpointNotFound.
func (p *PG) GetEndpoint(ctx context.Context, ref string, read scope.Set) (*Endpoint, error) {
	id, err := endpointIDByRef(ctx, p.pool, ref, read)
	if err != nil {
		return nil, err
	}
	it, err := p.loadEndpoint(ctx, p.pool, id)
	if err != nil {
		return nil, err
	}
	in, err := componentInScope(ctx, p.pool, it.ComponentID, read)
	if err != nil {
		return nil, err
	}
	if !in {
		return nil, ErrEndpointNotFound
	}
	return it, nil
}

// CreateEndpoint inserts an endpoint owned by an optional component, placed on
// an optional outpost, writing the audit row in the same transaction. The create
// scope is checked against the owning component (the cascade): a component-less
// endpoint requires an all create scope; a component-bound one requires that
// component in the create scope. A component that is missing or outside
// spec.ComponentRead is ErrEndpointComponentNotFound (one 422 for both), and a
// readable one outside create is ErrEndpointComponentOutOfScope (a 403), the
// three-way split of endpointComponentID (#3022, ADR-1964).
//
// It is retried whole on a deadlock abort (retryDeadlock), as CreatePlan is: the
// two can take the simulated address lock and an event rule's row in turn.
func (p *PG) CreateEndpoint(ctx context.Context, actorID string, spec EndpointSpec, create scope.Set) (*Endpoint, error) {
	return retryDeadlock(ctx, func() (*Endpoint, error) { return p.createEndpointOnce(ctx, actorID, spec, create) })
}

func (p *PG) createEndpointOnce(ctx context.Context, actorID string, spec EndpointSpec, create scope.Set) (*Endpoint, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create endpoint: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	it, err := p.createEndpointTx(ctx, tx, actorID, spec, create)
	if err != nil {
		return nil, err
	}
	if err := commitWrite(ctx, tx); err != nil {
		return nil, fmt.Errorf("storage: commit create endpoint: %w", err)
	}
	return it, nil
}

// createEndpointTx is CreateEndpoint inside a transaction the caller owns, so a composite write (adding
// a simulated system) can create it alongside the rest and commit once.
func (p *PG) createEndpointTx(ctx context.Context, tx pgx.Tx, actorID string, spec EndpointSpec, create scope.Set) (*Endpoint, error) {

	// Resolved once, via endpointComponentID (uuid-or-name, ADR-0062,
	// resolved inside create scope per ruling 2, #627), and reused for the
	// insert's FK value: the old code resolved spec.Component a second time
	// here, via its own inline `select id from component where name = $1`,
	// which is exactly the shape that raises SQLSTATE 21000 the moment two
	// components share a name. No separate inScopeTree check follows:
	// endpointComponentID already refused a component outside create scope
	// (as the component's own not-found sentinel, never surfacing an
	// out-of-scope uuid), so a resolved non-nil componentID is always
	// in-scope by construction.
	componentID, err := endpointComponentID(ctx, tx, spec.Component, spec.ComponentRead, create)
	if err != nil {
		return nil, err
	}
	if componentID == nil && !create.All {
		return nil, ErrEndpointForbidden
	}

	// A driver reference switches the create into an attach (#813): the spec
	// derives the transport, the params, and (after the insert) the tasks.
	var plan *attachPlan
	if spec.Driver != nil {
		plan, err = p.resolveAttach(ctx, tx, spec, placeOfComponent(componentID))
		if err != nil {
			return nil, err
		}
		spec.Transport = plan.transport
		spec.Params = plan.params
	}

	params := spec.Params
	if len(params) == 0 {
		params = []byte("{}")
	}
	inputs := []byte("{}")
	var driverID *string
	if plan != nil {
		inputs = plan.inputs
		driverID = &plan.driverID
	}
	outpostID, err := chooseOutpost(ctx, tx, spec.Outpost, nil, spec.Choice)
	if err != nil {
		return nil, err
	}
	if spec.Server && outpostID != nil {
		return nil, fmt.Errorf("%w: outpost: an endpoint is on an outpost or on the server, not both", ErrEndpointParamsInvalid)
	}
	// The transport is a code-registry fact, so an unknown one refuses here,
	// at write, rather than surfacing as a null FK the way the retired
	// interface_type lookup used to.
	if _, ok := transport.ByName(spec.Transport); !ok {
		return nil, ErrUnknownTransport
	}
	if plan == nil {
		// The params as given, not the {} left out ones are stored as; left out,
		// a dialed endpoint is held to the check as {}, which names no target (#1886).
		checked := spec.Params
		if len(checked) == 0 && transport.IsDialed(spec.Transport) {
			checked = []byte("{}")
		}
		if err := checkBareParams(spec.Transport, checked); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrEndpointParamsInvalid, err)
		}
	}
	// A push endpoint (#1024, ADR-1024) is hosted by the server: nothing is
	// dialed, so it takes no outpost and no address, and it posts as one
	// component, which it must name.
	push := transport.IsPush(spec.Transport)
	if push {
		switch {
		case outpostID != nil || spec.Server:
			return nil, fmt.Errorf("%w: outpost: a %s endpoint is hosted by the server, so it takes no outpost and no pin", ErrEndpointParamsInvalid, spec.Transport)
		case componentID == nil:
			return nil, fmt.Errorf("%w: component: a %s endpoint lands what it is sent on one component; name it", ErrEndpointParamsInvalid, spec.Transport)
		case plan == nil && string(params) != "{}" && string(params) != "null":
			return nil, fmt.Errorf("%w: params: a %s endpoint dials nothing, so it takes no params", ErrEndpointParamsInvalid, spec.Transport)
		}
	}
	// Reach is checked before the claim, so an address out of reach gets one
	// answer.
	if err := checkSimAddressSpelling(params); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEndpointParamsInvalid, err)
	}
	if err := checkSimAddressReach(ctx, tx, componentID, params, simReach{endpoints: create, simulations: spec.SimulationUpdate, planned: spec.SimAddressPlanned}); err != nil {
		return nil, err
	}
	if plan != nil {
		// The claim is on the outpost the endpoint will land on: its own, or
		// the one its bindings give it (#3514). The server makes no claim.
		landing := outpostID
		if landing == nil && !spec.Server {
			var err error
			if landing, err = bindingCollector(ctx, tx, componentID, driverID); err != nil {
				return nil, err
			}
		}
		if landing != nil {
			if err := claimSimAddress(ctx, tx, *landing, componentID, params); err != nil {
				return nil, err
			}
		}
	}
	it, err := scanEndpoint(tx.QueryRow(ctx, `
		insert into endpoint (name, transport, component, outpost_id, params, label, driver_id, inputs, out_of_band, pinned_to_server)
		values ($1, $1, $2, $3, $4, $5, $6, $7, $8, $9)
		returning `+endpointCols,
		spec.Transport, componentID, outpostID, params, labelOrNull(spec.Label), driverID, inputs, spec.OutOfBand, spec.Server))
	if err != nil {
		return nil, mapEndpointWriteErr(err)
	}
	// The endpoint is transport-named: its name IS its transport (unique per
	// component). Deriving the reachability poll task here, the outpost's unit of work
	// over this connection, makes task a derived artifact, never operator-authored.
	// A push endpoint has nothing to dial, so no reachability task; its token
	// is minted instead, a secret on its component.
	if push {
		if err := p.mintWebhookToken(ctx, tx, actorID, it.ID, *componentID); err != nil {
			return nil, err
		}
	} else if err := deriveReachabilityTask(ctx, tx, it.ID); err != nil {
		return nil, err
	}
	// An attach also derives the spec's functions: a poll task per poll
	// function, a standing listen task per listener, lanes baked.
	if plan != nil {
		if err := deriveDriverTasks(ctx, tx, it.ID, plan); err != nil {
			return nil, err
		}
	}
	if err := p.attachEndpointSecrets(ctx, tx, it); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "endpoint", it.ID, nil, it.auditImage()); err != nil {
		return nil, err
	}
	// The endpoint brings in the event rules bound to its transport (#3249):
	// each evaluates the component's newest sample on the instance the endpoint
	// names now, as a product swap's rebind does, since a value that already
	// stands there and never changes again would mark nothing on landing
	// (dueMarkOnChangeSQL). The rule rows, then the series and health locks
	// the evaluation takes, the order a sample's evaluation takes them in.
	if componentID != nil {
		rs, err := lockEndpointReselect(ctx, tx, *componentID, it.Transport)
		if err != nil {
			return nil, err
		}
		if err := p.applyReselect(ctx, tx, actorID, rs, *componentID); err != nil {
			return nil, err
		}
	}
	if err := notifyWorklistChanged(ctx, tx, it.ID); err != nil {
		return nil, err
	}
	if err := attachEndpointPlacements(ctx, tx, it); err != nil {
		return nil, err
	}
	return it, nil
}

// UpdateEndpoint patches an endpoint's outpost placement, params, label, or (on a
// driver-attached endpoint, #1061) its inputs in place, with the read-then-action
// scope split (both evaluated against the owning component)
// and in-transaction audit. Type and component rebind are deferred, and the name
// is not patchable at all: it is derived from the type, so the label is the only
// identity string this route moves.
func (p *PG) UpdateEndpoint(ctx context.Context, actorID, ref string, patch EndpointPatch, read, action scope.Set) (*Endpoint, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update endpoint: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// An edit that sets or clears a pin changes where the endpoint is
	// collected, so it serializes with every other placement write (#3514).
	if patch.Outpost != nil || patch.Server != nil {
		if err := lockPlacementWrite(ctx, tx); err != nil {
			return nil, err
		}
	}

	before, err := p.resolveEndpointScoped(ctx, tx, ref, read, action)
	if err != nil {
		return nil, err
	}
	// Lock the row before reading what an edit merges over: two concurrent
	// edits (one the host, one the port) must not each merge over the same
	// stale inputs and lose one. FOR NO KEY UPDATE does not conflict with a
	// driver update's FOR KEY SHARE re-derive (#823).
	if _, err := tx.Exec(ctx, `select 1 from endpoint where id = $1 for no key update`, before.ID); err != nil {
		return nil, fmt.Errorf("storage: lock endpoint %q: %w", before.ID, err)
	}
	if before, err = p.loadEndpoint(ctx, tx, before.ID); err != nil {
		return nil, err
	}
	// A driver-attached endpoint's params are DERIVED from its inputs (its host
	// and port), and its credential rides the worklist to the placed outpost. Its
	// address therefore edits through its inputs (#1061), and an address edit or
	// an outpost move re-resolves every attached secret under the editor's own scope,
	// so an edit cannot send a credential its editor could not use to a new
	// address or outpost; a raw target patch on it refuses.
	// An empty outpost clears the endpoint's own pin (the label's convention:
	// an empty string clears), so it follows its bindings again (#3514).
	clearPin := patch.Outpost != nil && *patch.Outpost == ""
	var outpostID *string
	if !clearPin {
		var err error
		if outpostID, err = chooseOutpost(ctx, tx, patch.Outpost, before.OutpostID, patch.Choice); err != nil {
			return nil, err
		}
	}
	toServer := patch.Server != nil && *patch.Server
	// The server pin comes off with pinned_to_server false: the endpoint then
	// follows its bindings too.
	serverPinCleared := patch.Server != nil && !toServer && before.PinnedToServer
	// A change of collector sends the attached credential to a new place: an
	// outpost, the server from an outpost (#3513), or whatever the bindings
	// give once a pin comes off. It is judged on the collector the endpoint
	// resolves to before and after, not on the pin alone, so an endpoint that
	// inherits its outpost is guarded the same as one pinned to it (#3514).
	if toServer && clearPin {
		return nil, fmt.Errorf("%w: outpost: an endpoint cannot be pinned to the server and have its pin cleared in one edit", ErrEndpointPatchInvalid)
	}
	pinChanges := outpostID != nil || toServer || clearPin || serverPinCleared
	var currentCollector *string
	if before.Placement != nil {
		currentCollector = before.Placement.OutpostID
	} else {
		currentCollector = before.OutpostID
	}
	landingCollector := currentCollector
	if pinChanges {
		switch {
		case outpostID != nil:
			landingCollector = outpostID
		case toServer:
			landingCollector = nil
		default:
			var err error
			if landingCollector, err = bindingCollector(ctx, tx, before.ComponentID, before.DriverID); err != nil {
				return nil, err
			}
		}
	}
	collectorChanged := pinChanges && !sameOptional(currentCollector, landingCollector)
	params, inputs, err := p.patchedConnection(ctx, tx, before, patch, collectorChanged)
	if err != nil {
		return nil, err
	}
	// The placement an edit sets (#3513): an outpost, which takes any pin off,
	// the server pin, which leaves no outpost, or a cleared pin, which leaves
	// the endpoint unplaced (the server collects it while server collection is
	// on, and no one does when it is off). moved says the edit changes the
	// endpoint's outpost at all.
	if toServer && outpostID != nil {
		return nil, fmt.Errorf("%w: outpost: an endpoint is on an outpost or on the server, not both", ErrEndpointPatchInvalid)
	}
	if transport.IsPush(before.Transport) && (outpostID != nil || toServer) {
		return nil, fmt.Errorf("%w: outpost: a %s endpoint is hosted by the server, so it takes no outpost and no pin", ErrEndpointPatchInvalid, before.Transport)
	}
	moved := outpostID != nil || toServer || clearPin
	pinned := before.PinnedToServer
	switch {
	case patch.Server != nil:
		pinned = toServer
	case outpostID != nil || clearPin:
		pinned = false
	}
	// An edit that leaves the address alone aims the endpoint at nothing new.
	if err := checkSimAddressSpelling(params); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEndpointPatchInvalid, err)
	}
	if params != nil && simulatedHost(params) != simulatedHost(before.Params) {
		if err := checkSimAddressReach(ctx, tx, before.ComponentID, params, simReach{endpoints: action, simulations: patch.SimulationUpdate}); err != nil {
			return nil, err
		}
	}
	// An edit that moves a driver attach onto a simulated address another
	// component's attach holds on the landing outpost is refused as a create
	// would be (#2557): the address it lands on is the edited params' target,
	// or the stored one when only the collector moves. It is the collector
	// changing that triggers the claim, however the edit changes it (a new
	// pin, or a pin that comes off and lets the bindings decide), and an
	// address edit on the collector it already has.
	if before.DriverID != nil && (params != nil || collectorChanged) {
		landing := landingCollector
		claim := params
		if claim == nil {
			claim = before.Params
		}
		if landing != nil {
			if err := claimSimAddress(ctx, tx, *landing, before.ComponentID, claim); err != nil {
				return nil, err
			}
		}
	}
	// Both collectors hear an edit that moves the endpoint: the one it leaves
	// (announced as placed now) and the one it lands on (after the update).
	if moved || serverPinCleared {
		if err := notifyWorklistChanged(ctx, tx, before.ID); err != nil {
			return nil, err
		}
	}
	setLabel, labelVal := labelPatch(patch.Label)
	after, err := scanEndpoint(tx.QueryRow(ctx, `
		update endpoint set
			outpost_id = case when $8::boolean then $2 else outpost_id end,
			pinned_to_server = $9,
			params    = coalesce($3, params),
			inputs    = coalesce($6, inputs),
			label     = case when $5::boolean then $4 else label end,
			out_of_band = coalesce($7, out_of_band),
			updated_at = now()
		where id = $1
		returning `+endpointCols,
		before.ID, outpostID, nullableJSON(params), labelVal, setLabel, nullableJSON(inputs), patch.OutOfBand, moved, pinned))
	if err != nil {
		return nil, mapEndpointWriteErr(err)
	}
	// An edited driver-attached endpoint re-derives its tasks in this
	// transaction, through the one derivation the driver update uses (#823).
	if before.DriverID != nil && (inputs != nil || patch.Transport != nil) {
		if err := p.rederiveAttached(ctx, tx, *before.DriverID, before.ID); err != nil {
			return nil, err
		}
	}
	if err := p.attachEndpointSecrets(ctx, tx, after); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "endpoint", after.ID, before.auditImage(), after.auditImage()); err != nil {
		return nil, err
	}
	if err := notifyWorklistChanged(ctx, tx, after.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update endpoint: %w", err)
	}
	if err := attachEndpointPlacements(ctx, p.pool, after); err != nil {
		return nil, err
	}
	return after, nil
}

// patchedConnection computes an edit's new params and inputs (nil for
// unchanged). A bare endpoint takes params as given and refuses inputs. A
// driver-attached one (#1061) takes its inputs in place, merged over the
// stored ones and re-resolved against the driver's declared inputs under
// the caller's secret scope, its target derived from them; a params patch
// on it may set only the timeout, and a transport only the one its driver
// speaks.
func (p *PG) patchedConnection(ctx context.Context, tx pgx.Tx, before *Endpoint, patch EndpointPatch, collectorChanged bool) (params, inputs []byte, err error) {
	if before.DriverID == nil {
		if len(patch.Inputs) > 0 {
			return nil, nil, fmt.Errorf("%w: inputs: a bare endpoint has no driver inputs; set its params", ErrEndpointPatchInvalid)
		}
		if patch.Transport != nil && *patch.Transport != before.Transport {
			return nil, nil, fmt.Errorf("%w: transport: an endpoint is named by its transport, which is fixed", ErrEndpointPatchInvalid)
		}
		if err := checkBareParams(before.Transport, patch.Params); err != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrEndpointPatchInvalid, err)
		}
		// An edit that brings no params leaves the stored ones, so it is held to
		// them: it may not leave a dialed endpoint with no target (#1886).
		if len(patch.Params) == 0 && transport.IsDialed(before.Transport) && !namesTarget(before.Params) {
			if err := checkTarget(before.Transport, before.Params); err != nil {
				return nil, nil, fmt.Errorf("%w: %v", ErrEndpointPatchInvalid, err)
			}
		}
		return patch.Params, nil, nil
	}
	d, err := loadDriverRef(ctx, tx, *before.DriverID)
	if err != nil {
		return nil, nil, err
	}
	sp, err := driver.Parse(d.Spec)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: stored spec for driver %q does not parse: %w", d.Name, err)
	}
	if patch.Transport != nil && *patch.Transport != before.Transport {
		return nil, nil, fmt.Errorf("%w: transport: the endpoint speaks %s, the one transport driver %q declares", ErrEndpointPatchInvalid, before.Transport, d.Name)
	}
	var current map[string]any
	if len(patch.Params) > 0 {
		var extra map[string]any
		if err := json.Unmarshal(patch.Params, &extra); err != nil {
			return nil, nil, fmt.Errorf("%w: params: %v", ErrEndpointPatchInvalid, err)
		}
		for k, v := range extra {
			if k != "timeout" {
				return nil, nil, fmt.Errorf("%w: params.%s: a driver-attached endpoint's address is derived from its host and port inputs; patch the inputs", ErrEndpointPatchInvalid, k)
			}
			if v == nil {
				continue // null clears the timeout
			}
			str, ok := v.(string)
			if d, err := time.ParseDuration(str); !ok || err != nil || d <= 0 {
				return nil, nil, fmt.Errorf("%w: params.timeout must be a positive duration such as \"5s\", and %v is not", ErrEndpointPatchInvalid, v)
			}
		}
		current = extra
	}
	// A change of collector (an outpost, or the server) sends the attached credential
	// to a new place, so it re-resolves every attached secret under the editor's scope as an address edit does.
	if len(patch.Inputs) == 0 && current == nil && !collectorChanged {
		return nil, nil, nil
	}
	stored := map[string]string{}
	if len(before.Inputs) > 0 {
		if err := json.Unmarshal(before.Inputs, &stored); err != nil {
			return nil, nil, fmt.Errorf("storage: stored inputs of endpoint %q: %w", before.ID, err)
		}
	}
	// An input the driver no longer declares (a driver update dropped it) is
	// dead to the derivation and never blocks an edit; an empty value clears
	// an input (its default, if any, fills it again; a required one refuses).
	declared := map[string]bool{}
	for _, in := range sp.Inputs {
		declared[in.Name] = true
	}
	for k := range stored {
		if !declared[k] {
			delete(stored, k)
		}
	}
	for k, v := range patch.Inputs {
		if strings.TrimSpace(v) == "" {
			delete(stored, k)
			if !declared[k] {
				return nil, nil, fmt.Errorf("%w: input %q is not declared by driver %q", ErrEndpointPatchInvalid, k, d.Name)
			}
			for _, in := range sp.Inputs {
				if in.Name == k && in.Required {
					return nil, nil, fmt.Errorf("%w: required input %q cannot be cleared", ErrEndpointPatchInvalid, k)
				}
			}
			continue
		}
		stored[k] = v
	}
	if err := keepSecrets(before, stored, patch.Inputs); err != nil {
		return nil, nil, err
	}
	effective, err := p.resolveInputs(ctx, tx, d, sp, stored, placeOfComponent(before.ComponentID), SecretUse{Read: patch.SecretRead, Bind: patch.SecretBind, Admin: patch.SecretAdmin})
	if err != nil {
		if errors.Is(err, ErrAttachInvalid) {
			return nil, nil, fmt.Errorf("%w: %s", ErrEndpointPatchInvalid, strings.TrimPrefix(err.Error(), ErrAttachInvalid.Error()+": "))
		}
		return nil, nil, err
	}
	derived := map[string]any{}
	for k, v := range attachParams(effective) {
		derived[k] = v
	}
	var old map[string]any
	_ = json.Unmarshal(before.Params, &old)
	if t, ok := old["timeout"]; ok {
		derived["timeout"] = t
	}
	for k, v := range current {
		if v == nil {
			delete(derived, k)
			continue
		}
		derived[k] = v
	}
	if params, err = json.Marshal(derived); err != nil {
		return nil, nil, err
	}
	if inputs, err = json.Marshal(effective); err != nil {
		return nil, nil, err
	}
	return params, inputs, nil
}

// rederiveAttached re-derives one attached endpoint's tasks from its
// driver's current spec.
func (p *PG) rederiveAttached(ctx context.Context, tx pgx.Tx, driverID, endpointID string) error {
	d, err := loadDriverRef(ctx, tx, driverID)
	if err != nil {
		return err
	}
	sp, err := driver.Parse(d.Spec)
	if err != nil {
		return fmt.Errorf("storage: stored spec for driver %q does not parse: %w", d.Name, err)
	}
	cat, err := loadDriverCatalog(ctx, tx)
	if err != nil {
		return err
	}
	return rederiveEndpoint(ctx, tx, endpointID, d, sp, cat)
}

// RetryEndpoint records an operator's retry of the endpoint's held session
// (#1049): it increments the endpoint's session_retry counter, carried on
// the worklist and part of the endpoint's connection fingerprint (ADR-0158),
// so the gate a terminal refusal holds lifts and the outpost attempts the
// endpoint again. The read/action split
// runs through the owning component like every endpoint write, and the
// retry is audited in the same transaction.
//
// pin, when set, accepts a changed key: a host key on an ssh endpoint
// (#1032), a certificate's public key on a tls endpoint (#1035). It lands as
// the endpoint's declared ssh-host-key or tls-certificate, the pin the
// worklist delivers ahead of the key trusted on first use, so the outpost's
// session redials onto it. Each only on its transport, and only a SHA256
// fingerprint. While the endpoint's gate names an offered key (a key
// refusal's evidence, #1078), the key must be that key: any other is
// ErrRetryHostKeyStale and changes nothing, so a trust confirmed against a
// view the record has since moved past cannot pin a key nobody read.
// The audit row carries the pin replaced (old) and the pin set (new).
func (p *PG) RetryEndpoint(ctx context.Context, actorID, ref string, pin RetryPin, read, action scope.Set) (*Endpoint, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin retry endpoint: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := p.resolveEndpointScoped(ctx, tx, ref, read, action)
	if err != nil {
		return nil, err
	}
	key, err := pin.keyFor(before)
	if err != nil {
		return nil, err
	}
	// replaced is the pin a trusted key replaces, for the audit row.
	replaced := ""
	if key != "" {
		published, err := latestRejection(ctx, tx, *before.ComponentID, before.Name)
		if err != nil {
			return nil, err
		}
		if gate, ok := rejection.Parse(published); ok && gate.HasKeys() && gate.OfferedKey != key {
			// The gate is the outpost's last word on what the component offers: a
			// gated outpost dials no more, so the component may have moved on
			// since. The refusal says what the record names, and how to read
			// the key again, never that the component offers it now.
			return nil, fmt.Errorf("%w: the refusal on record names the offered key %s, not the key sent; to trust another, retry the endpoint without a host key so the outpost reads the key the component offers now, then trust that one", ErrRetryHostKeyStale, gate.OfferedKey)
		}
		if _, replaced, err = keyPin(ctx, tx, *before.ComponentID, before.Name, pinKeyOf[before.Transport]); err != nil {
			return nil, err
		}
		// A pin (the ssh host key, a tls certificate's public key) is the one
		// declared row an outpost-probe key admits, and only through this path
		// (ADR-0161). Its source names the path: the one mark a read trusts a
		// declared pin by.
		if err := admitWrites(ctx, tx, writeProperty, gatewayWriter(writerclass.KeyPin),
			[]keyedWrite{{key: pinKeyOf[before.Transport], instance: before.Name, ownerKind: "component", owner: *before.ComponentID}}); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			insert into property (owner_kind, component_id, property_type_id, instance, provenance, source, value)
			values ('component', $1::uuid, (select id from property_type_in_effect() property_type where name = $4), $2, '`+declaredProvenance+`', $5, to_jsonb($3::text))`,
			*before.ComponentID, before.Name, key, pinKeyOf[before.Transport], pinSource); err != nil {
			return nil, fmt.Errorf("storage: pin a key for endpoint %q: %w", before.ID, err)
		}
	}
	// The counter, not updated_at: an unrelated edit (a label) moves
	// updated_at and must leave a rejected session alone (#1056 ruling).
	after, err := scanEndpoint(tx.QueryRow(ctx, `
		update endpoint set session_retry = session_retry + 1
		where id = $1
		returning `+endpointCols, before.ID))
	if err != nil {
		return nil, mapEndpointWriteErr(err)
	}
	if err := notifyWorklistChanged(ctx, tx, after.ID); err != nil {
		return nil, err
	}
	type pinned struct {
		*Endpoint
		HostKey     string `json:"host_key,omitempty"`
		Certificate string `json:"certificate,omitempty"`
	}
	if err := p.attachEndpointSecrets(ctx, tx, after); err != nil {
		return nil, err
	}
	now, was := after.auditImage(), before.auditImage()
	audited, prior := any(now), any(was)
	switch {
	case key != "" && transport.UsesTLS(before.Transport):
		audited, prior = pinned{Endpoint: now, Certificate: key}, pinned{Endpoint: was, Certificate: replaced}
	case key != "":
		audited, prior = pinned{Endpoint: now, HostKey: key}, pinned{Endpoint: was, HostKey: replaced}
	}
	if err := writeAuditRes(ctx, tx, actorID, "retry", "endpoint", after.ID, prior, audited); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit retry endpoint: %w", err)
	}
	if err := attachEndpointPlacements(ctx, p.pool, after); err != nil {
		return nil, err
	}
	return after, nil
}

// RetryPin is a key an operator's retry accepts as the endpoint's new pin.
// HostKey names the key the endpoint's transport pins, whichever it is (an
// ssh host key, a tls certificate's public key), which is the field a key
// refusal's trust-this-key action sends (#1078); Certificate names a tls
// endpoint's alone. Both empty retries with the pin unchanged.
type RetryPin struct {
	HostKey     string
	Certificate string
}

// keyFor resolves the one key a retry pins on the endpoint, refusing a key
// its transport does not pin, two different keys, or a value that is not a
// SHA256 fingerprint.
func (p RetryPin) keyFor(ep *Endpoint) (string, error) {
	if p.HostKey == "" && p.Certificate == "" {
		return "", nil
	}
	if p.Certificate != "" && !transport.UsesTLS(ep.Transport) {
		return "", fmt.Errorf("%w: only a tls or https endpoint pins a certificate key", ErrRetryHostKey)
	}
	if p.HostKey != "" && p.Certificate != "" && p.HostKey != p.Certificate {
		return "", fmt.Errorf("%w: host_key and certificate name different keys; send the one key to trust", ErrRetryHostKey)
	}
	key := p.HostKey
	if key == "" {
		key = p.Certificate
	}
	if _, pinned := pinKeyOf[ep.Transport]; !pinned || ep.ComponentID == nil {
		return "", fmt.Errorf("%w: only an ssh, tls or https endpoint pins a key", ErrRetryHostKey)
	}
	if !hostKeyFingerprint.MatchString(key) {
		return "", fmt.Errorf("%w: a key is a SHA256 fingerprint (SHA256: and 43 base64 characters)", ErrRetryHostKey)
	}
	return key, nil
}

// ErrRetryHostKey refuses a retry's key: one the endpoint's transport does
// not pin, two different keys at once, or not a SHA256 fingerprint.
var ErrRetryHostKey = errors.New("storage: retry host key")

// ErrRetryHostKeyStale refuses a retry's key that is not the key the
// endpoint's gate names as offered (#1078): the operator confirmed a key the
// refusal on record no longer names.
var ErrRetryHostKeyStale = errors.New("storage: retry host key stale")

// latestRejection is the endpoint-rejection the outpost last published for an
// endpoint (its gate), or "" when none was.
func latestRejection(ctx context.Context, q querier, componentID, instance string) (string, error) {
	got, err := latestRejections(ctx, q, []endpointRef{{componentID, instance}})
	if err != nil {
		return "", err
	}
	return got[0], nil
}

// endpointRef names one endpoint's observed series: its component's id and its
// instance (the endpoint's name).
type endpointRef struct{ componentID, instance string }

// latestRejections is latestRejection for many endpoints in one round trip, in
// the order given (#1571): an outpost's worklist reads one per component endpoint,
// and a statement each made a large site's pull cost thousands of them.
//
// The rejection is an observed row, so ts leads the order and not id (#712): a
// outpost supplies the observed lane's ts, and a late-arriving older report must
// not become current by being written last.
func latestRejections(ctx context.Context, q querier, refs []endpointRef) ([]string, error) {
	out := make([]string, len(refs))
	if len(refs) == 0 {
		return out, nil
	}
	comps, insts := make([]string, len(refs)), make([]string, len(refs))
	for i, r := range refs {
		comps[i], insts[i] = r.componentID, r.instance
	}
	rows, err := q.Query(ctx, `
		select k.ord - 1, coalesce((select value #>> '{}' from property
		 where owner_kind = 'component' and component_id = k.comp::uuid and instance = k.inst and provenance = 'observed'
		   and property_type_id = (select id from property_type where namespace = 'builtin' and name = 'endpoint-rejection')
		 order by ts desc, id desc limit 1), '')
		from unnest($1::text[], $2::text[]) with ordinality as k(comp, inst, ord)`, comps, insts)
	if err != nil {
		return nil, fmt.Errorf("storage: endpoint rejection: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var v string
		if err := rows.Scan(&i, &v); err != nil {
			return nil, fmt.Errorf("storage: endpoint rejection: %w", err)
		}
		out[i] = v
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: endpoint rejection: %w", err)
	}
	return out, nil
}

// EndpointKeyPin is the key an ssh or tls endpoint pins in force (keyPin):
// the operator's declared pin, else the key the outpost trusted on first use, ""
// for none or for a transport that pins nothing. An unknown component folds
// into "" as LatestProperty's does.
func (p *PG) EndpointKeyPin(ctx context.Context, componentRef, endpoint, transport string) (string, error) {
	property, ok := pinKeyOf[transport]
	if !ok {
		return "", nil
	}
	c, err := scopedByName(ctx, p.pool, componentConfig, componentRef)
	if errors.Is(err, ErrComponentNotFound) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	_, pin, err := keyPin(ctx, p.pool, c.ID, endpoint, property)
	return pin, err
}

// pinSource is the source a declared pin row carries: the writer that wrote
// it, the endpoint's audited :retry (ADR-0161). A declared pin row without it
// came another way (the plain property route, before the writer check refused
// it), and no read trusts it as the pin.
const pinSource = string(writerclass.KeyPin)

// retiredPinSQL matches an observed pin row (aliased o; comp and inst are
// the SQL its endpoint's component id, as text, and instance read from) whose
// key a backfill retired as a declared pin no :retry set, published after
// that declared row and never before it (ADR-1100): such a key is never taken
// as the pin from the observed series, however it comes back (an outpost still
// holding it in memory republishes it), until a :retry declares it. A key the
// outpost learned before the plant stays its own, as the backfill's echo rule
// keeps it.
func retiredPinSQL(comp, inst string) string {
	return `select 1 from retired_sample r
	where r.lane = 'property' and r.sample->>'provenance' = 'declared'
	  and coalesce(r.sample->>'source', '') <> '` + pinSource + `'
	  and r.sample->>'component_id' = ` + comp + ` and r.sample->>'instance' = ` + inst + `
	  and r.sample->>'property_type_id' = o.property_type_id::text and r.sample->'value' = o.value
	  and o.id > (r.sample->>'id')::bigint
	  and not exists (select 1 from property h
		where h.provenance = 'observed' and h.component_id = o.component_id and h.instance = o.instance
		  and h.property_type_id = o.property_type_id and h.value = o.value and h.id < (r.sample->>'id')::bigint)`
}

// keyPin is an endpoint's key pin under its property (ssh-host-key, #1032;
// tls-certificate, #1035): the operator's declared key, and the pin in force
// (the declared key, else the key the outpost trusted on first use). The
// declared key is the latest set through :retry alone (pinSource): a declared
// row any other path left, a value or a tombstone, is neither delivered nor
// read as the pin a trust replaces; nor is an observed key retired as such a
// pin (retiredPinSQL).
func keyPin(ctx context.Context, q querier, componentID, instance, property string) (declared, pin string, err error) {
	got, err := keyPins(ctx, q, []pinQuery{{componentID, instance, property}})
	if err != nil {
		return "", "", err
	}
	return got[0].declared, got[0].pin, nil
}

// pinQuery is one endpoint's key pin to read: its component's id, its
// instance, and the property the pin rides.
type pinQuery struct{ componentID, instance, property string }

// pinPair is keyPin's answer for one endpoint.
type pinPair struct{ declared, pin string }

// keyPins is keyPin for many endpoints in one round trip, in the order given
// (#1571): an outpost's worklist reads one per ssh or tls endpoint, and a
// statement each made a large site's pull cost thousands of them.
//
// The declared pin is the latest row by `id desc` (insertion order, #712: a
// declared row carries no caller ts), the observed row beside it by
// `ts desc, id desc`, because an outpost supplies the observed lane's ts.
func keyPins(ctx context.Context, q querier, qs []pinQuery) ([]pinPair, error) {
	out := make([]pinPair, len(qs))
	if len(qs) == 0 {
		return out, nil
	}
	comps, insts, props := make([]string, len(qs)), make([]string, len(qs)), make([]string, len(qs))
	for i, k := range qs {
		comps[i], insts[i], props[i] = k.componentID, k.instance, k.property
	}
	rows, err := q.Query(ctx, `
		select k.ord - 1,
		coalesce(
			(select nullif(value, 'null'::jsonb) #>> '{}' from property
			 where owner_kind = 'component' and component_id = k.comp::uuid and instance = k.inst and provenance = 'declared'
			   and source = '`+pinSource+`'
			   and property_type_id = (select id from property_type_in_effect() property_type where name = k.prop)
			 order by id desc limit 1), ''),
		coalesce((select o.value #>> '{}' from property o
			 where o.owner_kind = 'component' and o.component_id = k.comp::uuid and o.instance = k.inst and o.provenance = 'observed'
			   and o.property_type_id = (select id from property_type_in_effect() property_type where name = k.prop)
			   and not exists (`+retiredPinSQL("k.comp", "k.inst")+`)
			 order by o.ts desc, o.id desc limit 1), '')
		from unnest($1::text[], $2::text[], $3::text[]) with ordinality as k(comp, inst, prop, ord)`, comps, insts, props)
	if err != nil {
		return nil, fmt.Errorf("storage: key pin: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var declared, observed string
		if err := rows.Scan(&i, &declared, &observed); err != nil {
			return nil, fmt.Errorf("storage: %s pin: %w", qs[0].property, err)
		}
		pin := observed
		if declared != "" {
			pin = declared
		}
		out[i] = pinPair{declared, pin}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: key pin: %w", err)
	}
	return out, nil
}

var hostKeyFingerprint = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)

// DeleteEndpoint removes an endpoint by id with the read/action split (through
// the owning component) and in-transaction audit. Its derived tasks cascade-delete
// with it (task.interface_id ON DELETE CASCADE), and so do its tables' rows; a
// rule's firing and alarm on a series it alone observed end with it, the alarm
// clearing with the endpoint gone (#2888).
func (p *PG) DeleteEndpoint(ctx context.Context, actorID, ref string, read, action scope.Set) error {
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.deleteEndpointOnce(ctx, actorID, ref, read, action)
	})
	return err
}

func (p *PG) deleteEndpointOnce(ctx context.Context, actorID, ref string, read, action scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete endpoint: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := p.resolveEndpointScoped(ctx, tx, ref, read, action)
	if err != nil {
		return err
	}
	// The rules held on the component's series this endpoint observes, locked
	// before the delete (heldOn says why), so the series it alone observed
	// let go of their firings and alarms after it (#2888, ADR-2877 point 5),
	// rather than staying open with nothing left to clear them.
	var (
		rs    []EventRule
		insts [][]string
	)
	if before.ComponentID != nil {
		if rs, insts, err = p.heldOn(ctx, tx, *before.ComponentID); err != nil {
			return err
		}
		if rs, insts, err = p.observedBy(ctx, tx, *before.ComponentID, before.ID, before.Name, rs, insts); err != nil {
			return err
		}
	}
	if err := deleteWebhookToken(ctx, tx, actorID, before.ID); err != nil {
		return err
	}
	if err := notifyWorklistChanged(ctx, tx, before.ID); err != nil {
		return err
	}
	if err := recordDeletedEndpointInstances(ctx, tx, before.ID); err != nil {
		return err
	}
	// The calc and system rules that read its values look again once this
	// commits (#4547). The event rules holding them are released below.
	if err := p.noteEndpointValues(ctx, tx, `e.id = $1::uuid`, before.ID, endpointGoneCause(before.Name)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from endpoint where id = $1`, before.ID); err != nil {
		return mapEndpointWriteErr(err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "endpoint", before.ID, before.auditImage(), nil); err != nil {
		return err
	}
	if before.ComponentID != nil {
		if err := p.releaseDeletedObserver(ctx, tx, actorID, *before.ComponentID, before.Name, rs, insts); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete endpoint: %w", err)
	}
	return nil
}

// resolveEndpointScoped loads an endpoint by reference (its uuid, or
// `<component>/<endpoint name>`, #1133) and enforces the read-then-action
// scope split through its owning component: out of read scope is the
// non-disclosing ErrEndpointNotFound, readable but out of action scope is
// ErrEndpointForbidden. A name resolves to the uuid first, inside the caller's
// transaction, and the split then runs on the row that uuid loads: the same
// checks, on the resolved resource, whichever spelling found it.
func (p *PG) resolveEndpointScoped(ctx context.Context, q querier, ref string, read, action scope.Set) (*Endpoint, error) {
	id, err := endpointIDByRef(ctx, q, ref, read)
	if err != nil {
		return nil, err
	}
	it, err := p.loadEndpoint(ctx, q, id)
	if err != nil {
		return nil, err
	}
	readable, err := componentInScope(ctx, q, it.ComponentID, read)
	if err != nil {
		return nil, err
	}
	if !readable {
		return nil, ErrEndpointNotFound
	}
	actionable, err := componentInScope(ctx, q, it.ComponentID, action)
	if err != nil {
		return nil, err
	}
	if !actionable {
		return nil, ErrEndpointForbidden
	}
	return it, nil
}

// nullableJSON passes a jsonb patch field through as a coalesce arg: an empty
// slice becomes a SQL NULL so the coalesce keeps the existing value, a non-empty
// slice is the new jsonb.
func nullableJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func mapEndpointWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return ErrEndpointExists
		case "23503": // foreign_key_violation
			if pgErr.ConstraintName == "endpoint_outpost_name_fkey" {
				return ErrEndpointOutpostNotFound
			}
		}
	}
	return fmt.Errorf("storage: endpoint write: %w", err)
}

// EndpointTargetViolation is one stored bare dialed endpoint whose params fail
// checkTarget: written before the write-time check (#1187), so the outpost
// skips its task forever and its reachability never reads.
type EndpointTargetViolation struct {
	Endpoint  string // "<component>/<endpoint name>", or just the name when server-hosted
	Transport string
	Problem   string // checkTarget's message, which names the key to set
}

// StoredEndpointTargetViolations audits, for the boot audit (ADR-1100's pattern
// for an invariant that only gates new writes), every stored bare dialed
// endpoint with params through the same checkTarget a write is held to, and
// returns each that fails. A row that passes is not touched, and neither is a
// failing one: the audit only names it, so an operator can mend it. A row with
// no params at all is #2228's. Ordered by endpoint name.
func (p *PG) StoredEndpointTargetViolations(ctx context.Context) ([]EndpointTargetViolation, error) {
	rows, err := p.pool.Query(ctx, `
		select coalesce((select c.name from component c where c.id = e.component) || '/', '') || e.name,
		       e.transport, e.params
		from endpoint e
		where e.driver_id is null and e.params is not null
		order by 1`)
	if err != nil {
		return nil, fmt.Errorf("storage: audit the stored endpoint targets: %w", err)
	}
	type stored struct {
		name, transport string
		params          []byte
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (stored, error) {
		var s stored
		return s, r.Scan(&s.name, &s.transport, &s.params)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: audit the stored endpoint targets: %w", err)
	}
	var out []EndpointTargetViolation
	for _, s := range all {
		if !transport.IsDialed(s.transport) {
			continue
		}
		if err := checkTarget(s.transport, s.params); err != nil {
			out = append(out, EndpointTargetViolation{Endpoint: s.name, Transport: s.transport, Problem: err.Error()})
		}
	}
	return out, nil
}
