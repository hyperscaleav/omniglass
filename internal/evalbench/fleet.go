package evalbench

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Scenario is the shipped scenario the fleet is resolved from by default:
// the corporate shapes, as the scale lab seeds them. A run may name another
// (Config.Scenario), the university whose standards are the reference set
// (#3618).
const Scenario = "corporate"

// fleetOf is what a fleet is made of: the scenario it is resolved from, and
// the one standard every system is made, when set.
type fleetOf struct {
	Scenario string
	Standard string
}

// fleetOf is the fleet c names: its scenario (Scenario when unset) and its
// standard resolved against the scenario's manifest, named alone or as a
// variant of its parent (classroom/large is the university's
// large-classroom). An unknown scenario or a standard it does not build is
// refused.
func (c Config) fleetOf() (fleetOf, error) {
	f := fleetOf{Scenario: c.Scenario}
	if f.Scenario == "" {
		f.Scenario = Scenario
	}
	m, err := scenario.Shipped(f.Scenario)
	if err != nil {
		return fleetOf{}, fmt.Errorf("evalbench: %w", err)
	}
	if c.Standard == "" {
		return f, nil
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		return fleetOf{}, err
	}
	if f.Standard, err = m.StandardRef(cat, c.Standard); err != nil {
		return fleetOf{}, fmt.Errorf("evalbench: -standard: %w", err)
	}
	return f, nil
}

// secretOption is the static key the bench's gateways seal with; the fleet
// holds no secret a run reads back, so any fixed key does.
func secretOption() storage.Option {
	return storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x5}, 32)))
}

// FleetSeed is what seeding the fleet wrote and how long it took.
type FleetSeed struct {
	Systems    int     `json:"systems"`
	Locations  int     `json:"locations"`
	Components int     `json:"components"`
	Seconds    float64 `json:"seconds"`
	// Reused is true when the database already held the fleet (a VM run
	// rolled back to its snapshot), so nothing was seeded.
	Reused bool `json:"reused"`
}

// prepare migrates the database, runs the boot seed and seeds the corporate
// plan at systems systems, unless the database already holds a fleet of
// that size (the VM run seeds once and snapshots). The plan seeds the lab's
// catalog, its standards (whose rules are the system event rules), the room
// rules (system calc) and binds them; the boot seed's official component
// event rules bind to the lab's products; the bench adds its component calc
// rules (seedBenchCalcRules).
func prepare(ctx context.Context, dsn string, systems int, fleet fleetOf) (FleetSeed, error) {
	start := time.Now()
	if err := migrate.Run(dsn); err != nil {
		return FleetSeed{}, fmt.Errorf("evalbench: migrate: %w", err)
	}
	gw, err := storage.NewPG(ctx, dsn, secretOption())
	if err != nil {
		return FleetSeed{}, err
	}
	defer gw.Close()
	if _, err := gw.EnsureMetricPartitions(ctx); err != nil {
		return FleetSeed{}, fmt.Errorf("evalbench: metric partitions: %w", err)
	}
	if err := seed.Run(ctx, gw); err != nil {
		return FleetSeed{}, fmt.Errorf("evalbench: boot seed: %w", err)
	}
	have, err := countSystems(ctx, dsn)
	if err != nil {
		return FleetSeed{}, err
	}
	if have >= systems {
		if fleet.Standard == "" {
			if err := seedWindowCalcRules(ctx, gw, dsn); err != nil {
				return FleetSeed{}, err
			}
		}
		if err := seedProbeLane(ctx, gw, dsn); err != nil {
			return FleetSeed{}, err
		}
		return FleetSeed{Systems: have, Reused: true, Seconds: time.Since(start).Seconds()}, nil
	}
	// A fleet already seeded grows by the difference: plans of the missing
	// systems under names of their own (growPlan), not a reseed from zero. The
	// scenario resolves at most scenarioMax systems at a time, so a larger
	// difference grows in chunks, each under its own prefix.
	var locations, components int
	for _, n := range growChunks(systems-have, scenarioMax) {
		var plan *scenario.Plan
		var err error
		if fleet.Standard != "" {
			plan, err = standardPlan(fleet.Scenario, fleet.Standard, n)
		} else {
			plan, err = scenarioPlan(fleet.Scenario, n)
		}
		if err != nil {
			return FleetSeed{}, fmt.Errorf("evalbench: grow the fleet from %d to %d systems: %w", have, systems, err)
		}
		if have > 0 {
			plan = growPlan(plan, fmt.Sprintf("g%d-", have))
		}
		res, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{})
		if err != nil {
			return FleetSeed{}, fmt.Errorf("evalbench: seed the plan: %w", err)
		}
		locations += res.Locations
		components += res.Components
		have += n
	}
	// A fleet of one standard runs only the rules its standard and products
	// bind, as a real system does: the bench's own peak and window rules are
	// for the scenario's mix, to give the component calc tier owners.
	if fleet.Standard == "" {
		if err := seedBenchCalcRules(ctx, gw, dsn); err != nil {
			return FleetSeed{}, err
		}
		if err := seedWindowCalcRules(ctx, gw, dsn); err != nil {
			return FleetSeed{}, err
		}
	}
	if err := seedProbeLane(ctx, gw, dsn); err != nil {
		return FleetSeed{}, err
	}
	total, err := countSystems(ctx, dsn)
	if err != nil {
		return FleetSeed{}, err
	}
	return FleetSeed{Systems: total, Locations: locations, Components: components, Seconds: round2(time.Since(start).Seconds())}, nil
}

// scenarioMax is the most systems the scenario resolves in one plan; a test
// lowers it to grow past it cheaply.
var scenarioMax = scenario.MaxSystems

// growChunks splits diff systems into the fewest chunks of at most limit, as
// even as can be (a chunk too small for the scenario is its own error at
// resolve). A diff within limit is one chunk.
func growChunks(diff, limit int) []int {
	if limit < 1 || diff <= limit {
		return []int{diff}
	}
	n := (diff + limit - 1) / limit
	out := make([]int, n)
	for i := range out {
		out[i] = diff / n
		if i < diff%n {
			out[i]++
		}
	}
	return out
}

// standardPlan is a plan of exactly n systems of standard in scenarioName:
// the scenario's own plan at n when it holds a system of the standard to
// copy, else at the smallest size that does (the scenario's mix puts the
// rarer standards only in larger plans, and has a smallest size), with every
// system made one of the standard (oneStandard) and the plan cut back to n
// systems (trimSystems).
func standardPlan(scenarioName, standard string, n int) (*scenario.Plan, error) {
	if scenarioName == "" {
		scenarioName = Scenario
	}
	m, err := scenario.Shipped(scenarioName)
	if err != nil {
		return nil, err
	}
	var last error
	for _, size := range []int{max(n, scenario.MinSystems(m)), 50, 250, 1000, 10000} {
		if size < n || size < scenario.MinSystems(m) {
			continue
		}
		p, err := scenarioPlan(scenarioName, size)
		if err != nil {
			return nil, err
		}
		q, err := oneStandard(p, standard)
		if err != nil {
			last = err
			continue
		}
		return trimSystems(q, n), nil
	}
	return nil, last
}

// trimSystems is a copy of p cut to its first n systems, in site order. A site
// left with none is dropped, and the pushers go: a fleet of one standard
// holds that standard's systems and nothing else (no booking service, no
// token pusher), so what it costs is the standard's. The totals left are the
// system counts.
func trimSystems(p *scenario.Plan, n int) *scenario.Plan {
	out := *p
	out.Archetypes, out.Pushers, out.Sites = nil, nil, nil
	left := n
	for _, site := range p.Sites {
		if left <= 0 {
			break
		}
		k := min(left, len(site.Systems))
		if k == 0 {
			continue
		}
		site.Systems = append([]scenario.SystemPlan(nil), site.Systems[:k]...)
		site.Pushers = nil
		site.Totals = scenario.Totals{Systems: k}
		out.Sites = append(out.Sites, site)
		left -= k
	}
	out.Size, out.Totals = n-left, scenario.Totals{Systems: n - left}
	return &out
}

// oneStandard is a copy of p with every system made one of standard: its
// standard, system type, components and slots those of the plan's first
// system of that standard, its name and place its own. A plan with no system
// of the standard is refused.
func oneStandard(p *scenario.Plan, standard string) (*scenario.Plan, error) {
	var model *scenario.SystemPlan
	for i := range p.Sites {
		for j := range p.Sites[i].Systems {
			if model == nil && p.Sites[i].Systems[j].Standard == standard {
				model = &p.Sites[i].Systems[j]
			}
		}
	}
	if model == nil {
		return nil, fmt.Errorf("evalbench: the %s plan at %d systems holds no system of standard %q to make a fleet of", p.Scenario, p.Size, standard)
	}
	m := *model
	out := *p
	out.Sites = make([]scenario.SitePlan, len(p.Sites))
	for i, site := range p.Sites {
		site.Systems = append([]scenario.SystemPlan(nil), site.Systems...)
		for j := range site.Systems {
			sys := &site.Systems[j]
			sys.Standard, sys.SystemType = m.Standard, m.SystemType
			sys.Components = append([]scenario.Count(nil), m.Components...)
			sys.Slots = append([]scenario.SlotFill(nil), m.Slots...)
		}
		out.Sites[i] = site
	}
	return &out, nil
}

// growPlan is a copy of p with prefix on every name a location, system,
// component or pusher is created under, so a second plan seeds beside the
// first one without meeting its names. A name is a plan's own key (a floor is
// its building's name and a number), so the prefix is uniform.
func growPlan(p *scenario.Plan, prefix string) *scenario.Plan {
	out := *p
	out.Sites = make([]scenario.SitePlan, len(p.Sites))
	for i, s := range p.Sites {
		s.Name = prefix + s.Name
		s.Buildings = append([]scenario.BuildingPlan(nil), s.Buildings...)
		for j := range s.Buildings {
			s.Buildings[j].Name = prefix + s.Buildings[j].Name
		}
		s.Systems = append([]scenario.SystemPlan(nil), s.Systems...)
		for j := range s.Systems {
			sys := &s.Systems[j]
			sys.Name, sys.Floor, sys.Room = prefix+sys.Name, prefix+sys.Floor, prefix+sys.Room
			if sys.Building != "" {
				sys.Building = prefix + sys.Building
			}
		}
		s.Pushers = append([]scenario.PusherPlan(nil), s.Pushers...)
		for j := range s.Pushers {
			ps := &s.Pushers[j]
			ps.Name = prefix + ps.Name
			names := make([]string, len(ps.Systems))
			for k, n := range ps.Systems {
				names[k] = prefix + n
			}
			ps.Systems = names
		}
		out.Sites[i] = s
	}
	return &out
}

// probeTransport is the transport of the endpoint a fleet component gets:
// the one a device's own reachability probe runs over, so the official
// reachability rule (bound on each transport whose probe lands its key)
// reaches it, as it does an install's.
const probeTransport = "icmp"

// probeEvery is how many of the fleet's components share one probed endpoint
// (one in probeEvery has it): a probe's faults land on the health locks of
// the system and the location above every device at once, and a fleet where
// every device faulted together would measure that contention, not the rule.
const probeEvery = 8

// platformIdentity and platformOutpost name the server and the outpost whose
// platform components the bench lands the platform keys on.
const (
	platformIdentity = "evalbench-server"
	platformOutpost  = "evalbench-outpost"
)

// seedProbeLane gives the fleet what the outpost-probe and platform keys land
// on, both idempotent: an endpoint on one fleet component in probeEvery (an outpost's
// probe writes under its endpoint), and the platform components of a server
// and an outpost (the platform's own keys land on them).
func seedProbeLane(ctx context.Context, gw *storage.PG, dsn string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	var outposts int
	if err := conn.QueryRow(ctx, `select count(*) from outpost where name = $1`, platformOutpost).Scan(&outposts); err != nil {
		return err
	}
	all := scope.Set{All: true}
	if outposts == 0 {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: platformOutpost}, all, all); err != nil {
			return fmt.Errorf("evalbench: create the platform outpost: %w", err)
		}
	}
	if _, err := gw.EnsureServerComponent(ctx, platformIdentity); err != nil {
		return fmt.Errorf("evalbench: create the server's platform component: %w", err)
	}
	rows, err := conn.Query(ctx, `select id from (
			select c.id::text as id, row_number() over (order by c.name) as n,
				exists (select 1 from endpoint e where e.component = c.id and e.transport = $1) as has
			from component c join product p on p.id = c.product_id where p.name not in ($2, $3)) x
		where n % $4 = 1 and not has order by n`, probeTransport, storage.ServerProductName, storage.OutpostProductName, probeEvery)
	if err != nil {
		return fmt.Errorf("evalbench: read the fleet's components: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for i, id := range ids {
		n := i + 1
		params := fmt.Sprintf(`{"target": "10.%d.%d.%d"}`, n>>16&255, n>>8&255, n&255)
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: probeTransport, Component: &id, Params: []byte(params)}, all); err != nil {
			return fmt.Errorf("evalbench: give component %s a %s endpoint: %w", id, probeTransport, err)
		}
	}
	return nil
}

// benchCalcPrefix names the component calc rules the bench adds.
const benchCalcPrefix = "evalbench-"

// seedBenchCalcRules gives the component calc tier bound owners: nothing the
// install or the lab ships is a component calc rule. For each metric key an
// enabled component event rule reads on the collected lane, it adds a rule
// keeping the key's peak (max) as a key of its own, bound, as the lab binds
// its rules, to every product the event rule is bound to. A rule reading a
// series window or a variable is left out, as the stream does not drive it.
func seedBenchCalcRules(ctx context.Context, gw *storage.PG, dsn string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	rows, err := conn.Query(ctx, `select r.sample_key, array_agg(distinct b.product_id::text order by b.product_id::text)
		from component_event_rule r join component_event_rule_binding b on b.rule_id = r.id and coalesce(b.enabled, true)
		where r.enabled and r.sample_lane = 'metric' and b.product_id is not null
		group by r.sample_key order by r.sample_key`)
	if err != nil {
		return fmt.Errorf("evalbench: read the metric event rules: %w", err)
	}
	type keyProducts struct {
		key      string
		products []string
	}
	var keys []keyProducts
	for rows.Next() {
		var k keyProducts
		if err := rows.Scan(&k.key, &k.products); err != nil {
			rows.Close()
			return err
		}
		if !collected(k.key) {
			continue
		}
		keys = append(keys, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	all := scope.Set{All: true}
	for _, k := range keys {
		name := benchCalcPrefix + k.key + "-peak"
		if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: name, Label: "Peak " + k.key + " (eval bench)", DataType: "float"}); err != nil &&
			!errors.Is(err, storage.ErrMetricTypeExists) {
			return fmt.Errorf("evalbench: metric type %s: %w", name, err)
		}
		if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{Name: name, Label: "Peak " + k.key + " (eval bench)",
			Description: "The eval bench's component calc rule: the peak of " + k.key + " on the component.",
			OwnerKind:   rules.OwnerComponent, Inputs: []rules.CalcInput{{Alias: "x", Key: k.key}}, Reduce: rules.CalcReduce{Expr: "max(x)"},
			OutputKey: name, ComponentRead: all}, all); err != nil && !errors.Is(err, storage.ErrCalcRuleExists) {
			return fmt.Errorf("evalbench: calc rule %s: %w", name, err)
		}
		for _, p := range k.products {
			_, err := gw.CreateCalcRuleBinding(ctx, "", rules.OwnerComponent, name,
				storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: p}, VariableRead: all}, all, all, all)
			if err != nil && !errors.Is(err, storage.ErrCalcRuleBindingExists) && !errors.Is(err, storage.ErrCalcRuleBindingUnfit) {
				return fmt.Errorf("evalbench: bind %s to product %s: %w", name, p, err)
			}
		}
	}
	return nil
}

// windowCalcPrefix names the component calc rules that read a window, which
// the bench adds so the cost of an evaluation can be told by window class
// (#3353). Their outputs are not scripted: discovery (benchCalcPrefix) does
// not take them, so they are evaluated and costed, not asserted.
const windowCalcPrefix = "winbench-"

// windowCalcKeys is how many metric keys get a windowed rule of each class.
const windowCalcKeys = 2

// windowCalcSpans are the windows the bench's windowed rules read, a short
// one and the longest a calc input may (rules.MaxCalcWindow), which is the
// long class.
var windowCalcSpans = []struct {
	suffix string
	window time.Duration
}{{"5m", 5 * time.Minute}, {"1h", rules.MaxCalcWindow}}

// seedWindowCalcRules adds, for the first windowCalcKeys metric keys the
// bench's calc rules read, a rule averaging the key over each of the windows
// of windowCalcSpans, bound to the same products. Idempotent.
func seedWindowCalcRules(ctx context.Context, gw *storage.PG, dsn string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	rows, err := conn.Query(ctx, `select r.sample_key, array_agg(distinct b.product_id::text order by b.product_id::text)
		from component_event_rule r join component_event_rule_binding b on b.rule_id = r.id and coalesce(b.enabled, true)
		where r.enabled and r.sample_lane = 'metric' and b.product_id is not null
		group by r.sample_key order by r.sample_key`)
	if err != nil {
		return fmt.Errorf("evalbench: read the metric event rules: %w", err)
	}
	type keyProducts struct {
		key      string
		products []string
	}
	var keys []keyProducts
	for rows.Next() {
		var k keyProducts
		if err := rows.Scan(&k.key, &k.products); err != nil {
			rows.Close()
			return err
		}
		if collected(k.key) && len(keys) < windowCalcKeys {
			keys = append(keys, k)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	all := scope.Set{All: true}
	for _, k := range keys {
		for _, sp := range windowCalcSpans {
			name := windowCalcPrefix + k.key + "-avg-" + sp.suffix
			if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: name, Label: "Average " + k.key + " over " + sp.suffix + " (eval bench)", DataType: "float"}); err != nil &&
				!errors.Is(err, storage.ErrMetricTypeExists) {
				return fmt.Errorf("evalbench: metric type %s: %w", name, err)
			}
			if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{Name: name, Label: "Average " + k.key + " over " + sp.suffix + " (eval bench)",
				Description: "The eval bench's windowed component calc rule: the average of " + k.key + " over " + sp.suffix + ".",
				OwnerKind:   rules.OwnerComponent, Inputs: []rules.CalcInput{{Alias: "x", Key: k.key, Window: int(sp.window / time.Second)}},
				Reduce: rules.CalcReduce{Expr: "avg(x)"}, OutputKey: name, ComponentRead: all}, all); err != nil && !errors.Is(err, storage.ErrCalcRuleExists) {
				return fmt.Errorf("evalbench: calc rule %s: %w", name, err)
			}
			for _, p := range k.products {
				_, err := gw.CreateCalcRuleBinding(ctx, "", rules.OwnerComponent, name,
					storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: p}, VariableRead: all}, all, all, all)
				if err != nil && !errors.Is(err, storage.ErrCalcRuleBindingExists) && !errors.Is(err, storage.ErrCalcRuleBindingUnfit) {
					return fmt.Errorf("evalbench: bind %s to product %s: %w", name, p, err)
				}
			}
		}
	}
	return nil
}

// collected is whether the push lane may write key: no reserved class
// (an outpost's probe, the platform's, a command's lifecycle) holds it.
func collected(key string) bool {
	_, reserved := writerclass.Reserved(key)
	return !reserved
}

// countSystems is how many fleet systems the database holds: the platform's
// own system (a builtin type the boot seed and the platform writers place
// the server and outposts in) is not part of the fleet a step sizes.
func countSystems(ctx context.Context, dsn string) (int, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close(ctx) }()
	var n int
	err = conn.QueryRow(ctx, `select count(*) from system s left join system_type st on st.id = s.system_type_id
		where not (st.namespace is not distinct from 'builtin' and st.name is not distinct from 'platform')`).Scan(&n)
	return n, err
}

// scenarioPlan resolves the shipped scenario name (Scenario when empty) at
// systems systems.
func scenarioPlan(name string, systems int) (*scenario.Plan, error) {
	if name == "" {
		name = Scenario
	}
	m, err := scenario.Shipped(name)
	if err != nil {
		return nil, err
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		return nil, err
	}
	return scenario.Resolve(m, cat, systems)
}
