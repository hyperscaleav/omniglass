package storage_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A sample naming its namespace lands on that namespace's row even when the
// operator's row of the same name shadows it (#1433), on every lane; a bare
// sample still lands on the operator's. Each lane's x is held in both tiers.
func TestAQualifiedSampleLandsOnItsNamespacesRow(t *testing.T) {
	t.Parallel()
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
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: "ns-metric", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	if err := gw.UpsertMetricType(ctx, storage.MetricType{Name: "ns-metric", DataType: "float", Official: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "ns-prop", DataType: "string"}); err != nil {
		t.Fatal(err)
	}
	if err := gw.UpsertPropertyType(ctx, storage.PropertyType{Name: "ns-prop", DataType: "string", Official: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateEventType(ctx, "", storage.EventTypeSpec{Name: "ns-event"}); err != nil {
		t.Fatal(err)
	}
	if err := gw.UpsertEventType(ctx, storage.EventType{Name: "ns-event", Official: true}); err != nil {
		t.Fatal(err)
	}

	w := storage.PushWriter()
	if err := gw.InsertMetricSamples(ctx, w, []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: "codec-1", Namespace: "builtin", Key: "ns-metric", Value: 1},
		{OwnerKind: "component", OwnerID: "codec-1", Key: "ns-metric", Value: 2},
	}); err != nil {
		t.Fatalf("metrics: %v", err)
	}
	if err := gw.InsertPropertySamples(ctx, w, []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: "codec-1", Namespace: "builtin", Key: "ns-prop", Value: "a"},
		{OwnerKind: "component", OwnerID: "codec-1", Key: "ns-prop", Value: "b"},
	}); err != nil {
		t.Fatalf("properties: %v", err)
	}
	if err := gw.InsertEvents(ctx, w, []storage.EventWrite{
		{OwnerKind: "component", OwnerID: "codec-1", Namespace: "builtin", Key: "ns-event", Message: "a"},
		{OwnerKind: "component", OwnerID: "codec-1", Key: "ns-event", Message: "b"},
	}); err != nil {
		t.Fatalf("events: %v", err)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	landed := func(sql string) map[string]string {
		t.Helper()
		rows, err := conn.Query(ctx, sql)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		got := map[string]string{}
		for rows.Next() {
			var value, ns string
			if err := rows.Scan(&value, &ns); err != nil {
				t.Fatal(err)
			}
			got[value] = ns
		}
		return got
	}
	for lane, sql := range map[string]string{
		"metric": `select m.value::text, t.namespace from metric m join metric_series s on s.id = m.series_id
			join metric_type t on t.id = s.metric_type_id where t.name = 'ns-metric'`,
		"property": `select p.value #>> '{}', t.namespace from property p join property_type t on t.id = p.property_type_id
			where t.name = 'ns-prop'`,
		"event": `select e.message, t.namespace from event e join event_type t on t.id = e.event_type_id
			where t.name = 'ns-event'`,
	} {
		got := landed(sql)
		want := map[string]string{"1": "builtin", "2": "local"}
		if lane != "metric" {
			want = map[string]string{"a": "builtin", "b": "local"}
		}
		if len(got) != len(want) {
			t.Errorf("%s: landed %v, want %v", lane, got, want)
			continue
		}
		for v, ns := range want {
			if got[v] != ns {
				t.Errorf("%s: sample %q landed in %q, want %q", lane, v, got[v], ns)
			}
		}
	}
}

// A sample naming a namespace that holds no row of its key lands nothing: the
// batch is refused rather than falling back along the search path.
func TestAQualifiedSampleNeverFallsBackAlongTheSearchPath(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: "only-local", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: "codec-1", Namespace: "builtin", Key: "only-local", Value: 1},
	}); err == nil {
		t.Fatal("a sample naming builtin/only-local landed; builtin holds no such row")
	}
	if err := gw.InsertEvents(ctx, storage.PushWriter(), []storage.EventWrite{
		{OwnerKind: "component", OwnerID: "codec-1", Namespace: "acme", Key: "only-local", Message: "m"},
	}); err == nil {
		t.Fatal("an event naming acme/only-local landed; acme holds no such row")
	}
}

// The writer check reads the row a qualified sample lands on (#1433): a calc
// rule owns the operator's calc-out, so a push of the bare name is refused,
// while a push naming builtin/calc-out, a collected row no rule outputs, lands.
func TestAQualifiedSampleIsHeldToItsOwnRowsWriter(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	for _, name := range []string{"calc-in", "calc-out"} {
		if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: name, DataType: "float"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := gw.UpsertMetricType(ctx, storage.MetricType{Name: "calc-out", DataType: "float", Official: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "calc", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "calc-in"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"},
		OutputKey: "calc-out"}, all); err != nil {
		t.Fatalf("calc rule: %v", err)
	}
	if err := gw.BindCalcRuleEverywhere(ctx, rules.OwnerComponent, "calc"); err != nil {
		t.Fatalf("bind the calc rule: %v", err)
	}
	w := storage.PushWriter()
	if err := gw.InsertMetricSamples(ctx, w, []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: "codec-1", Key: "calc-out", Value: 1},
	}); err == nil {
		t.Error("a push of the bare calc-out landed; the operator's row is a calc rule's")
	}
	if err := gw.InsertMetricSamples(ctx, w, []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: "codec-1", Namespace: "builtin", Key: "calc-out", Value: 1},
	}); err != nil {
		t.Errorf("a push of builtin/calc-out was refused: %v; no rule outputs builtin's row", err)
	}
}

// A landed batch marks no calc rule for a qualified sample (#1433): the rule
// reads calc-in by its bare name, the operator's row, so builtin/calc-in landing
// on the platform's row leaves it un-pending, while a bare calc-in marks it.
func TestALandedQualifiedSampleMarksNoCalcRule(t *testing.T) {
	t.Parallel()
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
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	for _, name := range []string{"calc-in", "calc-out"} {
		if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: name, DataType: "float"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := gw.UpsertMetricType(ctx, storage.MetricType{Name: "calc-in", DataType: "float", Official: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "calc", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "calc-in"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"},
		OutputKey: "calc-out"}, all); err != nil {
		t.Fatalf("calc rule: %v", err)
	}
	if err := gw.BindCalcRuleEverywhere(ctx, rules.OwnerComponent, "calc"); err != nil {
		t.Fatalf("bind the calc rule: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	pending := func() int {
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from component_calc_rule_pending`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	land := func(id, namespace string) {
		t.Helper()
		if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: id, Writer: storage.PushWriter(),
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "codec-1", Namespace: namespace, Key: "calc-in", Value: 1, Source: "push"}},
		}); err != nil {
			t.Fatalf("land %s: %v", id, err)
		}
	}
	land("qualified", "builtin")
	if n := pending(); n != 0 {
		t.Errorf("builtin/calc-in marked %d calc rules pending; the rule reads the operator's calc-in", n)
	}
	// A stale ingest catalog (ADR-1279) may still believe builtin/calc-in is the
	// row the bare name reaches, from before the operator's calc-in existed,
	// and flag it so (#1457). The landing transaction holds the flag to the
	// catalog as it reads it, so the sample is judged by no rule all the same.
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "stale-flag", Writer: storage.PushWriter(),
		Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "codec-1", Namespace: "builtin", BareInEffect: true, Key: "calc-in", Value: 1, Source: "push"}},
	}); err != nil {
		t.Fatalf("land stale-flag: %v", err)
	}
	if n := pending(); n != 0 {
		t.Errorf("builtin/calc-in flagged BareInEffect by a stale catalog marked %d calc rules pending, want 0", n)
	}
	land("bare", "")
	if n := pending(); n != 1 {
		t.Errorf("a bare calc-in marked %d calc rules pending, want 1", n)
	}
}

// A qualified sample is written in its namespace exactly, and judged as a
// bare one only when the caller says the row is also the one the bare name
// reaches (#1457): local/calc-in so flagged marks the calc rule reading
// calc-in, and once the operator's calc-in is deleted the same write is
// refused rather than landing on builtin's calc-in by the search path.
func TestAQualifiedSampleOfTheBareRowIsJudgedAndNeverFallsBackToOg(t *testing.T) {
	t.Parallel()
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
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	for _, name := range []string{"calc-in", "calc-out"} {
		if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: name, DataType: "float"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := gw.UpsertMetricType(ctx, storage.MetricType{Name: "calc-in", DataType: "float", Official: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "calc", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "calc-in"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"},
		OutputKey: "calc-out"}, all); err != nil {
		t.Fatalf("calc rule: %v", err)
	}
	if err := gw.BindCalcRuleEverywhere(ctx, rules.OwnerComponent, "calc"); err != nil {
		t.Fatalf("bind the calc rule: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	count := func(sql string) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	sample := storage.MetricSampleWrite{OwnerKind: "component", OwnerID: "codec-1", Namespace: "local", BareInEffect: true, Key: "calc-in", Value: 1, Source: "push"}
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "local", Writer: storage.PushWriter(), Metrics: []storage.MetricSampleWrite{sample}}); err != nil {
		t.Fatalf("land local/calc-in: %v", err)
	}
	if n := count(`select count(*) from component_calc_rule_pending`); n != 1 {
		t.Errorf("local/calc-in, the row calc-in reaches, marked %d calc rules pending, want 1", n)
	}
	if err := gw.DeleteCalcRule(ctx, "", rules.OwnerComponent, "calc", all); err != nil {
		t.Fatalf("delete calc rule: %v", err)
	}
	// A type is deleted only once its values have aged out (#4550).
	if _, err := conn.Exec(ctx, `delete from metric`); err != nil {
		t.Fatalf("age out the sample: %v", err)
	}
	if err := gw.DeleteMetricType(ctx, "", "calc-in"); err != nil {
		t.Fatalf("delete local calc-in: %v", err)
	}
	sample.Value = 2
	_, err = gw.LandBatch(ctx, storage.IngestBatch{BatchID: "stale", Writer: storage.PushWriter(), Metrics: []storage.MetricSampleWrite{sample}})
	if err == nil {
		t.Error("local/calc-in landed after the operator's calc-in was deleted, want it refused")
	}
	if n := count(`select count(*) from metric m join metric_series s on s.id = m.series_id
		join metric_type t on t.id = s.metric_type_id where t.namespace = 'builtin' and t.name = 'calc-in'`); n != 0 {
		t.Errorf("%d samples landed on builtin/calc-in; a sample naming local never falls back to builtin", n)
	}
}
