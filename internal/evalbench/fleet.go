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

// Scenario is the shipped scenario the fleet is resolved from: the corporate
// shapes, as the scale lab seeds them.
const Scenario = "corporate"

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
func prepare(ctx context.Context, dsn string, systems int) (FleetSeed, error) {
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
	plan, err := corporatePlan(systems)
	if err != nil {
		return FleetSeed{}, err
	}
	have, err := countSystems(ctx, dsn)
	if err != nil {
		return FleetSeed{}, err
	}
	if have >= systems {
		if err := seedProbeLane(ctx, gw, dsn); err != nil {
			return FleetSeed{}, err
		}
		return FleetSeed{Systems: have, Reused: true, Seconds: time.Since(start).Seconds()}, nil
	}
	res, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{})
	if err != nil {
		return FleetSeed{}, fmt.Errorf("evalbench: seed the plan: %w", err)
	}
	if err := seedBenchCalcRules(ctx, gw, dsn); err != nil {
		return FleetSeed{}, err
	}
	if err := seedProbeLane(ctx, gw, dsn); err != nil {
		return FleetSeed{}, err
	}
	return FleetSeed{Systems: res.Systems, Locations: res.Locations, Components: res.Components, Seconds: round2(time.Since(start).Seconds())}, nil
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

// collected is whether the push lane may write key: no reserved class
// (an outpost's probe, the platform's, a command's lifecycle) holds it.
func collected(key string) bool {
	_, reserved := writerclass.Reserved(key)
	return !reserved
}

// countSystems is how many systems the database holds.
func countSystems(ctx context.Context, dsn string) (int, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close(ctx) }()
	var n int
	err = conn.QueryRow(ctx, `select count(*) from system`).Scan(&n)
	return n, err
}

// corporatePlan resolves the corporate scenario at systems systems.
func corporatePlan(systems int) (*scenario.Plan, error) {
	m, err := scenario.Shipped(Scenario)
	if err != nil {
		return nil, err
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		return nil, err
	}
	return scenario.Resolve(m, cat, systems)
}
