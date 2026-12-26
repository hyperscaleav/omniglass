package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The binding points every rule kind shares (#3224, #3252, #3253, #3256): a
// component rule, event or calc, binds to a product (every component built
// from it) or a component; a system rule, event or calc, to a standard (every
// system built to it) or a system. Resolving a point, its scope check and its
// lock are one thing whatever the rule kind; what a rule needs of the point to
// fit it (a key the product reports, a slot the standard declares) is the
// kind's own.

// bindingErrs are the sentinels a rule kind refuses a point with: forbidden
// for a broad point (a product or standard) written without an all-scope
// grant, invalid for a point that does not resolve.
type bindingErrs struct {
	forbidden, invalid error
}

var (
	eventBindingErrs       = bindingErrs{forbidden: ErrEventRuleForbidden, invalid: ErrEventRuleBindingInvalid}
	systemEventBindingErrs = bindingErrs{forbidden: ErrSystemEventRuleForbidden, invalid: ErrSystemEventRuleBindingInvalid}
	calcBindingErrs        = bindingErrs{forbidden: ErrCalcRuleForbidden, invalid: ErrCalcRuleBindingInvalid}
)

func (e bindingErrs) refuse(format string, a ...any) error {
	return fmt.Errorf("%w: %s", e.invalid, fmt.Sprintf(format, a...))
}

// resolvedPoint is a component rule binding's point, resolved in the write's
// transaction.
type resolvedPoint struct {
	kind                    string
	productID, componentID  string
	transport, display      string
	componentName, prodName string
}

// resolveComponentPoint resolves a product (a name or namespace/name) or a
// component (a name), exactly one: a product binding reaches every component
// of the product wherever it sits, so it takes an all-scope grant, as a rule
// write does; a component binding the caller's update scope on the component
// (read decides a refusal's kind).
func resolveComponentPoint(ctx context.Context, tx pgx.Tx, product, component string, read, action scope.Set, errs bindingErrs) (resolvedPoint, error) {
	var pt resolvedPoint
	if (product == "") == (component == "") {
		return pt, errs.refuse("a binding names exactly one of product and component")
	}
	if component != "" {
		c, err := resolveScoped(ctx, tx, componentConfig, component, read, action)
		if errors.Is(err, ErrComponentNotFound) {
			return pt, fmt.Errorf("%w: %q", ErrComponentNotFound, component)
		}
		if err != nil {
			return pt, err
		}
		pt = resolvedPoint{kind: bindComponent, componentID: c.ID, componentName: c.Name, display: "component " + c.Name}
		if c.ProductID != nil {
			pt.productID = *c.ProductID
		}
		return pt, nil
	}
	if !action.All {
		return pt, errs.forbidden
	}
	err := tx.QueryRow(ctx, `select p.id::text, p.name from `+refRows("product", product)+` p where p.`+catalogRefCol(product)+` = $1`,
		product).Scan(&pt.productID, &pt.prodName)
	if errors.Is(err, pgx.ErrNoRows) {
		return pt, errs.refuse("product %q does not exist", product)
	}
	if err != nil {
		return pt, fmt.Errorf("storage: resolve product %q: %w", product, err)
	}
	pt.kind, pt.display = bindProduct, "product "+pt.prodName
	return pt, nil
}

// resolveBindingOwner resolves the owner a binding's ref names by name
// (component:<name>, system:<name>) as a bind resolves its point
// (resolveScoped): in the caller's read scope, a name two readable owners
// share refused as ambiguous (*ErrAmbiguousName), one outside read or
// nowhere the binding's notFound. The binding is then matched by the
// resolved id, never by the name (#3329), in every rule tier.
func resolveBindingOwner(ctx context.Context, q querier, tbl scopeTable, name string, read scope.Set, notFound error) (string, error) {
	var id string
	var err error
	if tbl == systemTable {
		var s *System
		if s, err = resolveScoped(ctx, q, systemConfig, name, read, read); err == nil {
			id = s.ID
		}
	} else {
		var c *Component
		if c, err = resolveScoped(ctx, q, componentConfig, name, read, read); err == nil {
			id = c.ID
		}
	}
	if errors.Is(err, ErrComponentNotFound) || errors.Is(err, ErrSystemNotFound) {
		return "", notFound
	}
	return id, err
}

// pointReports is whether a key is one the components a product or component
// point reaches report: a key a transport's probe lands where they have an
// endpoint on that transport, a key the product's contract declares or its
// driver emits, an outpost observation every endpoint carries, or a key a
// component calc rule derives (fitsProduct);
// a component also reports a key its own endpoints' drivers emit, whatever
// its product's driver, and a key a component that manages it sends it
// (relayedTo). The fit check every component rule kind binds by.
func pointReports(ctx context.Context, q querier, pt resolvedPoint, key string) (bool, error) {
	// A key only some transports' probes land reaches only the components
	// with an endpoint on such a transport (#3257): tcp-connect-time fits the
	// products whose components answer tcp, never an snmp-only display. A
	// component binding counts that component's endpoints, a product
	// binding any of its components'. A key every probe lands
	// (endpoint-reachable) fits as any outpost observation does, endpoints
	// declared or not yet.
	if trs := transport.Probing(key); len(trs) > 0 && !landedByEveryProbe(key) {
		var ok bool
		var err error
		if pt.kind == bindComponent {
			err = q.QueryRow(ctx, `select exists (select 1 from endpoint e where e.component = $1::uuid and e.transport = any($2))`,
				pt.componentID, trs).Scan(&ok)
		} else {
			err = q.QueryRow(ctx, `select exists (select 1 from endpoint e join component c on c.id = e.component
				where c.product_id = $1::uuid and e.transport = any($2))`, pt.productID, trs).Scan(&ok)
		}
		if err != nil {
			return false, fmt.Errorf("storage: whether %s is probed for %q: %w", pt.display, key, err)
		}
		return ok, nil
	}
	ok, err := fitsProduct(ctx, q, pt.productID, key)
	if err != nil || ok || pt.kind != bindComponent {
		return ok, err
	}
	if err := q.QueryRow(ctx, `select exists (select 1 from endpoint e join driver d on d.id = e.driver_id
		cross join lateral jsonb_array_elements(coalesce(d.spec->'polls', '[]'::jsonb) || coalesce(d.spec->'listeners', '[]'::jsonb)) f
		cross join lateral jsonb_array_elements(coalesce(f->'emits', '[]'::jsonb)) x
		where e.component = $1::uuid and (x->>'name' = $2 or left(x->>'name', length($2) + 1) = $2 || '['))`,
		pt.componentID, key).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: whether a component reports %q: %w", key, err)
	}
	if ok {
		return true, nil
	}
	return relayedTo(ctx, q, pt.componentID, key)
}

// relayedTo is whether a component gets the key from a component that
// manages it (#3766): a live manages relationship ends at the component, and
// the driver of the manager, its product's or one on its endpoints, says in a
// provides entry for components that it sends that key (bare or at an
// instance). The value lands on the component, so a rule on it is a rule on
// something the component really has.
func relayedTo(ctx context.Context, q querier, componentID, key string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `select exists (select 1 from manages_relationship r
		join driver d on d.id = (select p.driver_id from component m join product p on p.id = m.product_id where m.id = r.upstream_component_id)
			or d.id in (select e.driver_id from endpoint e where e.component = r.upstream_component_id)
		cross join lateral jsonb_array_elements(case when jsonb_typeof(d.spec->'provides') = 'array' then d.spec->'provides' else '[]'::jsonb end) pv
		cross join lateral jsonb_array_elements_text(case when jsonb_typeof(pv->'values') = 'array' then pv->'values' else '[]'::jsonb end) v
		where r.downstream_component_id = $1::uuid and r.ended_at is null
		  and pv->>'type' = 'manages' and pv->>'for' = 'component'
		  and (v = $2 or left(v, length($2) + 1) = $2 || '['))`, componentID, key).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: whether a component gets %q from a component that manages it: %w", key, err)
	}
	return ok, nil
}

// platformReported is the keys each platform product's components report,
// as data from writerclass: the platform lands a platform key on its own
// components, and a platform key is reserved, so no contract declares it
// (ADR-0161). The one fit reads it as a product's declared keys, rendered
// once as a relation (namespace, product, key).
var platformReported = sync.OnceValue(func() string {
	var rows []string
	for _, pk := range []struct {
		product string
		keys    []string
	}{
		{ServerProductName, writerclass.ServerComponentKeys()},
		{OutpostProductName, writerclass.OutpostComponentKeys()},
	} {
		for _, k := range pk.keys {
			rows = append(rows, "('"+NamespaceBuiltin+"', '"+pk.product+"', '"+strings.ReplaceAll(k, "'", "''")+"')")
		}
	}
	return `(values ` + strings.Join(rows, ", ") + `) pk(namespace, product, key)`
})

// productKeysSQL is the keys the product row p reports, as an SQL relation
// (key, emitted): those its contract declares (a property or metric), those
// the platform lands on a platform product's components (platformReported),
// those its driver emits (emitted: matched bare or at an instance), and
// heard-age-ratio when its driver only receives pushes and says how often
// (#3633), since the server writes that key for exactly those products, and
// listed-by-service for every product (#3633), since a service may list a
// record about any component and the server writes it only where one does.
func productKeysSQL() string {
	return `select pk.key, false from ` + platformReported() + ` where pk.namespace = p.namespace and pk.product = p.name
		union all select t.name, false from product_property pp join property_type t on t.id = pp.property_type_id where pp.product_id = p.id
		union all select t.name, false from product_metric pm join metric_type t on t.id = pm.metric_type_id where pm.product_id = p.id
		union all select e->>'name', true from driver d
			cross join lateral jsonb_array_elements(coalesce(d.spec->'polls', '[]'::jsonb) || coalesce(d.spec->'listeners', '[]'::jsonb)) f
			cross join lateral jsonb_array_elements(coalesce(f->'emits', '[]'::jsonb)) e
			where d.id = p.driver_id
		union all select '` + writerclass.HeardAgeRatio + `', false from driver d where d.id = p.driver_id and ` + pushedOnlyExpectingSQL + `
		union all select '` + writerclass.ListedByService + `', false`
}

// reportedBySQL is whether the product row p reports the key k (an SQL
// expression): k is among productKeysSQL's, or, for a driver's emit, an
// instance of it (k[...]).
func reportedBySQL(k string) string {
	return `exists (select 1 from (` + productKeysSQL() + `) rk(key, emitted)
		where rk.key = ` + k + ` or (rk.emitted and left(rk.key, length(` + k + `) + 1) = ` + k + ` || '['))`
}

// fitsProduct reports whether a rule's key is one the product's components
// report: one of the product's keys (reportedBySQL), an outpost observation
// every endpoint carries (pointReports first holds a key only some
// transports' probes land to the endpoints on them), or a key a component
// calc rule derives.
func fitsProduct(ctx context.Context, q querier, productID, key string) (bool, error) {
	if probekeys.IsNative(key) {
		return true, nil
	}
	var ok bool
	if err := q.QueryRow(ctx, `select exists (select 1 from product p where p.id = $1::uuid and `+reportedBySQL("$2")+`)
		or exists (select 1 from component_calc_rule c left join property_type pt on pt.id = c.output_property_type_id
			left join metric_type mt on mt.id = c.output_metric_type_id
			where coalesce(pt.name, mt.name) = $2)`, productID, key).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: whether a product reports %q: %w", key, err)
	}
	return ok, nil
}

// landedByEveryProbe is whether every transport that probes lands key.
func landedByEveryProbe(key string) bool {
	for _, t := range transport.All() {
		if len(t.ProbeKeys) > 0 && !slices.Contains(t.ProbeKeys, key) {
			return false
		}
	}
	return true
}

// lockSystemPoint resolves a system rule binding's point and takes its rows
// first, in the lock order evaluateSystemRules documents: a standard's row FOR
// UPDATE (a system moving on or off it holds it FOR SHARE), or a system's row
// FOR NO KEY UPDATE (its standard change holds the same) and then its
// standard's, if it has one, FOR SHARE. A standard binding takes an
// all-scope grant (errs.forbidden), since it reaches every system built to
// the standard wherever it sits; a system binding the caller's update scope
// on the system (read picks the refusal).
func lockSystemPoint(ctx context.Context, tx pgx.Tx, standard, system string, read, action scope.Set, errs bindingErrs) (systemPoint, error) {
	if (standard == "") == (system == "") {
		return systemPoint{}, errs.refuse("a binding names exactly one of standard and system")
	}
	if standard != "" {
		if !action.All {
			return systemPoint{}, errs.forbidden
		}
		id, name, err := standardRef(ctx, tx, standard)
		if errors.Is(err, ErrUnknownStandard) {
			return systemPoint{}, errs.refuse("standard %q does not exist", standard)
		}
		if err != nil {
			return systemPoint{}, err
		}
		if err := lockStandardRows(ctx, tx, "update", id); err != nil {
			return systemPoint{}, err
		}
		return systemPoint{kind: bindStandard, standardID: id, display: "standard " + name}, nil
	}
	s, err := resolveScoped(ctx, tx, systemConfig, system, read, action)
	if errors.Is(err, ErrSystemNotFound) {
		return systemPoint{}, fmt.Errorf("%w: %q", ErrSystemNotFound, system)
	}
	if err != nil {
		return systemPoint{}, err
	}
	var std *string
	if err := tx.QueryRow(ctx, `select standard_id::text from system where id = $1::uuid for no key update`, s.ID).Scan(&std); err != nil {
		return systemPoint{}, fmt.Errorf("storage: lock system %s: %w", s.Name, err)
	}
	if std == nil {
		return systemPoint{kind: bindSystem, systemID: s.ID, display: "system " + s.Name}, nil
	}
	if err := lockStandardRows(ctx, tx, "share", *std); err != nil {
		return systemPoint{}, err
	}
	display, err := standardDisplay(ctx, tx, *std, s.Name)
	if err != nil {
		return systemPoint{}, err
	}
	return systemPoint{kind: bindSystem, standardID: *std, systemID: s.ID, display: display}, nil
}

// holdRuleToMemberRead holds a system rule's own criteria (an event rule's) or
// reduce (a calc rule's) to what the caller may read, exactly as an override
// on a standard binding is held (holdOverrideToMemberRead): a catalog rule
// evaluates over the members of every system it is bound to, now and later,
// so writing it takes an all-scope read. The one guard a rule and a binding
// hold what they evaluate to (#3329).
func holdRuleToMemberRead(read memberRead, forbidden error) error {
	return holdOverrideToMemberRead(context.Background(), nil, true, "", nil, false, true, read, forbidden)
}

// memberRead is what a caller may read of a system's members: its components
// by component read, and the child systems filling its slots by system read
// (#3657).
type memberRead struct {
	components, systems scope.Set
}

// admits is which of the components and child systems the caller may read, by
// id: one statement for each kind given.
func (r memberRead) admits(ctx context.Context, q querier, comps, children []string) (map[string]bool, error) {
	out, err := inScopeIDs(ctx, q, componentTable, comps, r.components)
	if err != nil {
		return nil, err
	}
	kids, err := inScopeIDs(ctx, q, systemTable, children, r.systems)
	if err != nil {
		return nil, err
	}
	for id := range kids {
		out[id] = true
	}
	return out, nil
}

// componentsOnly is the memberRead of a rule that never reads a child system:
// a calc rule's members are components, so no system read is asked for.
func componentsOnly(compRead scope.Set) memberRead {
	return memberRead{components: compRead, systems: scope.Set{All: true}}
}

// holdOverrideToMemberRead holds a binding's override that evaluates over a
// system's members' keys (a system event rule's criteria, a system calc
// rule's reduce) to what the caller may read: writing one is reading them.
// On a standard binding it reaches every member of every system built to the
// standard, now and later, so it takes an all-scope read; on a system
// binding, a read over the members filling the slots it reads (every slot
// when slots is nil), and over every component in the system, in a slot or
// not, when whole. A service in a slot counts when services is set: an event
// rule reads what is wrong with one, a calc rule reads none (#3756). A refusal is forbidden, naming nothing outside the
// scope. The one guard both rule kinds hold their overrides to.
func holdOverrideToMemberRead(ctx context.Context, q querier, standard bool, systemID string, slots []string, whole, services bool, read memberRead, forbidden error) error {
	if read.components.All && read.systems.All {
		return nil
	}
	if standard {
		return forbidden
	}
	cf := newNamedReadFilter(componentTable, read.components, 5, "vis_comp")
	sf := newNamedReadFilter(systemTable, read.systems, 5+len(cf.Args), "vis_sys")
	var outside bool
	if err := q.QueryRow(ctx, joinReadFilters(cf, sf)+` select exists (select 1 from `+fillRows+` a
		join system_slot sl on sl.id = a.slot_id
		where a.system_id = $1::uuid and ($2::text[] is null or sl.name = any($2::text[])) and ($4 or not a.is_service)
		  and ((a.component_id is not null and not `+cf.Pred("a.component_id")+`)
		    or (a.child_system_id is not null and not `+sf.Pred("a.child_system_id")+`)))
		or exists (select 1 from membership_relationship m where $3 and m.downstream_system_id = $1::uuid
		  and m.upstream_component_id is not null and not `+cf.Pred("m.upstream_component_id")+`)`,
		append(append([]any{systemID, slots, whole, services}, cf.Args...), sf.Args...)...).Scan(&outside); err != nil {
		return fmt.Errorf("storage: members an override reads: %w", err)
	}
	if outside {
		return forbidden
	}
	return nil
}
