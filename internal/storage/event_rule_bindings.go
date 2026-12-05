package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// EventRuleBinding binds a component event rule to one point (#3252, #3254):
// a product (every component of it), a component, or a transport (every
// endpoint on it; an official rule only). The rule applies on a component a
// binding reaches, and a binding may override the rule's enabled, severity,
// criteria and sustains there; the most specific binding wins, field by
// field (component, then product or transport, then the rule). Official is a
// binding the boot seed ships: overridden, never deleted.
type EventRuleBinding struct {
	ID            string
	RuleID        string
	Rule          string
	RuleNamespace string
	// Point is which of Product, Component and Transport the binding names.
	Point            string
	ProductID        string
	Product          string
	ProductNamespace string
	ComponentID      string
	Component        string
	Transport        string
	Overrides        EventRuleOverrides
	Official         bool
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// EventRuleOverrides are a binding's overrides of its rule; nil inherits.
type EventRuleOverrides struct {
	Enabled      *bool
	Severity     *string
	Fire         *rules.Criteria
	Clear        *rules.Criteria
	FireSustain  *time.Duration
	ClearSustain *time.Duration
}

// EventRuleBindingSpec is a binding to make: exactly one of Product (a name
// or namespace/name), Component (a name) and Transport, and any overrides.
type EventRuleBindingSpec struct {
	Product   string
	Component string
	Transport string
	Overrides EventRuleOverrides
	// VariableRead is the caller's variable read scope (#3255): criteria
	// reading a variable need it over every owner they evaluate on
	// (ErrCriteriaVariableForbidden). It grants nothing else.
	VariableRead scope.Set
}

// PatchField is one field of a PATCH: unset leaves it, set with a nil Value
// clears it (an override back to inheriting), set with a value sets it.
type PatchField[T any] struct {
	Set   bool
	Value *T
}

func (f PatchField[T]) apply(to **T) {
	if f.Set {
		*to = f.Value
	}
}

// EventRuleBindingPatch carries an override update.
type EventRuleBindingPatch struct {
	Enabled      PatchField[bool]
	Severity     PatchField[string]
	Fire         PatchField[rules.Criteria]
	Clear        PatchField[rules.Criteria]
	FireSustain  PatchField[time.Duration]
	ClearSustain PatchField[time.Duration]
	// VariableRead is the caller's variable read scope (#3255): criteria
	// reading a variable need it over every owner they evaluate on
	// (ErrCriteriaVariableForbidden). It grants nothing else.
	VariableRead scope.Set
}

// Event rule binding sentinels. ErrEventRuleBindingUnfit wraps a message
// naming the key the point does not report.
var (
	ErrEventRuleBindingNotFound = errors.New("storage: event rule binding not found")
	ErrEventRuleBindingExists   = errors.New("storage: the rule is already bound there")
	ErrEventRuleBindingOfficial = errors.New("storage: a shipped binding cannot be deleted; disable it with an override")
	ErrEventRuleBindingInvalid  = errors.New("storage: event rule binding is invalid")
	ErrEventRuleBindingUnfit    = errors.New("storage: the rule does not fit there")
)

func invalidBinding(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrEventRuleBindingInvalid, fmt.Sprintf(format, a...))
}

const bindingSelect = `select b.id::text, b.rule_id::text, r.name, r.namespace,
	coalesce(b.product_id::text, ''), coalesce(p.name, ''), coalesce(p.namespace, ''),
	coalesce(b.component_id::text, ''), coalesce(c.name, ''), coalesce(b.transport, ''),
	b.enabled, b.severity, b.fire_criteria, b.clear_criteria,
	(extract(epoch from b.fire_sustain) * 1000000)::bigint, (extract(epoch from b.clear_sustain) * 1000000)::bigint,
	b.official, b.created_at, b.updated_at
	from component_event_rule_binding b join component_event_rule r on r.id = b.rule_id
	left join product p on p.id = b.product_id left join component c on c.id = b.component_id`

func scanBinding(row pgx.Row) (EventRuleBinding, error) {
	var b EventRuleBinding
	var fire, clear []byte
	var fireUs, clearUs *int64
	if err := row.Scan(&b.ID, &b.RuleID, &b.Rule, &b.RuleNamespace, &b.ProductID, &b.Product, &b.ProductNamespace,
		&b.ComponentID, &b.Component, &b.Transport, &b.Overrides.Enabled, &b.Overrides.Severity, &fire, &clear,
		&fireUs, &clearUs, &b.Official, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return b, err
	}
	switch {
	case b.ComponentID != "":
		b.Point = bindComponent
	case b.ProductID != "":
		b.Point = bindProduct
	default:
		b.Point = bindTransport
	}
	for _, c := range []struct {
		raw []byte
		to  **rules.Criteria
	}{{fire, &b.Overrides.Fire}, {clear, &b.Overrides.Clear}} {
		if len(c.raw) == 0 {
			continue
		}
		var v rules.Criteria
		if err := json.Unmarshal(c.raw, &v); err != nil {
			return b, fmt.Errorf("storage: binding %s criteria: %w", b.ID, err)
		}
		*c.to = &v
	}
	for _, s := range []struct {
		us *int64
		to **time.Duration
	}{{fireUs, &b.Overrides.FireSustain}, {clearUs, &b.Overrides.ClearSustain}} {
		if s.us != nil {
			d := time.Duration(*s.us) * time.Microsecond
			*s.to = &d
		}
	}
	return b, nil
}

// lockPoint takes the row a binding's point names before its rule's, the lock
// order newRuleEvaluator documents: a product's row FOR UPDATE (a component
// moving on or off it holds it FOR SHARE), a component's FOR NO KEY UPDATE
// (its move holds the same, and an ingest's key share passes it). A point
// that resolves to nothing locks nothing; resolvePoint refuses it after.
func lockPoint(ctx context.Context, tx pgx.Tx, productRef, componentRef string) error {
	switch {
	case productRef != "":
		var id string
		err := tx.QueryRow(ctx, `select x.id::text from `+refRows("product", productRef)+` x where x.`+catalogRefCol(productRef)+` = $1`, productRef).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("storage: resolve product %q: %w", productRef, err)
		}
		return lockProductRows(ctx, tx, "update", id)
	case componentRef != "":
		c, err := scopedByName(ctx, tx, componentConfig, componentRef)
		if err != nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `select 1 from component where id = $1::uuid for no key update`, c.ID); err != nil {
			return fmt.Errorf("storage: lock component %s: %w", c.Name, err)
		}
	}
	return nil
}

// lockBoundRule reads a rule by name FOR UPDATE, official or not: a binding
// write takes the rule's row first, the lock order newRuleEvaluator
// documents, so it serializes with every batch judging by the rule.
func lockBoundRule(ctx context.Context, tx pgx.Tx, name string) (EventRule, error) {
	r, err := scanEventRule(tx.QueryRow(ctx, `select `+eventRuleCols+` from component_event_rule where id = (select r.id from `+
		refRows("component_event_rule", name)+` r where r.`+catalogRefCol(name)+` = $1) for update`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrEventRuleNotFound
	}
	if err != nil {
		return r, fmt.Errorf("storage: read event rule %q: %w", name, err)
	}
	return r, nil
}

// reportedBySQL is whether the product row p reports the key $k (an SQL
// expression): its contract declares it, or its driver emits it, bare or at
// an instance, or it is a platform product and the platform lands the key on
// its components (writerclass: a platform key is reserved, so no contract
// declares it, ADR-0161).
func reportedBySQL(k string) string {
	return `((p.namespace = 'builtin' and p.name = '` + ServerProductName + `' and ` + k + ` = any(` + textArrayLiteral(writerclass.ServerComponentKeys()) + `))
		or (p.namespace = 'builtin' and p.name = '` + OutpostProductName + `' and ` + k + ` = any(` + textArrayLiteral(writerclass.OutpostComponentKeys()) + `))
		or exists (select 1 from product_property pp join property_type t on t.id = pp.property_type_id where pp.product_id = p.id and t.name = ` + k + `)
		or exists (select 1 from product_metric pm join metric_type t on t.id = pm.metric_type_id where pm.product_id = p.id and t.name = ` + k + `)
		or exists (select 1 from driver d
			cross join lateral jsonb_array_elements(coalesce(d.spec->'polls', '[]'::jsonb) || coalesce(d.spec->'listeners', '[]'::jsonb)) f
			cross join lateral jsonb_array_elements(coalesce(f->'emits', '[]'::jsonb)) e
			where d.id = p.driver_id and (e->>'name' = ` + k + ` or left(e->>'name', length(` + k + `) + 1) = ` + k + ` || '[')))`
}

// fitsProduct reports whether a rule's key is one the product's components
// report: a key the product's contract declares or its driver emits, a probe
// key (every endpoint is probed, whatever its product), or a key a component
// calc rule derives.
func fitsProduct(ctx context.Context, q querier, productID, key string) (bool, error) {
	if probekeys.IsNative(key) {
		return true, nil
	}
	var ok bool
	if err := q.QueryRow(ctx, `select exists (select 1 from product p where p.id = $1::uuid and `+reportedBySQL("$2")+`)
		or exists (select 1 from calc_rule c left join property_type pt on pt.id = c.output_property_type_id
			left join metric_type mt on mt.id = c.output_metric_type_id
			where c.owner_kind = 'component' and coalesce(pt.name, mt.name) = $2)`, productID, key).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: whether a product reports %q: %w", key, err)
	}
	return ok, nil
}

// resolvedPoint is a binding's point, resolved in the write's transaction.
type resolvedPoint struct {
	kind                    string
	productID, componentID  string
	transport, display      string
	componentName, prodName string
}

// resolvePoint resolves a spec's one point and checks the rule fits it: a
// product must report the rule's key, a component likewise through its
// product or a driver one of its endpoints runs, and only an official rule on
// a probe key binds to a transport. A component
// takes the caller's update scope on it (read decides a refusal's kind).
func resolvePoint(ctx context.Context, tx pgx.Tx, r EventRule, spec EventRuleBindingSpec, read, action scope.Set, fit bool) (resolvedPoint, error) {
	var pt resolvedPoint
	n := 0
	for _, s := range []string{spec.Product, spec.Component, spec.Transport} {
		if s != "" {
			n++
		}
	}
	if n != 1 {
		return pt, invalidBinding("a binding names exactly one of product, component and transport")
	}
	switch {
	case spec.Component != "":
		c, err := resolveScoped(ctx, tx, componentConfig, spec.Component, read, action)
		if err != nil {
			return pt, err
		}
		pt = resolvedPoint{kind: bindComponent, componentID: c.ID, componentName: c.Name, display: "component " + c.Name}
		if c.ProductID != nil {
			pt.productID = *c.ProductID
		}
	case spec.Product != "":
		// A product binding reaches every component of the product,
		// wherever it sits, so it takes an all-scope grant, as a rule write
		// does.
		if !action.All {
			return pt, ErrEventRuleForbidden
		}
		err := tx.QueryRow(ctx, `select p.id::text, p.name from `+refRows("product", spec.Product)+` p where p.`+catalogRefCol(spec.Product)+` = $1`,
			spec.Product).Scan(&pt.productID, &pt.prodName)
		if errors.Is(err, pgx.ErrNoRows) {
			return pt, invalidBinding("product %q does not exist", spec.Product)
		}
		if err != nil {
			return pt, fmt.Errorf("storage: resolve product %q: %w", spec.Product, err)
		}
		pt.kind, pt.display = bindProduct, "product "+pt.prodName
	default:
		// A transport binding reaches every endpoint on it, fleet-wide.
		if !action.All {
			return pt, ErrEventRuleForbidden
		}
		if !r.Official {
			return pt, invalidBinding("only an official rule binds to a transport; bind %s to products or components", r.Name)
		}
		tr, ok := transport.ByName(spec.Transport)
		if !ok {
			return pt, invalidBinding("transport %q is not one this server speaks", spec.Transport)
		}
		if fit && !slices.Contains(tr.ProbeKeys, r.SampleKey) {
			return pt, fmt.Errorf("%w: the %s probe does not report %q; bind the rule to the transports or products that do",
				ErrEventRuleBindingUnfit, spec.Transport, r.SampleKey)
		}
		return resolvedPoint{kind: bindTransport, transport: spec.Transport, display: "transport " + spec.Transport}, nil
	}
	if !fit {
		return pt, nil
	}
	ok, err := fitsProduct(ctx, tx, pt.productID, r.SampleKey)
	if err != nil {
		return pt, err
	}
	if !ok && pt.kind == bindComponent {
		// A component reports a key its own endpoints' drivers emit too,
		// whatever its product's driver.
		if err := tx.QueryRow(ctx, `select exists (select 1 from endpoint e join driver d on d.id = e.driver_id
			cross join lateral jsonb_array_elements(coalesce(d.spec->'polls', '[]'::jsonb) || coalesce(d.spec->'listeners', '[]'::jsonb)) f
			cross join lateral jsonb_array_elements(coalesce(f->'emits', '[]'::jsonb)) x
			where e.component = $1::uuid and (x->>'name' = $2 or left(x->>'name', length($2) + 1) = $2 || '['))`,
			pt.componentID, r.SampleKey).Scan(&ok); err != nil {
			return pt, fmt.Errorf("storage: whether a component reports %q: %w", r.SampleKey, err)
		}
	}
	if !ok {
		return pt, fmt.Errorf("%w: %s does not report %q (no contract declares it and no driver of it emits it)",
			ErrEventRuleBindingUnfit, pt.display, r.SampleKey)
	}
	return pt, nil
}

// prepareOverrides validates a binding's overrides against its rule: each
// sustain in range, the severity a level that exists, and criteria that
// compile on the rule's key (stored as their expression, as a rule's are)
// and agree with its sample window.
func prepareOverrides(ctx context.Context, q querier, r EventRule, ov *EventRuleOverrides) error {
	for _, d := range []*time.Duration{ov.FireSustain, ov.ClearSustain} {
		if d == nil {
			continue
		}
		if *d < 0 || *d > maxSustain {
			return invalidBinding("a sustain must be between 0s and %s", maxSustain)
		}
		if *d%time.Microsecond != 0 {
			return invalidBinding("a sustain is kept to the microsecond; %s is finer", *d)
		}
	}
	if ov.Severity != nil {
		var ok bool
		if err := q.QueryRow(ctx, `select exists (select 1 from severity_level where name = $1)`, *ov.Severity).Scan(&ok); err != nil {
			return fmt.Errorf("storage: check binding severity: %w", err)
		}
		if !ok {
			return invalidBinding("severity level %q does not exist", *ov.Severity)
		}
	}
	if ov.Fire == nil && ov.Clear == nil {
		return nil
	}
	fire, clear := r.FireCriteria, r.ClearCriteria
	if ov.Fire != nil {
		fire = *ov.Fire
	}
	if ov.Clear != nil {
		clear = ov.Clear
	}
	j, err := rules.Compile(r.SampleLane, r.dataType, fire, clear)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrEventRuleBindingInvalid, err)
	}
	if ov.Fire != nil {
		f := j.Fire()
		ov.Fire = &f
	}
	if ov.Clear != nil {
		ov.Clear = j.Clear()
	}
	e := r
	e.FireCriteria, e.ClearCriteria = fire, clear
	if err := checkSampleWindow(e, j); err != nil {
		return fmt.Errorf("%w: %w", ErrEventRuleBindingInvalid, err)
	}
	return nil
}

// checkOverridesOn holds every binding of r whose override carries criteria
// to r as an edit leaves it: the override's criteria (the rule's for a side
// it leaves) must compile on r's key and lane and agree with its sample
// window, so a rule edit never leaves a component judging criteria that no
// longer compile. A refusal names the binding (ErrEventRuleInvalid).
func checkOverridesOn(ctx context.Context, tx pgx.Tx, r EventRule) error {
	rows, err := tx.Query(ctx, bindingSelect+` where b.rule_id = $1::uuid and (b.fire_criteria is not null or b.clear_criteria is not null)
		order by b.id`, r.ID)
	if err != nil {
		return fmt.Errorf("storage: rule %s overrides: %w", r.Name, err)
	}
	bs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (EventRuleBinding, error) { return scanBinding(row) })
	if err != nil {
		return fmt.Errorf("storage: rule %s overrides: %w", r.Name, err)
	}
	for _, b := range bs {
		ov := EventRuleOverrides{Fire: b.Overrides.Fire, Clear: b.Overrides.Clear}
		if err := prepareOverrides(ctx, tx, r, &ov); err != nil {
			return invalidRule("the override on its binding to %s %s%s%s no longer fits the rule: %v; change or lift it first",
				b.Point, b.Product, b.Component, b.Transport, err)
		}
	}
	return nil
}

func overrideArgs(ov EventRuleOverrides) ([]any, error) {
	crit := func(c *rules.Criteria) (any, error) {
		if c == nil {
			return nil, nil
		}
		return json.Marshal(c)
	}
	us := func(d *time.Duration) any {
		if d == nil {
			return nil
		}
		return d.Microseconds()
	}
	fire, err := crit(ov.Fire)
	if err != nil {
		return nil, err
	}
	clear, err := crit(ov.Clear)
	if err != nil {
		return nil, err
	}
	return []any{ov.Enabled, ov.Severity, fire, clear, us(ov.FireSustain), us(ov.ClearSustain)}, nil
}

// bindingReach is the components a binding point reaches, in id order: the
// component, every component of the product, or every component with an
// endpoint on the transport.
func bindingReach(ctx context.Context, tx pgx.Tx, kind, productID, componentID, tr string) ([]string, error) {
	var rows pgx.Rows
	var err error
	switch kind {
	case bindComponent:
		return []string{componentID}, nil
	case bindProduct:
		rows, err = tx.Query(ctx, `select id::text from component where product_id = $1::uuid order by id`, productID)
	default:
		rows, err = tx.Query(ctx, `select distinct component::text from endpoint where transport = $1 order by 1`, tr)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: components a binding reaches: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// readRuleBindingsOf reads, per component, the bindings of one rule reaching
// it: a binding write's before (or after) picture.
func readRuleBindingsOf(ctx context.Context, tx pgx.Tx, ruleID string, comps []string) (map[string][]bindingRow, error) {
	out := make(map[string][]bindingRow, len(comps))
	for _, c := range comps {
		rows, err := readBindings(ctx, tx, c, ruleID)
		if err != nil {
			return nil, err
		}
		out[c] = rows
	}
	return out, nil
}

// settleBindingWrite rebinds each component a binding write reached, from
// its bindings before the write to those after (rebind), in the write's
// transaction; a disabled rule evaluates nowhere either side.
func (p *PG) settleBindingWrite(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, comps []string, before map[string][]bindingRow) error {
	if !r.Enabled || len(comps) == 0 {
		return nil
	}
	now, err := dbNow(ctx, tx)
	if err != nil {
		return err
	}
	m := newRuleMatcher(p, nil)
	for _, c := range comps {
		after, err := readBindings(ctx, tx, c, r.ID)
		if err != nil {
			return err
		}
		o, err := m.ownerFacts(ctx, tx, c)
		if err != nil {
			return err
		}
		if err := p.rebind(ctx, tx, actorID, r, o, before[c], after, now); err != nil {
			return err
		}
	}
	return nil
}

func mapBindingWriteErr(err error) error {
	if isUniqueViolation(err) {
		return ErrEventRuleBindingExists
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return invalidBinding("a level or point the binding names does not exist")
	}
	return fmt.Errorf("storage: write event rule binding: %w", err)
}

// getBinding reads one binding by id.
func getBinding(ctx context.Context, q querier, id string) (EventRuleBinding, error) {
	b, err := scanBinding(q.QueryRow(ctx, bindingSelect+` where b.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrEventRuleBindingNotFound
	}
	return b, err
}

// CreateEventRuleBinding binds a rule to a product, a component or a
// transport, with any overrides, audited. The rule must fit the point
// (resolvePoint); a component binding takes the caller's update scope on the
// component (read picks the refusal), and a product binding or a transport
// binding an all-scope grant (ErrEventRuleForbidden), since either reaches
// components past any one scope. Every component the binding reaches is
// rebound in the same transaction, so a condition already holding opens
// without waiting for a sample.
func (p *PG) CreateEventRuleBinding(ctx context.Context, actorID, rule string, spec EventRuleBindingSpec, read, action scope.Set) (*EventRuleBinding, error) {
	return p.createBinding(ctx, actorID, rule, spec, read, action, true)
}

// createBinding is CreateEventRuleBinding, its fit check skipped when fit is
// false (a test binding a rule on a key no catalog row declares).
func (p *PG) createBinding(ctx context.Context, actorID, rule string, spec EventRuleBindingSpec, read, action scope.Set, fit bool) (*EventRuleBinding, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin bind event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The names its override reads, locked first (rule_variables.go).
	if err := lockVariableNames(ctx, tx, criteriaSources(spec.Overrides.Fire, spec.Overrides.Clear)...); err != nil {
		return nil, err
	}
	if err := lockPoint(ctx, tx, spec.Product, spec.Component); err != nil {
		return nil, err
	}
	r, err := lockBoundRule(ctx, tx, rule)
	if err != nil {
		return nil, err
	}
	pt, err := resolvePoint(ctx, tx, r, spec, read, action, fit)
	if err != nil {
		return nil, err
	}
	ov := spec.Overrides
	if err := prepareOverrides(ctx, tx, r, &ov); err != nil {
		return nil, err
	}
	vars, err := bindingVariables(ctx, tx, r, ov, spec.VariableRead, pt.componentID)
	if err != nil {
		return nil, err
	}
	comps, err := bindingReach(ctx, tx, pt.kind, pt.productID, pt.componentID, pt.transport)
	if err != nil {
		return nil, err
	}
	before, err := readRuleBindingsOf(ctx, tx, r.ID, comps)
	if err != nil {
		return nil, err
	}
	args, err := overrideArgs(ov)
	if err != nil {
		return nil, err
	}
	var productID, componentID any
	switch pt.kind {
	case bindProduct:
		productID = pt.productID
	case bindComponent:
		componentID = pt.componentID
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into component_event_rule_binding (rule_id, product_id, component_id, transport,
			enabled, severity, fire_criteria, clear_criteria, fire_sustain, clear_sustain)
		values ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8,
			make_interval(secs => $9::float8 / 1000000), make_interval(secs => $10::float8 / 1000000))
		returning id::text`, append([]any{r.ID, productID, componentID, nullIfEmpty(pt.transport)}, args...)...).Scan(&id); err != nil {
		return nil, mapBindingWriteErr(err)
	}
	if err := writeVariableReads(ctx, tx, componentVariableReads, r.ID, id, vars); err != nil {
		return nil, err
	}
	created, err := getBinding(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err := p.settleBindingWrite(ctx, tx, actorID, r, comps, before); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "event_rule_binding", created.ID, nil, created); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit bind event rule: %w", err)
	}
	return &created, nil
}

// resolveBinding finds one of a rule's bindings by ref: its uuid, or its
// point written <point>:<name> (product:<name or namespace/name>,
// component:<name>, transport:<name>). A component binding on a component
// outside read reads as not found.
func resolveBinding(ctx context.Context, tx pgx.Tx, r EventRule, ref string, read scope.Set) (EventRuleBinding, error) {
	var where string
	var arg any = ref
	kind, name, pointed := strings.Cut(ref, ":")
	switch {
	case !pointed:
		where = `b.id::text = $2`
	case kind == bindTransport:
		where, arg = `b.transport = $2`, name
	case kind == bindComponent:
		where, arg = `c.name = $2`, name
	case kind == bindProduct:
		where, arg = `b.product_id = (select x.id from `+refRows("product", name)+` x where x.`+catalogRefCol(name)+` = $2)`, name
	default:
		return EventRuleBinding{}, ErrEventRuleBindingNotFound
	}
	b, err := scanBinding(tx.QueryRow(ctx, bindingSelect+` where b.rule_id = $1::uuid and `+where, r.ID, arg))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrEventRuleBindingNotFound
	}
	if err != nil {
		return b, fmt.Errorf("storage: read event rule binding: %w", err)
	}
	if b.Point == bindComponent {
		ok, err := inScopeTree(ctx, tx, componentTable, b.ComponentID, read)
		if err != nil {
			return b, err
		}
		if !ok {
			return b, ErrEventRuleBindingNotFound
		}
	}
	return b, nil
}

// lockBindingForWrite resolves a binding of a rule (both by ref) for a write,
// the rule's row first: a component binding takes the caller's update scope
// on its component (ErrComponentForbidden when it is readable but not
// writable).
func lockBindingForWrite(ctx context.Context, tx pgx.Tx, rule, ref string, read, action scope.Set) (EventRule, EventRuleBinding, error) {
	// The binding's point row before the rule's (lockPoint), read unlocked
	// first to learn which.
	var ruleID string
	err := tx.QueryRow(ctx, `select r.id::text from `+refRows("component_event_rule", rule)+` r where r.`+catalogRefCol(rule)+` = $1`, rule).Scan(&ruleID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return EventRule{}, EventRuleBinding{}, fmt.Errorf("storage: read event rule %q: %w", rule, err)
	}
	if err == nil {
		if pre, err := resolveBinding(ctx, tx, EventRule{ID: ruleID}, ref, scope.Set{All: true}); err == nil {
			switch pre.Point {
			case bindProduct:
				err = lockProductRows(ctx, tx, "update", pre.ProductID)
			case bindComponent:
				_, err = tx.Exec(ctx, `select 1 from component where id = $1::uuid for no key update`, pre.ComponentID)
			}
			if err != nil {
				return EventRule{}, EventRuleBinding{}, fmt.Errorf("storage: lock a binding's point: %w", err)
			}
		}
	}
	r, err := lockBoundRule(ctx, tx, rule)
	if err != nil {
		return r, EventRuleBinding{}, err
	}
	b, err := resolveBinding(ctx, tx, r, ref, read)
	if err != nil {
		return r, b, err
	}
	// A product or transport binding reaches past any one scope, so its
	// override and delete take an all-scope grant, as its create does.
	if b.Point != bindComponent && !action.All {
		return r, b, ErrEventRuleForbidden
	}
	if b.Point == bindComponent {
		ok, err := inScopeTree(ctx, tx, componentTable, b.ComponentID, action)
		if err != nil {
			return r, b, err
		}
		if !ok {
			return r, b, ErrComponentForbidden
		}
	}
	if _, err := tx.Exec(ctx, `select 1 from component_event_rule_binding where id = $1::uuid for update`, b.ID); err != nil {
		return r, b, fmt.Errorf("storage: lock event rule binding: %w", err)
	}
	return r, b, nil
}

// UpdateEventRuleBinding patches a binding's overrides (an unset field is
// unchanged, a cleared one inherits again), audited. An official rule's
// bindings, shipped ones included, take overrides: override yes, edit never.
// Every component the binding reaches is rebound in the same transaction: an
// override changing the criteria, the severity or a sustain re-judges there,
// and one disabling it ends what it held.
func (p *PG) UpdateEventRuleBinding(ctx context.Context, actorID, rule, binding string, patch EventRuleBindingPatch, read, action scope.Set) (*EventRuleBinding, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update event rule binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The names the patch's criteria read, locked first (rule_variables.go).
	if err := lockVariableNames(ctx, tx, criteriaSources(patch.Fire.Value, patch.Clear.Value)...); err != nil {
		return nil, err
	}
	r, old, err := lockBindingForWrite(ctx, tx, rule, binding, read, action)
	if err != nil {
		return nil, err
	}
	ov := old.Overrides
	patch.Enabled.apply(&ov.Enabled)
	patch.Severity.apply(&ov.Severity)
	patch.Fire.apply(&ov.Fire)
	patch.Clear.apply(&ov.Clear)
	patch.FireSustain.apply(&ov.FireSustain)
	patch.ClearSustain.apply(&ov.ClearSustain)
	// Only what the patch set is validated: an override kept as stored was
	// valid when written.
	check := EventRuleOverrides{}
	if patch.Severity.Set {
		check.Severity = ov.Severity
	}
	if patch.FireSustain.Set || patch.ClearSustain.Set {
		check.FireSustain, check.ClearSustain = ov.FireSustain, ov.ClearSustain
	}
	if patch.Fire.Set || patch.Clear.Set {
		check.Fire, check.Clear = ov.Fire, ov.Clear
	}
	if err := prepareOverrides(ctx, tx, r, &check); err != nil {
		return nil, err
	}
	if patch.Fire.Set || patch.Clear.Set {
		ov.Fire, ov.Clear = check.Fire, check.Clear
	}
	if sameRuleJSON(ov, old.Overrides) {
		return &old, nil
	}
	var vars []string
	criteria := patch.Fire.Set || patch.Clear.Set
	if criteria {
		if vars, err = bindingVariables(ctx, tx, r, ov, patch.VariableRead, old.ComponentID); err != nil {
			return nil, err
		}
	}
	comps, err := bindingReach(ctx, tx, old.Point, old.ProductID, old.ComponentID, old.Transport)
	if err != nil {
		return nil, err
	}
	before, err := readRuleBindingsOf(ctx, tx, r.ID, comps)
	if err != nil {
		return nil, err
	}
	args, err := overrideArgs(ov)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `update component_event_rule_binding set enabled = $2, severity = $3, fire_criteria = $4, clear_criteria = $5,
			fire_sustain = make_interval(secs => $6::float8 / 1000000), clear_sustain = make_interval(secs => $7::float8 / 1000000),
			updated_at = clock_timestamp()
		where id = $1::uuid`, append([]any{old.ID}, args...)...); err != nil {
		return nil, mapBindingWriteErr(err)
	}
	if criteria {
		if err := writeVariableReads(ctx, tx, componentVariableReads, r.ID, old.ID, vars); err != nil {
			return nil, err
		}
	}
	updated, err := getBinding(ctx, tx, old.ID)
	if err != nil {
		return nil, err
	}
	if err := p.settleBindingWrite(ctx, tx, actorID, r, comps, before); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "event_rule_binding", old.ID, old, updated); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update event rule binding: %w", err)
	}
	return &updated, nil
}

// DeleteEventRuleBinding removes a binding, audited, and releases what the
// rule held on every component it reached and no longer does (each firing
// ended with its clear event and the alarm it resolves). A shipped binding
// is refused (ErrEventRuleBindingOfficial): it is disabled with an override.
func (p *PG) DeleteEventRuleBinding(ctx context.Context, actorID, rule, binding string, read, action scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete event rule binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, old, err := lockBindingForWrite(ctx, tx, rule, binding, read, action)
	if err != nil {
		return err
	}
	if old.Official {
		return ErrEventRuleBindingOfficial
	}
	comps, err := bindingReach(ctx, tx, old.Point, old.ProductID, old.ComponentID, old.Transport)
	if err != nil {
		return err
	}
	before, err := readRuleBindingsOf(ctx, tx, r.ID, comps)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from component_event_rule_binding where id = $1::uuid`, old.ID); err != nil {
		return fmt.Errorf("storage: delete event rule binding: %w", err)
	}
	if err := p.settleBindingWrite(ctx, tx, actorID, r, comps, before); err != nil {
		return err
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "event_rule_binding", old.ID, old, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListEventRuleBindings lists a rule's bindings (official rules' included),
// product and transport bindings first, each point by name. A component
// binding is listed only on a component the visible read scope admits.
func (p *PG) ListEventRuleBindings(ctx context.Context, rule string, visible scope.Set) ([]EventRuleBinding, error) {
	var id string
	err := p.pool.QueryRow(ctx, `select r.id::text from `+refRows("component_event_rule", rule)+` r where r.`+catalogRefCol(rule)+` = $1`, rule).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEventRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read event rule %q: %w", rule, err)
	}
	f := newReadFilter(componentTable, visible, 2)
	rows, err := p.pool.Query(ctx, f.With+bindingSelect+` where b.rule_id = $1::uuid and (b.component_id is null or `+f.Pred("b.component_id")+`)
		order by (b.component_id is not null), coalesce(b.transport, p.name, c.name), b.id`, append([]any{id}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: list event rule bindings: %w", err)
	}
	defer rows.Close()
	out := []EventRuleBinding{}
	for rows.Next() {
		b, err := scanBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// GetEventRuleBinding reads one of a rule's bindings by ref (its uuid, or
// its point), a component binding only on a component the visible read
// scope admits.
func (p *PG) GetEventRuleBinding(ctx context.Context, rule, ref string, visible scope.Set) (*EventRuleBinding, error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("storage: begin read event rule binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, err := scanEventRule(tx.QueryRow(ctx, `select `+eventRuleCols+` from `+refRows("component_event_rule", rule)+` r
		where r.`+catalogRefCol(rule)+` = $1`, rule))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEventRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read event rule %q: %w", rule, err)
	}
	b, err := resolveBinding(ctx, tx, r, ref, visible)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// EffectiveEventRule is a rule as it applies at a product or a component:
// Rule carries the merged values (Rule.Enabled is whether it evaluates
// there, Rule.CriteriaError why its merged criteria do not compile, when
// they do not), Fields where each overridable field came from, and BoundVia the
// points binding it there (component, product, transport:<name>).
type EffectiveEventRule struct {
	Rule     EventRule
	Fields   map[string]EffectiveField
	BoundVia []string
}

// effectiveFields names each overridable field's source at levels (most
// specific first), through the merge both tiers share (fieldProvenance).
func effectiveFields(levels []*bindingRow) map[string]EffectiveField {
	bl := make([]*boundLevel, len(levels))
	for i, b := range levels {
		if b == nil {
			continue
		}
		bl[i] = &boundLevel{level: b.Level, bindingID: b.ID, sets: map[string]bool{
			"enabled": b.Enabled != nil, "severity": b.Severity != nil, "fire_criteria": b.Fire != nil,
			"clear_criteria": b.Clear != nil, "fire_sustain": b.FireUs != nil, "clear_sustain": b.ClearUs != nil,
		}}
	}
	return fieldProvenance(overrideFields, bl)
}

// rulesByID reads rules by id, in name order.
func rulesByID(ctx context.Context, q querier, ids []string) ([]EventRule, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `select `+ruleCols("r.")+` from component_event_rule r where r.id = any($1::uuid[]) order by r.name, r.namespace`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read bound rules: %w", err)
	}
	defer rows.Close()
	var out []EventRule
	for rows.Next() {
		r, err := scanEventRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// EffectiveEventRulesForProduct is every rule bound to a product, as its
// product binding makes it. A catalog read, like the product: no scope.
func (p *PG) EffectiveEventRulesForProduct(ctx context.Context, product string) ([]EffectiveEventRule, error) {
	var id string
	err := p.pool.QueryRow(ctx, `select x.id::text from `+refRows("product", product)+` x where x.`+catalogRefCol(product)+` = $1`, product).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTypeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read product %q: %w", product, err)
	}
	var raw []byte
	if err := p.pool.QueryRow(ctx, `select coalesce(jsonb_agg(`+bindingJSONSQL("null::uuid")+` order by b.id), '[]'::jsonb)
		from component_event_rule_binding b where b.product_id = $1::uuid`, id).Scan(&raw); err != nil {
		return nil, fmt.Errorf("storage: product %q bindings: %w", product, err)
	}
	rows, err := decodeBindings(raw)
	if err != nil {
		return nil, err
	}
	rs, err := rulesByID(ctx, p.pool, boundRuleIDs(rows))
	if err != nil {
		return nil, err
	}
	out := []EffectiveEventRule{}
	for _, r := range rs {
		levels := levelsFor(rows, r, "")
		e, _ := effectiveRule(r, levels)
		p.withCriteriaNotes(&e)
		out = append(out, EffectiveEventRule{Rule: e, Fields: effectiveFields(levels), BoundVia: []string{bindProduct}})
	}
	return out, nil
}

// EffectiveEventRulesForComponent is every rule bound to a component (its
// own binding, its product's, or a transport one of its endpoints is on), as
// those bindings make it, the component addressed by name within the read
// scope. A rule bound through more than one transport merges the first
// transport's binding by name, since a transport's override applies only to
// samples on that transport's endpoint.
func (p *PG) EffectiveEventRulesForComponent(ctx context.Context, component string, read scope.Set) ([]EffectiveEventRule, error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("storage: begin effective rules: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	c, err := scopedByNameInScope(ctx, tx, componentConfig, component, componentConfig.resource, read)
	if err != nil {
		return nil, err
	}
	rows, err := readComponentBindings(ctx, tx, c.ID)
	if err != nil {
		return nil, err
	}
	rs, err := rulesByID(ctx, tx, boundRuleIDs(rows))
	if err != nil {
		return nil, err
	}
	out := []EffectiveEventRule{}
	for _, r := range rs {
		var via []string
		instance := ""
		for _, b := range rows {
			if b.Rule != r.ID {
				continue
			}
			switch b.Level {
			case bindTransport:
				if !r.Official || len(b.Endpoints) == 0 {
					continue
				}
				via = append(via, bindTransport+":"+b.Transport)
				if instance == "" {
					instance = b.Endpoints[0]
				}
			default:
				via = append(via, b.Level)
			}
		}
		if len(via) == 0 {
			continue
		}
		slices.Sort(via)
		levels := levelsFor(rows, r, instance)
		e, _ := effectiveRule(r, levels)
		p.withCriteriaNotes(&e)
		out = append(out, EffectiveEventRule{Rule: e, Fields: effectiveFields(levels), BoundVia: via})
	}
	return out, nil
}

// BindOfficialEventRules binds each official rule to the products of a
// namespace that report its key (their contract declares it or their driver
// emits it), and an official rule on a probe key to every transport whose
// probe lands it (transport.Probing, udp included):
// the boot seed's shipped bindings (builtin), and the lab's on its own
// products (local). Insert only: a binding already there, and every
// override on it, is left exactly as it is, and an operator's deleted
// binding of an official rule comes back only for an official binding (which
// cannot be deleted). Each rule's new bindings rebind the components they
// reach in the rule's transaction, unaudited, as the seed's writes are.
func (p *PG) BindOfficialEventRules(ctx context.Context, namespace string) error {
	rows, err := p.pool.Query(ctx, `select id::text from component_event_rule where official order by name`)
	if err != nil {
		return fmt.Errorf("storage: official event rules: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: official event rules: %w", err)
	}
	for _, id := range ids {
		if err := p.bindOfficialRule(ctx, id, namespace); err != nil {
			return err
		}
	}
	return nil
}

func (p *PG) bindOfficialRule(ctx context.Context, rule, namespace string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin bind official rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The products it will bind, FOR UPDATE, before the rule's row (lockPoint).
	var key string
	if err := tx.QueryRow(ctx, `select sample_key from component_event_rule where id = $1::uuid`, rule).Scan(&key); err != nil {
		return fmt.Errorf("storage: read official rule %s: %w", rule, err)
	}
	if len(transport.Probing(key)) == 0 {
		if _, err := tx.Exec(ctx, `select 1 from product p where p.namespace = $1 and `+reportedBySQL("$2")+` order by p.id for update`,
			namespace, key); err != nil {
			return fmt.Errorf("storage: lock the products %s binds: %w", rule, err)
		}
	}
	r, err := lockBoundRule(ctx, tx, rule)
	if err != nil {
		return err
	}
	type added struct{ id, kind, productID, transport string }
	var adds []added
	var q pgx.Rows
	if probing := transport.Probing(r.SampleKey); len(probing) > 0 {
		q, err = tx.Query(ctx, `insert into component_event_rule_binding (rule_id, transport, official)
			select $1::uuid, t, true from unnest($2::text[]) t
			on conflict (rule_id, transport) where transport is not null do nothing
			returning id::text, 'transport', '', transport`, r.ID, probing)
	} else {
		q, err = tx.Query(ctx, `insert into component_event_rule_binding (rule_id, product_id, official)
			select $1::uuid, p.id, true from product p where p.namespace = $2 and `+reportedBySQL("$3")+`
			order by p.id
			on conflict (rule_id, product_id) where product_id is not null do nothing
			returning id::text, 'product', product_id::text, ''`, r.ID, namespace, r.SampleKey)
	}
	if err != nil {
		return fmt.Errorf("storage: bind official rule %s: %w", r.Name, err)
	}
	for q.Next() {
		var a added
		if err := q.Scan(&a.id, &a.kind, &a.productID, &a.transport); err != nil {
			q.Close()
			return err
		}
		adds = append(adds, a)
	}
	q.Close()
	if err := q.Err(); err != nil {
		return fmt.Errorf("storage: bind official rule %s: %w", r.Name, err)
	}
	if len(adds) == 0 || !r.Enabled {
		return tx.Commit(ctx)
	}
	// Rebind what the new bindings reach: before is the bindings without
	// them, after with them.
	fresh := map[string]bool{}
	var comps []string
	for _, a := range adds {
		fresh[a.id] = true
		cs, err := bindingReach(ctx, tx, a.kind, a.productID, "", a.transport)
		if err != nil {
			return err
		}
		comps = append(comps, cs...)
	}
	slices.Sort(comps)
	comps = slices.Compact(comps)
	after, err := readRuleBindingsOf(ctx, tx, r.ID, comps)
	if err != nil {
		return err
	}
	before := make(map[string][]bindingRow, len(after))
	for c, rows := range after {
		for _, b := range rows {
			if !fresh[b.ID] {
				before[c] = append(before[c], b)
			}
		}
	}
	if err := p.settleBindingWrite(ctx, tx, "", r, comps, before); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UnboundOfficialEventRules names the official rules no binding reaches, in
// name order: a shipped rule that would never evaluate.
func (p *PG) UnboundOfficialEventRules(ctx context.Context) ([]string, error) {
	rows, err := p.pool.Query(ctx, `select r.name from component_event_rule r where r.official
		and not exists (select 1 from component_event_rule_binding b where b.rule_id = r.id) order by r.name`)
	if err != nil {
		return nil, fmt.Errorf("storage: unbound official rules: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
