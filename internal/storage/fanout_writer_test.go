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

// fanFixture is a service (disp-1) that manages one system on one record,
// and a second system nothing manages.
type fanFixture struct {
	writerFixture
	managedBy, observed, unobserved string
	// relationship is the one by which disp-1 manages room-a.
	relationship string
}

// manages makes the manages relationship by which upstream's record
// (ucc-room-id, value) is about the downstream, and returns its id.
func (f writerFixture) manages(t *testing.T, upstream, value, kind, downstream string) string {
	t.Helper()
	r, err := f.gw.CreateRelationship(f.ctx, f.actor, storage.RelationshipSpec{Type: "manages", UpstreamKind: "component", Upstream: upstream,
		DownstreamKind: kind, Downstream: downstream, Key: "ucc-room-id", Value: value}, allRelScopes())
	if err != nil {
		t.Fatalf("manage %s on %s from %s: %v", downstream, value, upstream, err)
	}
	return r.ID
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
	ff := fanFixture{writerFixture: f, relationship: f.manages(t, "disp-1", "zr-a", "system", "room-a")}
	for name, dst := range map[string]*string{"disp-1": &ff.managedBy} {
		if err := f.conn.QueryRow(f.ctx, `select id::text from component where name = $1`, name).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	for name, dst := range map[string]*string{"room-a": &ff.observed, "room-b": &ff.unobserved} {
		if err := f.conn.QueryRow(f.ctx, `select id::text from system where name = $1`, name).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	return ff
}

// TestFanoutWriterIsHeldToWhatItsServiceManages: the fan-out writer
// (ADR-1282 point 6) lands a collected key on a system or component its
// service manages, and the gateway refuses, before anything lands, a row on
// any other, and any key outside the collected class: an outpost-probe key, a
// platform key, a calc rule's output.
func TestFanoutWriterIsHeldToWhatItsServiceManages(t *testing.T) {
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
	w := storage.FanoutWriter(f.managedBy)
	metric := func(owner, key string) []storage.MetricSampleWrite {
		return []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: owner, Key: key, Value: 1, Source: "disp-1/http"}}
	}
	if err := f.gw.InsertMetricSamples(f.ctx, w, metric(f.observed, "participant-count")); err != nil {
		t.Fatalf("a collected key on an observed system: %v", err)
	}
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` metric where system_id = $1 and provenance = 'observed'`, f.observed); n != 1 {
		t.Fatalf("the fanned metric landed %d rows on its owner, want one observed row", n)
	}
	for _, c := range []struct {
		name string
		err  error
	}{
		{"a system the service does not manage", f.gw.InsertMetricSamples(f.ctx, w, metric(f.unobserved, "participant-count"))},
		{"an outpost-probe key", f.gw.InsertMetricSamples(f.ctx, w, metric(f.observed, "tcp-connect-time"))},
		{"a calc rule's output", f.gw.InsertMetricSamples(f.ctx, w, metric(f.observed, "avg-uptime"))},
		{"a platform key", f.gw.InsertPropertySamples(f.ctx, w, []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: f.observed, Key: "health", Value: "ok"}})},
		{"a system another service manages", f.gw.InsertMetricSamples(f.ctx, storage.FanoutWriter(f.unobserved), metric(f.observed, "participant-count"))},
		{"the service itself", f.gw.InsertMetricSamples(f.ctx, w, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.managedBy, Key: "participant-count", Value: 1}})},
	} {
		if !errors.Is(c.err, storage.ErrKeyWriterRefused) {
			t.Errorf("%s: err = %v, want ErrKeyWriterRefused", c.name, c.err)
		}
	}
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` metric`); n != 1 {
		t.Errorf("a refused fan-out landed rows: %d metric rows, want the one admitted", n)
	}
}

// TestRecordsResolveInOneRead: the fan-out's read (system mode) maps each
// record a batch names to what its relationship says it is about, and leaves
// an unmatched one out, naming the service. Every service a tick names
// resolves in the same read, each against its own relationships alone
// (#1582), and a service that is no component resolves to nothing.
func TestRecordsResolveInOneRead(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "disp-9"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	f.manages(t, "disp-9", "zr-a", "system", "room-b")
	var other string
	if err := f.conn.QueryRow(f.ctx, `select id::text from component where name = 'disp-9'`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	zrA, zrZ := storage.IdentityKey{Key: "ucc-room-id", Value: "zr-a"}, storage.IdentityKey{Key: "ucc-room-id", Value: "zr-z"}
	got, err := f.gw.ResolveRecordOwners(f.ctx, map[string][]storage.IdentityKey{
		f.managedBy:                            {zrA, zrZ},
		other:                                  {zrA},
		"not-a-uuid":                           {zrA},
		"00000000-0000-0000-0000-000000000000": {zrA},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("resolved %d services, want the two that exist: %+v", len(got), got)
	}
	res := got[f.managedBy]
	if res == nil || res.ManagedByName != "disp-1" {
		t.Fatalf("disp-1 resolves to %+v", res)
	}
	if o, ok := res.Owners[zrA]; !ok || o.Kind != "system" || o.ID != f.observed || o.RelationshipID != f.relationship {
		t.Errorf("zr-a on disp-1 resolves to %+v (%v), want room-a through its relationship", o, ok)
	}
	if _, ok := res.Owners[zrZ]; ok {
		t.Error("an unmatched record resolved to an owner")
	}
	if res := got[other]; res == nil || res.ManagedByName != "disp-9" || len(res.Owners) != 1 || res.Owners[zrA].ID != f.unobserved {
		t.Errorf("zr-a on disp-9 resolves to %+v, want its own service's room-b", res)
	}
}

// TestAStaleFanOutIsRedeliveredNotDropped: a relationship ended between the
// ingest's resolve and the batch's transaction makes its fanned rows stale.
// The batch is not refused (which would drop the service's own rows and every
// other owner's with it): it fails for now, writes nothing, and the
// redelivery resolves its records afresh. So does a row on an owner none of
// the batch's relationships lead to, and a relationship ended while its
// service still manages the same system on another record: the ended record
// stops at once.
func TestAStaleFanOutIsRedeliveredNotDropped(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanFixture(t)
	land := func(owner string, relationships ...string) error {
		_, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "stale", Writer: storage.PushWriter(),
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.managedBy, Key: "participant-count", Value: 1}},
			Fanned: &storage.FannedRows{Writer: storage.FanoutWriter(f.managedBy), Relationships: relationships, Metrics: []storage.MetricSampleWrite{
				{OwnerKind: "system", OwnerID: owner, Key: "participant-count", Value: 2, Source: "disp-1/http", Record: &storage.RecordRef{IdentityKey: storage.IdentityKey{Key: "ucc-room-id", Value: "zr-a"}}}}},
		})
		return err
	}
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "disp-9"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	second := f.manages(t, "disp-1", "zr-a2", "system", "room-a")
	elsewhere := f.manages(t, "disp-9", "zr-a", "system", "room-a")
	if err := f.gw.EndRelationship(f.ctx, f.actor, second, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"a row on a system no relationship leads to":        land(f.unobserved, f.relationship),
		"a row naming no relationship":                      land(f.observed),
		"an ended relationship to a system observed still":  land(f.observed, second),
		"an ended relationship beside the live one":         land(f.observed, f.relationship, second),
		"another service's relationship to the same system": land(f.observed, elsewhere),
		"a relationship that does not exist":                land(f.observed, "00000000-0000-0000-0000-000000000000"),
	} {
		if err == nil || storage.IsRefusedWrite(err) || !errors.Is(err, storage.ErrFanoutStale) {
			t.Errorf("%s: err = %v (refused %v), want ErrFanoutStale, redelivered", name, err, storage.IsRefusedWrite(err))
		}
	}
	if n := f.count(t, `select count(*) from `+storagetest.MetricRows+` metric`); n != 0 {
		t.Errorf("a stale batch landed %d rows", n)
	}
	if n := f.count(t, `select count(*) from telemetry_receipt where batch_id = 'stale'`); n != 0 {
		t.Error("a stale batch kept its receipt, so its redelivery would land nothing")
	}
}

// TestARecordObservedWhileItsBatchLandsIsResolvedAgain: a batch that resolved
// a record as unmatched, and lands after a person made its relationship, is
// stale: kept as unmatched its value would be lost, so it is resolved again
// and lands. A record whose relationship ended is unmatched as any other is.
func TestARecordObservedWhileItsBatchLandsIsResolvedAgain(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanFixture(t)
	now := time.Now().UTC()
	late := storage.IngestBatch{BatchID: "late", Writer: storage.PushWriter(), Unmatched: []storage.UnmatchedRecordWrite{
		{ManagedByID: f.managedBy, Key: "ucc-room-id", Value: "zr-a", Count: 1, FirstAt: now, LastAt: now, Keys: []string{"call-state"}},
	}}
	if _, err := f.gw.LandBatch(f.ctx, late); !errors.Is(err, storage.ErrFanoutStale) {
		t.Fatalf("landing a record observed since as unmatched = %v, want ErrFanoutStale", err)
	}
	if n := f.count(t, `select (select count(*) from unmatched_record) + (select count(*) from telemetry_receipt where batch_id = 'late')`); n != 0 {
		t.Errorf("the stale batch left %d rows, want none", n)
	}
	if err := f.gw.EndRelationship(f.ctx, f.actor, f.relationship, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.LandBatch(f.ctx, late); err != nil {
		t.Fatalf("the redelivery, once the relationship ended: %v", err)
	}
	if n := f.count(t, `select count(*) from unmatched_record where value = 'zr-a'`); n != 1 {
		t.Errorf("the record is unmatched on %d rows, want one", n)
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
	observed := f.manages(t, "disp-1", "zr-b", "component", "panel-2")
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
			Fanned: &storage.FannedRows{Writer: storage.FanoutWriter(f.managedBy), Relationships: []string{observed}, Metrics: []storage.MetricSampleWrite{
				{OwnerKind: "component", OwnerID: panel, Namespace: namespace, BareInEffect: bare, Key: "fan-in", Value: 2, Source: "disp-1/http", Record: &storage.RecordRef{IdentityKey: storage.IdentityKey{Key: "ucc-room-id", Value: "zr-b"}}}}},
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
