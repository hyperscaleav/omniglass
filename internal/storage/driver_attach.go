package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/jackc/pgx/v5"
)

// Attach-layer sentinels (#813). ErrSpecInvalid marks a driver spec refused at
// write (create, update, or seed): the message names the fault, and the API
// tier surfaces it as a 422. ErrAttachInvalid marks an attach whose inputs do
// not satisfy the spec (missing, undeclared, or a secret reference that does
// not resolve), also a 422.
var (
	ErrSpecInvalid   = errors.New("storage: driver spec invalid")
	ErrAttachInvalid = errors.New("storage: driver attach invalid")
)

// catalogMaps is the storage-side driver.Catalog: a snapshot of the catalog
// names loaded in one pass, so validation never interleaves queries with the
// pure walk.
type catalogMaps struct {
	lanes map[string]string
	// namespaces is the namespace of the row each name resolves to, which a
	// driver's stars read back (#3069).
	namespaces map[string]string
	// schemas is each event type's payload_schema, which an event emit's
	// attributes are held to at write (#1145).
	schemas  map[string][]byte
	commands map[string]bool
	// commandTargets holds which commands have a target (target_property_type
	// or target_metric_type), false for fire-and-forget commands.
	commandTargets map[string]string
	secrets        map[string]bool
	// calcOwned are the metric and property names a calc rule outputs: keys
	// of the calc writer class, which a driver may not emit (ADR-0161).
	calcOwned map[string]bool
}

func (c catalogMaps) LaneOf(name string) (string, bool) {
	lane, ok := c.lanes[name]
	return lane, ok
}
func (c catalogMaps) ResolveKey(name string) (string, string, bool) {
	lane, ok := c.lanes[name]
	return lane, c.namespaces[name], ok
}
func (c catalogMaps) EventPayloadSchema(name string) []byte { return c.schemas[name] }
func (c catalogMaps) CommandTypeExists(name string) bool    { return c.commands[name] }
func (c catalogMaps) CommandTarget(name string) string      { return c.commandTargets[name] }
func (c catalogMaps) SecretTypeExists(name string) bool     { return c.secrets[name] }
func (c catalogMaps) WriterClass(name string) writerclass.Class {
	return writerclass.Of(name, c.calcOwned[name])
}

// loadDriverCatalog snapshots the names a spec may reference: the metric,
// property and event catalogs as emit lanes (an event type's payload schema
// beside it, #1145), the command types, the secret types.
func loadDriverCatalog(ctx context.Context, q querier) (catalogMaps, error) {
	return loadDriverCatalogIn(ctx, q, "")
}

// loadDriverCatalogIn reads the catalogs a spec validates against in one
// namespace (a shipped driver against builtin, the catalog it shipped with), or
// along the search path when namespace is empty (#1432).
func loadDriverCatalogIn(ctx context.Context, q querier, namespace string) (catalogMaps, error) {
	cat := catalogMaps{
		lanes:          map[string]string{},
		namespaces:     map[string]string{},
		schemas:        map[string][]byte{},
		commands:       map[string]bool{},
		commandTargets: map[string]string{},
		secrets:        map[string]bool{},
		calcOwned:      map[string]bool{},
	}
	rows, err := q.Query(ctx, `
		select name, 'metric', namespace, null::jsonb from metric_type
		union all
		select name, 'property', namespace, null::jsonb from property_type
		union all
		select name, 'event', namespace, payload_schema from event_type`)
	if err != nil {
		return cat, fmt.Errorf("storage: load emit catalogs: %w", err)
	}
	defer rows.Close()
	held := map[string][]NameHolder{}
	eventSchemas := map[string][]byte{}
	for rows.Next() {
		var name string
		var h NameHolder
		var schema []byte
		if err := rows.Scan(&name, &h.Lane, &h.Namespace, &schema); err != nil {
			return cat, fmt.Errorf("storage: scan emit catalog: %w", err)
		}
		held[name] = append(held[name], h)
		if h.Lane == "event" && len(schema) > 0 {
			eventSchemas[h.Namespace+"/"+name] = schema
		}
	}
	if err := rows.Err(); err != nil {
		return cat, fmt.Errorf("storage: read emit catalogs: %w", err)
	}
	// A name resolves to the catalog the ingest catalog resolves it to (an
	// operator's row shadows an official one, #1307). A name that resolves to
	// nothing (a collision) is left out, so a spec naming it is refused rather
	// than validated against a lane ingest would not write.
	for name, hs := range held {
		h, _, ok := ResolveNameLane(name, hs)
		if namespace != "" {
			h, ok = ResolveNameIn(namespace, hs)
		}
		if !ok {
			continue
		}
		cat.lanes[name] = h.Lane
		cat.namespaces[name] = h.Namespace
		if h.Lane == "event" {
			if s, has := eventSchemas[h.Namespace+"/"+name]; has {
				cat.schemas[name] = s
			}
		}
	}
	for sql, into := range map[string]map[string]bool{
		`select name from ` + catalogRows("command_type", namespace) + ` t`: cat.commands,
		`select name from ` + catalogRows("secret_type", namespace) + ` t`:  cat.secrets,
		calcOwnedNamesSQL: cat.calcOwned,
	} {
		rows, err := q.Query(ctx, sql)
		if err != nil {
			return cat, fmt.Errorf("storage: load driver catalog (%s): %w", sql, err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return cat, fmt.Errorf("storage: scan driver catalog (%s): %w", sql, err)
			}
			into[name] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return cat, fmt.Errorf("storage: read driver catalog (%s): %w", sql, err)
		}
	}
	targetRows, err := q.Query(ctx, `
		select t.name, coalesce(pt.name, mt.name) from `+catalogRows("command_type", namespace)+` t
		left join property_type pt on pt.id = t.target_property_type_id
		left join metric_type mt on mt.id = t.target_metric_type_id
		where pt.id is not null or mt.id is not null`)
	if err != nil {
		return cat, fmt.Errorf("storage: load command targets: %w", err)
	}
	for targetRows.Next() {
		var name, target string
		if err := targetRows.Scan(&name, &target); err != nil {
			targetRows.Close()
			return cat, fmt.Errorf("storage: scan command target: %w", err)
		}
		cat.commandTargets[name] = target
	}
	targetRows.Close()
	if err := targetRows.Err(); err != nil {
		return cat, fmt.Errorf("storage: read command targets: %w", err)
	}
	return cat, nil
}

// validateDriverSpec is the write gate every driver-spec path shares (create,
// update, seed upsert): parse strictly, then validate against the live
// catalogs. A nil/empty spec passes: a stub row is legal, it just cannot be
// attached.
func (p *PG) validateDriverSpec(ctx context.Context, raw []byte) error {
	return p.validateDriverSpecIn(ctx, raw, "")
}

// validateDriverSpecIn validates against one namespace's catalogs, or the
// search path when namespace is empty.
func (p *PG) validateDriverSpecIn(ctx context.Context, raw []byte, namespace string) error {
	if len(raw) == 0 {
		return nil
	}
	sp, err := driver.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSpecInvalid, err)
	}
	cat, err := loadDriverCatalogIn(ctx, p.pool, namespace)
	if err != nil {
		return err
	}
	if err := sp.Validate(cat); err != nil {
		return fmt.Errorf("%w: %v", ErrSpecInvalid, err)
	}
	return nil
}

// attachPlan is what resolveAttach hands CreateEndpoint: the endpoint fields
// the spec derives, and what deriveDriverTasks needs afterwards.
type attachPlan struct {
	driverID  string
	driver    *Driver
	spec      *driver.Spec
	transport string
	params    []byte
	inputs    []byte
	catalog   catalogMaps
}

// resolveAttach turns a driver reference plus supplied inputs into the derived
// endpoint fields, refusing (ErrAttachInvalid) anything the spec does not
// sanction: an undeclared input, a missing required one, a secret reference
// that resolves to nothing or to the wrong shape. Defaults are baked here, so
// the stored inputs are the effective ones the derived tasks assume. Secret
// references are stored by name; the uuid-stable binding is #820.
func (p *PG) resolveAttach(ctx context.Context, q querier, es EndpointSpec) (*attachPlan, error) {
	if es.Transport != "" {
		return nil, fmt.Errorf("%w: an attach declares a driver, and the transport is the spec's fact; drop the transport field", ErrAttachInvalid)
	}
	d, err := loadDriverRef(ctx, q, *es.Driver)
	if err != nil {
		return nil, err
	}
	sp, err := attachableSpec(d)
	if err != nil {
		return nil, err
	}

	effective, err := p.resolveInputs(ctx, q, d, sp, es.Inputs, SecretUse{Read: es.SecretRead, Bind: es.SecretBind, CanAdmin: es.CanAdmin})
	if err != nil {
		return nil, err
	}

	params, err := json.Marshal(attachParams(effective))
	if err != nil {
		return nil, fmt.Errorf("storage: marshal attach params: %w", err)
	}
	inputs, err := json.Marshal(effective)
	if err != nil {
		return nil, fmt.Errorf("storage: marshal attach inputs: %w", err)
	}
	cat, err := loadDriverCatalog(ctx, q)
	if err != nil {
		return nil, err
	}
	return &attachPlan{
		driverID:  d.ID,
		driver:    d,
		spec:      sp,
		transport: sp.Transport,
		params:    params,
		inputs:    inputs,
		catalog:   cat,
	}, nil
}

// attachableSpec parses the driver's spec. It refuses a driver that cannot have
// an endpoint: one with no spec, or one that only receives what is pushed to it.
func attachableSpec(d *Driver) (*driver.Spec, error) {
	if len(d.Spec) == 0 {
		return nil, fmt.Errorf("%w: driver %q is a stub with no spec", ErrAttachInvalid, d.Name)
	}
	sp, err := driver.Parse(d.Spec)
	if err != nil {
		// A stored spec is validated at write, so this is corruption, not input.
		return nil, fmt.Errorf("storage: stored spec for driver %q does not parse: %w", d.Name, err)
	}
	if sp.PushedOnly() {
		return nil, fmt.Errorf("%w: driver %q only receives what its service pushes, so it takes no endpoint; send the values to POST /telemetry:push", ErrAttachInvalid, d.Name)
	}
	return sp, nil
}

// resolveInputs checks supplied inputs against a driver's declared ones and
// returns the effective set (defaults baked): an undeclared input, a missing
// required one, a number input that is not a number, or a secret reference
// the caller cannot see (resolved under the caller's secret read scope and
// admin tier) refuses with ErrAttachInvalid naming the input, and one it sees
// but may not bind (#2047) with ErrSecretForbidden. The attach, the in-place
// edit (#1061) and the preview share it.
func (p *PG) resolveInputs(ctx context.Context, q querier, d *Driver, sp *driver.Spec, supplied map[string]string, use SecretUse) (map[string]string, error) {
	return checkedInputs(d, sp, supplied, func(in driver.Input, ref string) error {
		return p.checkSecretReference(ctx, q, in, ref, use)
	})
}

// checkedInputs does the work of resolveInputs, with the secret check passed in.
// A caller with many endpoints can then remember each secret's answer.
func checkedInputs(d *Driver, sp *driver.Spec, supplied map[string]string, checkSecret func(in driver.Input, ref string) error) (map[string]string, error) {
	declared := map[string]driver.Input{}
	for _, in := range sp.Inputs {
		declared[in.Name] = in
	}
	for name := range supplied {
		if _, ok := declared[name]; !ok {
			return nil, fmt.Errorf("%w: input %q is not declared by driver %q", ErrAttachInvalid, name, d.Name)
		}
	}
	effective := map[string]string{}
	for _, in := range sp.Inputs {
		v, given := supplied[in.Name]
		switch {
		case given && strings.TrimSpace(v) == "" && in.Required:
			return nil, fmt.Errorf("%w: required input %q is empty", ErrAttachInvalid, in.Name)
		case given && strings.TrimSpace(v) != "":
			effective[in.Name] = v
		case in.Default != "":
			effective[in.Name] = in.Default
		case in.Required:
			return nil, fmt.Errorf("%w: required input %q not supplied", ErrAttachInvalid, in.Name)
		}
	}
	for _, in := range sp.Inputs {
		if v, ok := effective[in.Name]; ok {
			if err := sp.CheckInputValue(in.Name, v); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrAttachInvalid, err)
			}
		}
		if in.Kind == "number" {
			if v, ok := effective[in.Name]; ok {
				if _, err := strconv.ParseFloat(v, 64); err != nil {
					return nil, fmt.Errorf("%w: input %q must be a number, and %q is not", ErrAttachInvalid, in.Name, v)
				}
			}
		}
		if in.Kind != "secret" {
			continue
		}
		ref, ok := effective[in.Name]
		if !ok {
			continue
		}
		if err := checkSecret(in, ref); err != nil {
			return nil, err
		}
	}

	return effective, nil
}

// secretAmbiguousError is checkSecretReference's refusal of a name that more
// than one secret the caller can use goes by. It is an ErrAttachInvalid, and
// says whether the caller may bind every one of them, which a placement move
// needs (#3514): the endpoint already carries the reference, so a move is not
// the place to refuse a name that became shared after the attach.
type secretAmbiguousError struct {
	allBindable bool
	msg         string
}

func (e *secretAmbiguousError) Error() string { return e.msg }
func (e *secretAmbiguousError) Unwrap() error { return ErrAttachInvalid }

// checkSecretReference resolves one secret reference of an input under the
// caller's secret scopes, and is the one place that decides whether a secret
// may be bound by them: the reference must be visible to the caller (their read
// scope and admin tier), name exactly one secret of the type the input needs,
// and be bindable (secret:bind). An attach, an edit and a move of the
// collector that sends the secret elsewhere all ask it (#2047, #3514).
func (p *PG) checkSecretReference(ctx context.Context, q querier, in driver.Input, ref string, es SecretUse) error {
	// Resolve the secret reference under the CALLER'S secret read scope and
	// admin tier, never by bare name: an attach must not bind (and the
	// worklist must not later deliver) a secret the operator could not
	// themselves read. A candidate outside the read scope, or admin-sensitive
	// without the admin tier, is filtered out here, so an out-of-scope or
	// privileged name is indistinguishable from an absent one (no existence
	// or type oracle). Only a reference the caller can actually see reaches
	// the type check, where naming the wrong shape is a legitimate hint.
	rows, err := q.Query(ctx, `
		select s.owner_kind,
			coalesce(s.component_id::text, s.system_id::text, s.location_id::text),
			s.admin_sensitive, st.name
		from secret s join secret_type st on st.id = s.secret_type
		where s.name = $1`, ref)
	if err != nil {
		return fmt.Errorf("storage: resolve secret reference %q: %w", ref, err)
	}
	// Every candidate is read before any is checked: a scope check is a query
	// of its own, and the transaction cannot run it while these rows are open
	// (#3875).
	type candidate struct {
		ownerKind, typeName string
		ownerID             *string
		adminSensitive      bool
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.ownerKind, &c.ownerID, &c.adminSensitive, &c.typeName); err != nil {
			rows.Close()
			return fmt.Errorf("storage: scan secret reference %q: %w", ref, err)
		}
		candidates = append(candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: resolve secret reference %q: %w", ref, err)
	}
	var visibleTypes []string
	bindable, allBindable := false, true
	for _, c := range candidates {
		if c.adminSensitive && !es.CanAdmin {
			allBindable = false // a copy the caller cannot see is one they cannot bind
			continue
		}
		inScope, err := p.secretOwnerInScope(ctx, q, c.ownerKind, c.ownerID, es.Read)
		if err != nil {
			return fmt.Errorf("storage: scope secret reference %q: %w", ref, err)
		}
		if !inScope {
			allBindable = false
			continue
		}
		visibleTypes = append(visibleTypes, c.typeName)
		if bindable, err = p.secretOwnerInScope(ctx, q, c.ownerKind, c.ownerID, es.Bind); err != nil {
			return fmt.Errorf("storage: scope secret reference %q: %w", ref, err)
		}
		allBindable = allBindable && bindable
	}
	// An env-backed platform secret is a candidate as a stored platform
	// one is (#2223): seen with the all read scope (and the admin tier
	// for an admin-sensitive type), bindable with the all bind scope.
	if e := p.envSecretNamed(ref); e != nil && envSecretVisible(e, es.Read, es.CanAdmin) {
		visibleTypes = append(visibleTypes, e.typ.Name)
		bindable = es.Bind.All
		allBindable = allBindable && bindable
	}
	switch {
	case len(visibleTypes) == 0:
		return fmt.Errorf("%w: input %q references a secret that does not exist or is not yours to use", ErrAttachInvalid, in.Name)
	case len(visibleTypes) > 1:
		// Refused rather than guessed: the reference is stored by name, so
		// a collision would make the worklist deliver an arbitrary in-scope
		// credential (#820 is the uuid-stable binding).
		return &secretAmbiguousError{allBindable: allBindable, msg: fmt.Sprintf("%v: input %q references secret %q, which names more than one secret you can use", ErrAttachInvalid, in.Name, ref)}
	case visibleTypes[0] != in.SecretType:
		return fmt.Errorf("%w: input %q needs a %s secret, and %q is a %s", ErrAttachInvalid, in.Name, in.SecretType, ref, visibleTypes[0])
	case !bindable:
		// Seen but not bindable: binding hands the credential to the
		// target the binding names, which is secret:bind's alone (#2047).
		return fmt.Errorf("%w: input %q references secret %q, and handing a secret to a target takes the right to bind it (secret:bind)", ErrSecretForbidden, in.Name, ref)
	}
	return nil
}

// attachParams derives the transport params from the effective inputs by the
// engine's naming contract: an input named `host` is the address, an input
// named `port` joins it, and an input named `tls-mode` is the tls dialer's
// verification mode (#1035). Everything else stays in inputs, read by the
// interpreter, not the dialer.
func attachParams(effective map[string]string) map[string]string {
	params := map[string]string{}
	if mode, ok := effective[driver.TLSModeInput]; ok {
		params[driver.TLSModeInput] = mode
	}
	if port, ok := effective[driver.ListenPortInput]; ok && port != "" {
		params[driver.ListenPortInput] = port
	}
	if host, ok := effective["host"]; ok {
		if port, ok := effective["port"]; ok && port != "" {
			params["target"] = net.JoinHostPort(host, port)
		} else {
			params["target"] = host
		}
	}
	return params
}

// loadDriverRef resolves a driver by name or uuid inside the caller's
// transaction, ErrTypeNotFound when absent (the catalog's own sentinel, which
// the API tier maps to a 422 reference fault). The row is read FOR SHARE: a
// driver update or seed upsert in flight holds a lock that conflicts, so the
// attach waits for it and derives from the spec it commits, and one that
// starts after waits for the attach, whose endpoint its re-derive then sees
// (#823). Without it an attach racing an update kept the old spec for good.
func loadDriverRef(ctx context.Context, q querier, ref string) (*Driver, error) {
	d, err := scanDriver(q.QueryRow(ctx, `select `+driverCols+` from driver where id = (select r.id from `+refRows("driver", ref)+` r where r.`+catalogRefCol(ref)+` = $1) for share`, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTypeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: load driver %q: %w", ref, err)
	}
	return d, nil
}

// bakeEmits resolves each emit's lane (the compile step of the authoring
// model, ADR-0135) into the shared runtime unit the outpost parses back
// (driver.BakedEmit), so the two sides can never drift on the shape. An emit
// the writer ruling refuses (ADR-0161), which only a spec stored before the
// refusal can carry, is never baked: the boot audit names it instead.
func bakeEmits(emits []driver.Emit, cat catalogMaps) ([]driver.BakedEmit, error) {
	out := make([]driver.BakedEmit, 0, len(emits))
	for _, em := range emits {
		if em.Log != nil {
			// A log line has no catalog name and no writer class: it is
			// untyped arrival (ADR-0066), landed on the task's component.
			out = append(out, driver.BakedEmit{Lane: driver.LaneLog, Message: em.Message, Attributes: em.Attributes, Log: em.Log, TS: em.TS})
			continue
		}
		// A name[instance] suffix (#1252) bakes as its bare name and its
		// instance, so the outpost never parses the grammar.
		name, instance, err := driver.SplitEmitName(em.Name)
		if err != nil {
			// Validated at spec write, so only a spec stored unchecked
			// reaches here.
			return nil, fmt.Errorf("%w: emit %q %v", ErrAttachInvalid, em.Name, err)
		}
		if !emitAdmitted(name, cat.calcOwned) {
			continue
		}
		lane, ok := cat.LaneOf(name)
		if !ok {
			// Validated at spec write; a catalog row deleted since is the one
			// path here, and refusing names it.
			return nil, fmt.Errorf("%w: emitted name %q is no longer in any catalog", ErrAttachInvalid, name)
		}
		out = append(out, driver.BakedEmit{Name: name, Instance: instance, Lane: lane, Extract: em.Extract, Transform: em.Transform,
			Message: em.Message, Attributes: em.Attributes, TS: em.TS})
	}
	return out, nil
}

// bakeIdentity re-checks a function's identity key at attach (#1386): it was
// a registered property type at spec write, and a catalog row deleted since
// is the one path here, so attaching refuses naming it rather than baking a
// key no binding can be made for.
func bakeIdentity(id *driver.RecordKeySpec, cat catalogMaps) error {
	if id == nil {
		return nil
	}
	if lane, ok := cat.LaneOf(id.Key); !ok || lane != driver.LaneProperty {
		return fmt.Errorf("%w: record key %q is no longer a registered property type", ErrAttachInvalid, id.Key)
	}
	return nil
}

// derivedTask is one task a driver spec derives on an endpoint: its content
// hash id, its mode, and its baked spec.
type derivedTask struct {
	id   string
	mode string
	spec []byte
}

// derivedDriverTasks computes the derived work of a driver on an endpoint: a
// poll task per poll function, a standing listen task per listener (command
// bindings derive nothing; they actuate on demand). Ids are the content hash
// every derived task uses, so the same spec always derives the same ids.
func derivedDriverTasks(endpointID string, d *Driver, sp *driver.Spec, cat catalogMaps) ([]derivedTask, error) {
	var out []derivedTask
	add := func(mode string, body any) error {
		spec, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("storage: marshal derived task: %w", err)
		}
		out = append(out, derivedTask{id: taskID(endpointID, mode, spec), mode: mode, spec: spec})
		return nil
	}
	for _, p := range sp.Polls {
		emits, err := bakeEmits(p.Emits, cat)
		if err != nil {
			return nil, err
		}
		if err := bakeIdentity(p.RecordKey, cat); err != nil {
			return nil, err
		}
		sched, req := p.Schedule, p.Request
		if err := add("poll", driver.BakedFunction{
			Driver: d.Name, Version: d.Version, Function: p.Name,
			Schedule: &sched, Request: &req, Emits: emits,
			Records: p.Records, RecordKey: p.RecordKey, Instance: p.Instance, ListsRecords: p.ListsRecords,
		}); err != nil {
			return nil, err
		}
	}
	for _, l := range sp.Listeners {
		emits, err := bakeEmits(l.Emits, cat)
		if err != nil {
			return nil, err
		}
		if err := bakeIdentity(l.RecordKey, cat); err != nil {
			return nil, err
		}
		match := l.Match
		if err := add("listen", driver.BakedFunction{
			Driver: d.Name, Version: d.Version, Function: l.Name,
			Arm: l.Arm, Match: &match, Emits: emits, Unmatched: sp.Unmatched, Log: l.Log,
			Records: l.Records, RecordKey: l.RecordKey,
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// insertDerivedTasks writes derived tasks, skipping any already present (an
// unchanged function keeps its row), and reports how many it added.
func insertDerivedTasks(ctx context.Context, tx pgx.Tx, endpointID string, tasks []derivedTask) (int64, error) {
	var added int64
	for _, t := range tasks {
		tag, err := tx.Exec(ctx, `
			insert into task (id, mode, endpoint_id, spec, enabled)
			values ($1, $2, $3, $4, true)
			on conflict (id) do nothing`, t.id, t.mode, endpointID, t.spec)
		if err != nil {
			return 0, fmt.Errorf("storage: derive %s task for endpoint %q: %w", t.mode, endpointID, err)
		}
		added += tag.RowsAffected()
	}
	return added, nil
}

// deriveDriverTasks writes the derived work of an attach inside the create
// transaction.
func deriveDriverTasks(ctx context.Context, tx pgx.Tx, endpointID string, plan *attachPlan) error {
	tasks, err := derivedDriverTasks(endpointID, plan.driver, plan.spec, plan.catalog)
	if err != nil {
		return err
	}
	_, err = insertDerivedTasks(ctx, tx, endpointID, tasks)
	return err
}

// rederiveDriverTasks brings every endpoint attached through a driver to the
// driver's spec as it stands now (#823), inside the caller's transaction (a
// driver update, or the boot seed's upsert): the tasks the spec derives are
// written where missing, and the driver tasks it no longer derives are
// retired. Ids are content hashes, so an unchanged function keeps its row and
// a spec that changed nothing touches nothing; an endpoint whose tasks did
// change has its updated_at bumped, which moves the outpost's config generation.
func rederiveDriverTasks(ctx context.Context, tx pgx.Tx, driverID string) error {
	d, err := scanDriver(tx.QueryRow(ctx, `select `+driverCols+` from driver where id = $1`, driverID))
	if err != nil {
		return fmt.Errorf("storage: load driver %q to re-derive: %w", driverID, err)
	}
	if len(d.Spec) == 0 {
		return nil // a stub has nothing attached and derives nothing
	}
	sp, err := driver.Parse(d.Spec)
	if err != nil {
		return fmt.Errorf("storage: stored spec for driver %q does not parse: %w", d.Name, err)
	}
	cat, err := loadDriverCatalog(ctx, tx)
	if err != nil {
		return err
	}
	// FOR KEY SHARE, in id order: an endpoint a concurrent delete holds is
	// waited on and, once deleted, skipped, rather than failing the task
	// insert on its foreign key; one a delete has not reached cannot vanish
	// mid re-derive.
	rows, err := tx.Query(ctx, `select id::text from endpoint where driver_id = $1 order by id for key share`, driverID)
	if err != nil {
		return fmt.Errorf("storage: endpoints of driver %q: %w", d.Name, err)
	}
	var endpoints []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("storage: scan endpoint of driver %q: %w", d.Name, err)
		}
		endpoints = append(endpoints, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: endpoints of driver %q: %w", d.Name, err)
	}
	for _, ep := range endpoints {
		if err := rederiveEndpoint(ctx, tx, ep, d, sp, cat); err != nil {
			return err
		}
	}
	return nil
}

// rederiveEndpoint brings one endpoint's driver tasks to what the spec
// derives: new functions inserted, superseded ones retired, an unchanged one
// kept (ids are content hashes over the spec, so an address edit moves none).
// The driver update's re-derive (#823) and the in-place edit (#1061) share it.
func rederiveEndpoint(ctx context.Context, tx pgx.Tx, ep string, d *Driver, sp *driver.Spec, cat catalogMaps) error {
	tasks, err := derivedDriverTasks(ep, d, sp, cat)
	if err != nil {
		return err
	}
	added, err := insertDerivedTasks(ctx, tx, ep, tasks)
	if err != nil {
		return err
	}
	keep := make([]string, 0, len(tasks))
	for _, t := range tasks {
		keep = append(keep, t.id)
	}
	// Only driver tasks retire: the reachability probe (a bare spec) is the
	// endpoint's own and stays.
	tag, err := tx.Exec(ctx, `
		delete from task
		where endpoint_id = $1 and spec->>'driver' is not null and not (id = any($2))`, ep, keep)
	if err != nil {
		return fmt.Errorf("storage: retire superseded tasks of endpoint %q: %w", ep, err)
	}
	if added+tag.RowsAffected() > 0 {
		if _, err := tx.Exec(ctx, `update endpoint set updated_at = now() where id = $1`, ep); err != nil {
			return fmt.Errorf("storage: bump endpoint %q after re-derive: %w", ep, err)
		}
		if err := notifyWorklistChanged(ctx, tx, ep); err != nil {
			return err
		}
	}
	return nil
}

// specOrNull binds an optional jsonb spec: empty stores SQL NULL, mirroring
// what nilIfEmpty does for text columns.
func specOrNull(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

// secretRefsOf maps a driver task's secret inputs to the secret rows the
// attach recorded: the spec says which inputs are secret, the endpoint's
// stored inputs say which secret each references (by name).
func secretRefsOf(driverSpec, endpointInputs []byte) (map[string]string, error) {
	sp, err := driver.Parse(driverSpec)
	if err != nil {
		return nil, fmt.Errorf("stored driver spec does not parse: %w", err)
	}
	return secretRefsFrom(sp, endpointInputs)
}

// secretRefsFrom is secretRefsOf over a spec already parsed, for a caller
// resolving many endpoints of one driver (the worklist parses each driver once).
func secretRefsFrom(sp *driver.Spec, endpointInputs []byte) (map[string]string, error) {
	var inputs map[string]string
	if len(endpointInputs) > 0 {
		if err := json.Unmarshal(endpointInputs, &inputs); err != nil {
			return nil, fmt.Errorf("stored endpoint inputs do not parse: %w", err)
		}
	}
	refs := map[string]string{}
	for _, in := range sp.Inputs {
		if in.Kind != "secret" {
			continue
		}
		if ref, ok := inputs[in.Name]; ok && ref != "" {
			refs[in.Name] = ref
		}
	}
	return refs, nil
}
