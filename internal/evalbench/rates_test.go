package evalbench

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/labload"
)

// A unit at its product's rates (#3618) is sampled every Every seconds on
// its phase (its component's) and carries a new value on about Churn of its
// samples: a filler unit between its two values, a component key unit
// between its two healthy levels (never to its fault level by churn), and a
// churn is marked on its samples. The scripted faults still come, unmarked.
func TestStreamChurnsAtTheProductRate(t *testing.T) {
	t.Parallel()
	units := []Unit{
		{Kind: unitFiller, Levels: 2, Series: []int{0}, Every: 10, Churn: 0.5, Healthy: []int{0, 1}, Phase: 3},
		{Kind: unitComponentKey, Levels: 3, Series: []int{1}, Every: 4, Churn: 1, Healthy: []int{0, 2}, Phase: 3},
		{Kind: unitSystemCalc, Levels: 4, Series: []int{2}, Every: 6, Churn: 0.25, Phase: 7},
	}
	cfg := StreamConfig{Seed: 11, Cadence: 30, ChangeEvery: 200, FaultHold: 8}
	s := NewStream(cfg, units, 3)
	s.Prime()
	const secs = 20000
	samples, changes := make([]int, 3), make([]int, 3)
	faults := 0
	for sec := range secs {
		for _, smp := range s.Step(sec) {
			u := units[smp.Unit]
			if u.Phase%u.Every != sec%u.Every {
				t.Fatalf("unit %d sampled at second %d, off its phase %d of %d s", smp.Unit, sec, u.Phase, u.Every)
			}
			samples[smp.Unit]++
			if !smp.Changed {
				continue
			}
			changes[smp.Unit]++
			switch {
			case smp.Unit == 1 && smp.Level == 1:
				faults++
				if smp.Churn {
					t.Fatalf("second %d: a fault marked as a churn", sec)
				}
			case smp.Unit == 1 && smp.Level == 2 && !smp.Churn:
				t.Fatalf("second %d: a move to the healthy level not marked as a churn", sec)
			case smp.Unit == 0 && !smp.Churn:
				t.Fatalf("second %d: a filler change not marked as a churn", sec)
			}
		}
	}
	for i, u := range units {
		if want := secs / u.Every; samples[i] < want || samples[i] > want+1 {
			t.Errorf("unit %d: %d samples, want one every %d s (%d)", i, samples[i], u.Every, want)
		}
	}
	if got := float64(changes[0]) / float64(samples[0]); math.Abs(got-0.5) > 0.05 {
		t.Errorf("filler: %.3f of its samples changed, want about 0.5", got)
	}
	if got := float64(changes[2]) / float64(samples[2]); math.Abs(got-0.25) > 0.04 {
		t.Errorf("calc member: %.3f of its samples changed, want about 0.25", got)
	}
	if faults == 0 || changes[1] < samples[1]/2 {
		t.Errorf("component key: %d faults and %d changes over %d samples; want faults and mostly churn", faults, changes[1], samples[1])
	}
}

// A churn awaits no outcome: a rule's firing is awaited on a fault and its
// recovery, never on a new healthy value.
func TestAChurnAwaitsNoOutcome(t *testing.T) {
	t.Parallel()
	f := &Fleet{Sustains: map[string][2]float64{"r": {5, 5}}}
	u := Unit{Kind: unitComponentKey, Levels: 3, Firing: []firingExpect{{Rule: "r", Want: []int{0, 1, -1}}}}
	at := time.Now()
	if got := len(expectationsOf(f, u, 1, false, at)); got != 1 {
		t.Fatalf("a fault awaits %d outcomes, want 1", got)
	}
	if got := len(expectationsOf(f, u, 1, true, at)); got != 0 {
		t.Errorf("a churn awaits %d outcomes, want none", got)
	}
}

// A key's poll is its samples a second rounded to a whole second, and its
// churn its changes over its samples at that poll.
func TestEveryAndChurnOfAKey(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		k     labload.KeyRate
		every int
		churn float64
	}{
		{labload.KeyRate{SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 30}, 30, 1},
		{labload.KeyRate{SamplesPerS: 1.0 / 300, ChangesPerS: 0.5 / 300}, 300, 0.5},
		{labload.KeyRate{SamplesPerS: 4.0 / 30, ChangesPerS: 4.0 / 30}, 8, 1},
		{labload.KeyRate{SamplesPerS: 5, ChangesPerS: 1}, 1, 1},
	} {
		if e, ch := everyOf(c.k), churnOf(c.k); e != c.every || math.Abs(ch-c.churn) > 1e-9 {
			t.Errorf("%+v: every %d churn %v, want %d and %v", c.k, e, ch, c.every, c.churn)
		}
	}
}

// A run names a standard alone or as a variant of its parent, the scenario
// defaults to the corporate one, and a standard the scenario does not build
// is refused. The divisible conference, never used in fitting, is run the
// same way as the references.
func TestARunNamesItsStandard(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ scenario, ref, want string }{
		{"university", "classroom/medium", "medium-classroom"},
		{"university", "medium-classroom", "medium-classroom"},
		{"university", "classroom/large", "large-classroom"},
		{"university", "digital-sign/ds55", "ds55"},
		{"university", "auditorium/lecture-hall", "lecture-hall"},
		{"university", labload.HeldBack, "divisible-conference"},
	} {
		f, err := Config{Scenario: c.scenario, Standard: c.ref}.fleetOf()
		if err != nil || f.Standard != c.want || f.Scenario != c.scenario {
			t.Errorf("-standard %s: %+v, %v; want %s", c.ref, f, err, c.want)
		}
	}
	for _, ref := range labload.References {
		if _, err := (Config{Scenario: labload.Scenario, Standard: ref}).fleetOf(); err != nil {
			t.Errorf("reference %s: %v", ref, err)
		}
	}
	if f, err := (Config{}).fleetOf(); err != nil || f.Scenario != Scenario || f.Standard != "" {
		t.Errorf("no scenario or standard: %+v, %v; want the corporate mix", f, err)
	}
	if _, err := (Config{Scenario: "university", Standard: "classroom/huge"}).fleetOf(); err == nil {
		t.Error("a size the classroom does not come in was taken")
	}
	if _, err := (Config{Scenario: "no-such-scenario"}).fleetOf(); err == nil {
		t.Error("an unknown scenario was taken")
	}
	a, b := fleetDBFor(10, fleetOf{Scenario: "university", Standard: "large-classroom"}), fleetDBFor(10, fleetOf{Scenario: "university", Standard: "ds55"})
	if a == b || a == fleetDBFor(10, fleetOf{}) || fleetDBFor(10, fleetOf{Scenario: Scenario}) != "evalbench_fleet_10" {
		t.Errorf("fleet databases %q and %q: want one a scenario and standard, the corporate mix keeping its name", a, b)
	}
}

// A fleet of one standard holds exactly the systems asked for, each one of the
// standard, at every size the steps use and the small ones the scenario's own
// mix has no such system at: the rarer standards (the large classroom, the
// divisible conference) are not in a plan of ten, and none in a plan of three
// or fewer. It holds nothing else: no pusher.
func TestAStandardFleetHoldsOnlyThatStandard(t *testing.T) {
	t.Parallel()
	for _, std := range []string{"ds55", "large-classroom", "divisible-conference", "lecture-hall"} {
		for _, n := range []int{1, 2, 10, 50, 250} {
			p, err := standardPlan("university", std, n)
			if err != nil {
				t.Fatalf("%s at %d: %v", std, n, err)
			}
			got := 0
			for _, site := range p.Sites {
				if len(site.Pushers) != 0 || len(site.Systems) == 0 {
					t.Errorf("%s at %d: site %s holds %d pushers and %d systems", std, n, site.Name, len(site.Pushers), len(site.Systems))
				}
				for _, sys := range site.Systems {
					got++
					if sys.Standard != std {
						t.Fatalf("%s at %d: a system of %s", std, n, sys.Standard)
					}
				}
			}
			if got != n || p.Size != n || p.Totals.Systems != n || len(p.Pushers) != 0 {
				t.Errorf("%s at %d: %d systems (size %d, totals %d, %d pushers), want %d and no pusher", std, n, got, p.Size, p.Totals.Systems, len(p.Pushers), n)
			}
		}
	}
}

// On a standard run each device is driven at its product's rates (#3618): a
// unit is sampled at its key's poll, on its component's phase (a device's
// keys land together), and churns at its key's changes over its samples, a
// key no rule reads is a filler unit at its rate, and the bench's own rules
// are not in the fleet. A run of the scenario's mix is left at the stream's
// cadence.
func TestAStandardRunDrivesEachDeviceAtItsProductsRate(t *testing.T) {
	// Serial: a container.
	if testing.Short() {
		t.Skip("starts a Postgres container")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	db, err := startContainer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.stop()
	cfg := DefaultConfig()
	cfg.Scenario, cfg.Standard = "university", "classroom/medium"
	named, err := cfg.fleetOf()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Scenario, cfg.Standard = named.Scenario, named.Standard
	if _, err := prepare(ctx, db.dsn, 4, cfg.fleet()); err != nil {
		t.Fatal(err)
	}
	fleet, err := discoverFor(ctx, db.dsn, cfg)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, db.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	comps, err := componentProducts(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	products, err := labload.ProductLoads()
	if err != nil {
		t.Fatal(err)
	}
	rate := func(owner, key string) (labload.KeyRate, bool) {
		for _, k := range products[comps[owner].product].Keys {
			if k.Key == key && k.SamplesPerS > 0 {
				return k, true
			}
		}
		return labload.KeyRate{}, false
	}
	phase := map[string]int{}
	everys := map[int]bool{}
	driven, fillers := 0, 0
	for _, u := range fleet.Units {
		if u.Kind != unitComponentKey && u.Kind != unitFiller {
			continue
		}
		ser := fleet.Series[u.Series[0]]
		k, ok := rate(ser.Owner, ser.Key)
		if !ok {
			continue
		}
		driven++
		if u.Kind == unitFiller {
			fillers++
		}
		if u.Every != everyOf(k) || math.Abs(u.Churn-churnOf(k)) > 1e-9 {
			t.Errorf("%s %s: every %d churn %.3f, want its product's %d and %.3f", comps[ser.Owner].name, ser.Key, u.Every, u.Churn, everyOf(k), churnOf(k))
		}
		if p, seen := phase[ser.Owner]; seen && p != u.Phase {
			t.Errorf("%s: its keys land on phases %d and %d, want one", comps[ser.Owner].name, p, u.Phase)
		}
		phase[ser.Owner] = u.Phase
		everys[u.Every] = true
	}
	if driven == 0 || fillers == 0 || len(everys) < 2 {
		t.Errorf("%d driven units, %d of them fillers, polls %v: want the devices' keys at their own polls", driven, fillers, everys)
	}
	// Every key a product reports and a unit or a calc sends lands, none
	// twice.
	sent := map[[2]string]int{}
	for _, s := range fleet.Series {
		sent[[2]string{s.Owner, s.Key}]++
	}
	for id, c := range comps {
		for _, k := range products[c.product].Keys {
			if k.SamplesPerS > 0 && collected(k.Key) && sent[[2]string{id, k.Key}] > 1 {
				t.Errorf("%s: %s lands %d times", c.name, k.Key, sent[[2]string{id, k.Key}])
			}
		}
	}
	var made int
	if err := conn.QueryRow(ctx, `select (select count(*) from component_calc_rule where name like any($1)) + (select count(*) from system_calc_rule where name like any($1))`,
		[]string{benchCalcPrefix + "%", windowCalcPrefix + "%"}).Scan(&made); err != nil {
		t.Fatal(err)
	}
	if made != 0 {
		t.Errorf("%d of the bench's own calc rules are in a fleet of one standard, want none", made)
	}
	if strings.TrimSpace(fleet.Series[0].Key) == "" {
		t.Error("a series has no key")
	}
}
