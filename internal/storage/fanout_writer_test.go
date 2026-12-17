package storage_test

import (
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// fanFixture is an observing component (disp-1) with one identity bound to a system and a
// second system bound to nothing.
type fanFixture struct {
	writerFixture
	observedBy, bound, unbound string
}

func newFanFixture(t *testing.T) fanFixture {
	t.Helper()
	f := newWriterFixture(t)
	all := scope.Set{All: true}
	for _, name := range []string{"room-a", "room-b"} {
		if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: name}, all, all, all); err != nil {
			t.Fatalf("create system %s: %v", name, err)
		}
	}
	sc := storage.IdentityBindingScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}
	if _, err := f.gw.PutIdentityBinding(f.ctx, f.actor, "disp-1", "ucc-room-id", "zr-a", storage.IdentityBindingOwner{Kind: "system", Name: "room-a"}, sc); err != nil {
		t.Fatalf("bind: %v", err)
	}
	var ff fanFixture
	ff.writerFixture = f
	for name, dst := range map[string]*string{"disp-1": &ff.observedBy} {
		if err := f.conn.QueryRow(f.ctx, `select id::text from component where name = $1`, name).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	for name, dst := range map[string]*string{"room-a": &ff.bound, "room-b": &ff.unbound} {
		if err := f.conn.QueryRow(f.ctx, `select id::text from system where name = $1`, name).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	return ff
}

// TestFanoutWriterIsHeldToTheObserverBindings: the fan-out writer (ADR-1282
// point 6) lands a collected key on an owner the observing component's bindings name, and
// the gateway refuses, before anything lands, a row on an owner the observing component
// has not bound, and any key outside the collected class: an outpost-probe key,
// a platform key, a calc rule's output.
func TestFanoutWriterIsHeldToTheObserverBindings(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateMetricType(f.ctx, "", storage.MetricTypeSpec{Name: "avg-uptime", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateCalcRule(f.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "uptime-avg", OwnerKind: "system",
		Inputs: []rules.CalcInput{{Alias: "u", Key: "uptime"}}, Reduce: rules.CalcReduce{Expr: "avg(u)"}, OutputKey: "avg-uptime"}, all); err != nil {
		t.Fatalf("calc rule: %v", err)
	}
	if err := f.gw.BindCalcRuleEverywhere(f.ctx, rules.OwnerSystem, "uptime-avg"); err != nil {
		t.Fatal(err)
	}
	w := storage.FanoutWriter(f.observedBy)
	metric := func(owner, key string) []storage.MetricSampleWrite {
		return []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: owner, Key: key, Value: 1, Source: "disp-1/http"}}
	}
	if err := f.gw.InsertMetricSamples(f.ctx, w, metric(f.bound, "participant-count")); err != nil {
		t.Fatalf("a collected key on a bound owner: %v", err)
	}
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` metric where system_id = $1 and provenance = 'observed'`, f.bound); n != 1 {
		t.Fatalf("the fanned metric landed %d rows on its owner, want one observed row", n)
	}
	for _, c := range []struct {
		name string
		err  error
	}{
		{"an owner the observing component has not bound", f.gw.InsertMetricSamples(f.ctx, w, metric(f.unbound, "participant-count"))},
		{"an outpost-probe key", f.gw.InsertMetricSamples(f.ctx, w, metric(f.bound, "tcp-connect-time"))},
		{"a calc rule's output", f.gw.InsertMetricSamples(f.ctx, w, metric(f.bound, "avg-uptime"))},
		{"a platform key", f.gw.InsertPropertySamples(f.ctx, w, []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: f.bound, Key: "health", Value: "ok"}})},
		{"another observing component's bound owner", f.gw.InsertMetricSamples(f.ctx, storage.FanoutWriter(f.unbound), metric(f.bound, "participant-count"))},
		{"the observing component itself", f.gw.InsertMetricSamples(f.ctx, w, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.observedBy, Key: "participant-count", Value: 1}})},
	} {
		if !errors.Is(c.err, storage.ErrKeyWriterRefused) {
			t.Errorf("%s: err = %v, want ErrKeyWriterRefused", c.name, c.err)
		}
	}
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` metric`); n != 1 {
		t.Errorf("a refused fan-out landed rows: %d metric rows, want the one admitted", n)
	}
}

// TestResolveIdentityBindingsInOneRead: the fan-out's read (system mode, the
// binding is the fence) maps each identity a batch names to its bound owner
// and leaves an unbound one out, naming the observing component. Every observing component a tick
// names resolves in the same read, each against its own bindings alone
// (#1582), and an observing component that is no component resolves to nothing.
func TestResolveIdentityBindingsInOneRead(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "disp-9"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	sc := storage.IdentityBindingScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}
	if _, err := f.gw.PutIdentityBinding(f.ctx, f.actor, "disp-9", "ucc-room-id", "zr-a", storage.IdentityBindingOwner{Kind: "system", Name: "room-b"}, sc); err != nil {
		t.Fatalf("bind on disp-9: %v", err)
	}
	var other string
	if err := f.conn.QueryRow(f.ctx, `select id::text from component where name = 'disp-9'`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	zrA, zrZ := storage.IdentityKey{Key: "ucc-room-id", Value: "zr-a"}, storage.IdentityKey{Key: "ucc-room-id", Value: "zr-z"}
	got, err := f.gw.ResolveIdentityBindings(f.ctx, map[string][]storage.IdentityKey{
		f.observedBy:                           {zrA, zrZ},
		other:                                  {zrA},
		"not-a-uuid":                           {zrA},
		"00000000-0000-0000-0000-000000000000": {zrA},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved %d observing components, want the two that exist: %+v", len(got), got)
	}
	res := got[f.observedBy]
	if res == nil || res.ObservedByName != "disp-1" {
		t.Fatalf("disp-1 resolves to %+v", res)
	}
	if o, ok := res.Owners[zrA]; !ok || o.Kind != "system" || o.ID != f.bound {
		t.Errorf("zr-a on disp-1 resolves to %+v (%v), want the bound system", o, ok)
	}
	if _, ok := res.Owners[zrZ]; ok {
		t.Error("an unbound identity resolved to an owner")
	}
	if res := got[other]; res == nil || res.ObservedByName != "disp-9" || len(res.Owners) != 1 || res.Owners[zrA].ID != f.unbound {
		t.Errorf("zr-a on disp-9 resolves to %+v, want its own observing component's room-b", res)
	}
}

// TestAStaleFanOutIsRedeliveredNotDropped: a binding deleted between the
// ingest's resolve and the batch's transaction makes its fanned rows stale.
// The batch is not refused (which would drop the observing component's own rows and
// every other owner's with it): it fails transiently, writes nothing, and the
// redelivery resolves the bindings afresh.
func TestAStaleFanOutIsRedeliveredNotDropped(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanFixture(t)
	_, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "stale", Writer: storage.PushWriter(),
		Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.observedBy, Key: "participant-count", Value: 1}},
		Fanned: &storage.FannedRows{Writer: storage.FanoutWriter(f.observedBy), Metrics: []storage.MetricSampleWrite{
			{OwnerKind: "system", OwnerID: f.unbound, Key: "participant-count", Value: 2, Source: "disp-1/http"}}},
	})
	if err == nil || storage.IsRefusedWrite(err) || !errors.Is(err, storage.ErrFanoutStale) {
		t.Fatalf("a stale fan-out: err = %v (refused %v), want ErrFanoutStale, redelivered", err, storage.IsRefusedWrite(err))
	}
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` metric`); n != 0 {
		t.Errorf("a stale batch landed %d rows", n)
	}
	if n := f.count(t, `select count(*) from telemetry_receipt where batch_id = 'stale'`); n != 0 {
		t.Error("a stale batch kept its receipt, so its redelivery would land nothing")
	}
}

// TestTheInboxNeverHoldsABoundIdentity: a batch that resolved an identity
// unbound and commits after the operator bound it does not put it back in
// the inbox.
func TestTheInboxNeverHoldsABoundIdentity(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanFixture(t)
	now := time.Now().UTC()
	if _, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "late", Writer: storage.PushWriter(), Unbound: []storage.UnboundIdentityWrite{
		{ObservedByID: f.observedBy, Key: "ucc-room-id", Value: "zr-a", Count: 1, FirstAt: now, LastAt: now, Keys: []string{"call-state"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `select count(*) from unbound_identity where value = 'zr-a'`); n != 0 {
		t.Errorf("a bound identity was written into the inbox (%d rows)", n)
	}
}

// A fanned row's BareInEffect flag is held to the catalog in the landing
// transaction as a group's own row's is (#1457): a kept catalog that predates
// the operator's local/fan-in may flag a fanned builtin/fan-in as the row the bare
// name reaches, and the landing clears it, so no rule reading fan-in judges it.
func TestAStaleFlagOnAFannedRowIsHeldToTheCatalog(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "panel-2"}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	sc := storage.IdentityBindingScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}
	if _, err := f.gw.PutIdentityBinding(f.ctx, f.actor, "disp-1", "ucc-room-id", "zr-b", storage.IdentityBindingOwner{Kind: "component", Name: "panel-2"}, sc); err != nil {
		t.Fatalf("bind: %v", err)
	}
	var panel string
	if err := f.conn.QueryRow(f.ctx, `select id::text from component where name = 'panel-2'`).Scan(&panel); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fan-in", "fan-out"} {
		if _, err := f.gw.CreateMetricType(f.ctx, "", storage.MetricTypeSpec{Name: name, DataType: "float"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.gw.UpsertMetricType(f.ctx, storage.MetricType{Name: "fan-in", DataType: "float", Official: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateCalcRule(f.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "fan-calc", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "fan-in"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"},
		OutputKey: "fan-out"}, all); err != nil {
		t.Fatalf("calc rule: %v", err)
	}
	if err := f.gw.BindCalcRuleEverywhere(f.ctx, rules.OwnerComponent, "fan-calc"); err != nil {
		t.Fatal(err)
	}
	land := func(id, namespace string, bare bool) int {
		t.Helper()
		before := f.count(t, `select count(*) from component_calc_rule_pending`)
		if _, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: id, Writer: storage.PushWriter(),
			Fanned: &storage.FannedRows{Writer: storage.FanoutWriter(f.observedBy), Metrics: []storage.MetricSampleWrite{
				{OwnerKind: "component", OwnerID: panel, Namespace: namespace, BareInEffect: bare, Key: "fan-in", Value: 2, Source: "disp-1/http"}}},
		}); err != nil {
			t.Fatalf("land %s: %v", id, err)
		}
		return f.count(t, `select count(*) from component_calc_rule_pending`) - before
	}
	if n := land("fan-stale-flag", "builtin", true); n != 0 {
		t.Errorf("a fanned builtin/fan-in flagged by a stale catalog marked %d calc rules pending, want 0", n)
	}
	if n := land("fan-bare", "", false); n != 1 {
		t.Errorf("a fanned bare fan-in marked %d calc rules pending, want 1", n)
	}
}
