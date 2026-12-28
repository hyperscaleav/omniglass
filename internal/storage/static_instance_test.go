package storage_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A static instance (#1252, ADR-2877 point 4's current-best): an emit
// authored `fan-speed[intake]` lands fan-speed at instance intake, live while
// its driver's current spec still emits it and ended when the spec stops.
// An owner-level read reduces over the live instances alone (ADR-0456's
// reduce rule), and a rule on the bare key judges each instance on its own.

// fanSpec is a tcp driver whose one poll emits fan-speed at each instance.
func fanSpec(instances ...string) []byte {
	emits := make([]string, 0, len(instances))
	for _, in := range instances {
		emits = append(emits, fmt.Sprintf(`{"name": "fan-speed[%s]", "extract": {"regex": "^%s (\\d+)"}}`, in, strings.ToUpper(in)))
	}
	return []byte(`{"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"line": "GET FANS"},
			"emits": [` + strings.Join(emits, ", ") + `]}]}`)
}

type fanRig struct {
	ctx  context.Context
	gw   *storage.PG
	dsn  string
	comp *storage.Component
	drv  *storage.Driver
	base time.Time
	seq  int
}

func newFanRig(t *testing.T) *fanRig {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "rack-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	drv, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "fans", Label: "Fans", Version: "1.0.0", Spec: fanSpec("intake", "exhaust")})
	if err != nil {
		t.Fatalf("create a driver emitting fan-speed[intake] and fan-speed[exhaust]: %v", err)
	}
	name, node, c := "fans", "edge", "rack-1"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &name, Component: &c, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.1"}}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	return &fanRig{ctx: ctx, gw: gw, dsn: dsn, comp: comp, drv: drv, base: time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)}
}

// observe lands one fan-speed reading at instance from the tcp endpoint, as
// the outpost lane stamps a suffixed emit: the instance the driver named, the
// endpoint its source.
func (r *fanRig) observe(t *testing.T, instance string, v float64) {
	t.Helper()
	r.seq++
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("fan-%d", r.seq), Writer: storage.OutpostWriter(r.comp.ID, "tcp"),
		Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp.ID, Key: "fan-speed", Instance: instance,
			Source: "tcp", Value: v, TS: r.base.Add(time.Duration(r.seq) * time.Second)}}}); err != nil {
		t.Fatalf("observe %v at %s: %v", v, instance, err)
	}
}

func TestAStaticInstanceEndsWhenItsDriverStopsEmittingIt(t *testing.T) {
	t.Parallel()
	r := newFanRig(t)
	all := scope.Set{All: true}
	r.observe(t, "intake", 1200)
	r.observe(t, "exhaust", 1400)

	m, ok := metricsByName(mustEffectiveMetrics(t, r.gw, "component", "rack-1", all))["fan-speed"]
	if !ok || m.InstanceCount != 2 || m.Instance != "exhaust" || string(m.Value) != "1400" {
		t.Fatalf("both instances emitted: want fan-speed 1400 from exhaust, 2 live instances; got %+v (present %v)", m, ok)
	}

	// The spec stops emitting fan-speed[exhaust]: the endpoint still
	// collects fan-speed[intake], so exhaust's newer reading is no longer
	// current and the owner-level read reduces over intake alone.
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: fanSpec("intake")}); err != nil {
		t.Fatalf("drop fan-speed[exhaust]: %v", err)
	}
	m, ok = metricsByName(mustEffectiveMetrics(t, r.gw, "component", "rack-1", all))["fan-speed"]
	if !ok || m.InstanceCount != 1 || m.Instance != "intake" || string(m.Value) != "1200" {
		t.Fatalf("exhaust dropped from the spec: want fan-speed 1200 from intake, 1 live instance; got %+v (present %v)", m, ok)
	}

	// The spec emits it again: the instance is the spec's current word.
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: fanSpec("intake", "exhaust")}); err != nil {
		t.Fatalf("restore fan-speed[exhaust]: %v", err)
	}
	if m := metricsByName(mustEffectiveMetrics(t, r.gw, "component", "rack-1", all))["fan-speed"]; m.InstanceCount != 2 {
		t.Fatalf("exhaust restored to the spec: want 2 live instances; got %+v", m)
	}

	// A spec emitting the bare key alone collects the key's own value: the
	// suffixed instances it no longer names end with it.
	bare := []byte(strings.ReplaceAll(string(fanSpec("intake")), "fan-speed[intake]", "fan-speed"))
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: bare}); err != nil {
		t.Fatalf("emit the bare key: %v", err)
	}
	if m, ok := metricsByName(mustEffectiveMetrics(t, r.gw, "component", "rack-1", all))["fan-speed"]; ok && m.InstanceCount != 0 {
		t.Fatalf("a spec naming no instance: want no suffixed instance live; got %+v", m)
	}
}

func TestARuleOnAStaticInstanceKeyRaisesOneAlarmPerHotInstance(t *testing.T) {
	t.Parallel()
	r := newFanRig(t)
	all := scope.Set{All: true}
	rule, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "fan-fast",
		SampleKey: "fan-speed", Fire: criteria("gt", 3000), Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create fan-fast: %v", err)
	}
	bindComponents(t, r.gw, "fan-fast", "rack-1")
	open := func() []string {
		t.Helper()
		alarms, err := r.gw.ListAlarms(r.ctx, "rack-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatalf("list alarms: %v", err)
		}
		var out []string
		for _, a := range alarms {
			if strings.HasPrefix(a.DedupKey, "rule:"+rule.ID) {
				out = append(out, a.Instance())
			}
		}
		sort.Strings(out)
		return out
	}

	r.observe(t, "intake", 3500)
	r.observe(t, "exhaust", 1400)
	if got := open(); len(got) != 1 || got[0] != "intake" {
		t.Fatalf("intake fast, exhaust slow: open alarms on %v, want intake alone", got)
	}
	r.observe(t, "exhaust", 3600)
	if got := open(); len(got) != 2 || got[0] != "exhaust" || got[1] != "intake" {
		t.Fatalf("both fast: open alarms on %v, want one each on exhaust and intake", got)
	}
	r.observe(t, "intake", 1200)
	if got := open(); len(got) != 1 || got[0] != "exhaust" {
		t.Fatalf("intake back to slow: open alarms on %v, want exhaust alone", got)
	}
}

// A suffixed emit is the driver collecting its bare key (ADR-0161): a calc
// rule may not write a key a driver emits at any instance, and a driver may
// not emit a reserved key at an instance any more than without one.
func TestASuffixedEmitCollectsItsBareKey(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWriterFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateMetricType(f.ctx, "", storage.MetricTypeSpec{Name: "rack-airflow", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	spec := func(emit string) []byte {
		return []byte(`{"version":1,"transport":"tcp","polls":[{"name":"status","schedule":{"every":"30s"},` +
			`"request":{"line":"GET STATUS"},"emits":[{"name":"` + emit + `","extract":{"regex":"^S (\\S+)$"}}]}]}`)
	}
	if _, err := f.gw.CreateDriver(f.ctx, "", storage.Driver{Name: "airflow", Label: "Airflow", Spec: spec("rack-airflow[intake]")}); err != nil {
		t.Fatalf("a driver emitting rack-airflow[intake]: %v", err)
	}
	_, err := f.gw.CreateCalcRule(f.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "airflow-calc", OwnerKind: "component",
		Inputs: []rules.CalcInput{{Alias: "u", Key: "uptime"}}, Reduce: rules.CalcReduce{Expr: "avg(u)"}, OutputKey: "rack-airflow"}, all)
	if !errors.Is(err, storage.ErrCalcRuleInvalid) || !strings.Contains(err.Error(), "airflow") {
		t.Errorf("a calc rule writing rack-airflow, which a driver emits at intake = %v, want it refused naming the driver", err)
	}
	_, err = f.gw.CreateDriver(f.ctx, "", storage.Driver{Name: "rogue-health", Label: "Rogue", Spec: spec("health[intake]")})
	if !errors.Is(err, storage.ErrSpecInvalid) || !strings.Contains(err.Error(), "health") {
		t.Errorf("a driver emitting health[intake] = %v, want ErrSpecInvalid naming health", err)
	}
	// One stored before the refusal is named by the boot audit by its bare key.
	if _, err := f.conn.Exec(f.ctx, `update driver set spec = jsonb_set(spec, '{polls,0,emits}', spec #> '{polls,0,emits}' ||
		'[{"name":"health[intake]","extract":{"regex":"^H (\\S+)$"}}]'::jsonb) where name = 'airflow'`); err != nil {
		t.Fatalf("plant a reserved suffixed emit: %v", err)
	}
	vs, err := f.gw.WriterRulingViolations(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(vs, func(v storage.RulingViolation) bool { return v.Key == "health" && v.Where == "driver airflow" }) {
		t.Errorf("the boot audit does not flag health[intake] in driver airflow: %+v", vs)
	}
}
