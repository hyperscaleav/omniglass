package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// A table row's liveness (#2886, ADR-2877 point 4, the part this slice
// builds): a row instance is live while the latest complete read of its
// table contained it. A row an earlier read saw and the latest lacks is not
// live (slice #2887 makes it missing since that read); a later read that
// sees it again makes it live, its series continuous. A read is its task's,
// so the row is its endpoint's table's, and a spec that stops reading the
// table keeps none of its rows live.

// tableSpec is an http driver whose one poll reads the rack's fans as a
// table, each row named by its id.
func tableSpec(records string) []byte {
	return []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"path": "/fans"},
			"records": "` + records + `", "row": "fan", "instance": {"jsonpath": "id"},
			"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)
}

type tableRig struct {
	ctx           context.Context
	gw            *storage.PG
	conn          *pgx.Conn
	dsn           string
	comp, outpost string
	task          string
	drv           *storage.Driver
	base          time.Time
	seq           int
}

func newTableRig(t *testing.T) *tableRig {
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
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "rack-t"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-t"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	drv, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "rack-table", Label: "Rack table", Version: "1.0.0", Spec: tableSpec("fans")})
	if err != nil {
		t.Fatalf("create a driver reading its fans as a table: %v", err)
	}
	name, node, c := "rack-table", "edge-t", "rack-t"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &name, Component: &c, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.1"}}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	r := &tableRig{ctx: ctx, gw: gw, conn: conn, dsn: dsn, comp: comp.ID, drv: drv, base: time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)}
	if err := conn.QueryRow(ctx, `select t.id, (select user_id::text from outpost where name = 'edge-t') from task t
		join endpoint e on e.id = t.endpoint_id where e.component = $1::uuid and t.spec->>'function' = 'fans'`, r.comp).Scan(&r.task, &r.outpost); err != nil {
		t.Fatalf("the table poll's task: %v", err)
	}
	return r
}

// read lands one complete read of the fan table: a fan-speed sample for
// each row, and the read's rows, as the consumer lands a table poll's group.
func (r *tableRig) read(t *testing.T, rows map[string]float64, order ...string) {
	t.Helper()
	r.seq++
	ts := r.base.Add(time.Duration(r.seq) * time.Minute)
	w := storage.OutpostWriter(r.comp, "http")
	w.Outpost = r.outpost
	g := storage.IngestGroup{TaskID: r.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: order}}
	for _, in := range order {
		g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed",
			Instance: in, Source: "http", Value: rows[in], TS: ts})
	}
	res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("table-%d", r.seq), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land read %d: %+v %v", r.seq, res, err)
	}
}

func (r *tableRig) fanSpeed(t *testing.T) storage.EffectiveMetric {
	t.Helper()
	return metricsByName(mustEffectiveMetrics(t, r.gw, "component", "rack-t", scope.Set{All: true}))["fan-speed"]
}

func TestARowIsLiveWhileTheLatestCompleteReadContainsIt(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)

	r.read(t, map[string]float64{"f1": 1200, "f2": 1400, "f3": 900}, "f1", "f2", "f3")
	if m := r.fanSpeed(t); m.InstanceCount != 3 {
		t.Fatalf("a read of three rows: want 3 live instances, got %+v", m)
	}

	// The next complete read lacks f2: its newer value is not live, the
	// owner-level read reduces over f1 and f3 alone.
	r.read(t, map[string]float64{"f1": 1210, "f3": 910}, "f1", "f3")
	if m := r.fanSpeed(t); m.InstanceCount != 2 {
		t.Fatalf("f2 gone from the latest read: want 2 live instances, got %+v", m)
	}

	// An empty table is a complete read of no rows: none is live.
	r.read(t, nil)
	if m := r.fanSpeed(t); m.InstanceCount != 0 {
		t.Fatalf("an empty table: want no live instance, got %+v", m)
	}

	// f2 returns: live again, at the same instance.
	r.read(t, map[string]float64{"f2": 1500}, "f2")
	if m := r.fanSpeed(t); m.InstanceCount != 1 || m.Instance != "f2" || string(m.Value) != "1500" {
		t.Fatalf("f2 back: want fan-speed 1500 from f2 alone, got %+v", m)
	}
	var series int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from metric_series where owner_id = $1::uuid and instance = 'f2'`, r.comp).Scan(&series); err != nil || series != 1 {
		t.Fatalf("f2's series: %d (%v), want the one series it resumed", series, err)
	}
}

// Reads are ordered by their arrival, the server's clock, never by the time
// an outpost stamped (#2886 review): an outpost whose clock ran a day ahead
// must not freeze its table once the clock is corrected, its later reads
// judged older than the one it future-dated.
func TestAFutureDatedReadDoesNotFreezeTheTable(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.seq = 24 * 60 // a day past the rig's base, the outpost's clock ahead
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.seq = 1 // the clock corrected
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	if m := r.fanSpeed(t); m.InstanceCount != 1 || m.Instance != "f1" {
		t.Fatalf("a read of f1 alone after a future-dated read of both: want f1 alone live, got %+v", m)
	}
}

// Two reads of one table in one batch (a run now beside a scheduled run):
// the later is the table's word, and a row only the earlier saw is not live.
func TestTheLaterOfTwoReadsInOneBatchStands(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	w := storage.OutpostWriter(r.comp, "http")
	w.Outpost = r.outpost
	group := func(rows ...string) storage.IngestGroup {
		g := storage.IngestGroup{TaskID: r.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: rows}}
		for _, in := range rows {
			g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed",
				Instance: in, Source: "http", Value: 1000, TS: r.base})
		}
		return g
	}
	res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "two-reads", Groups: []storage.IngestGroup{group("f1", "f2"), group("f1")}})
	if err != nil || !res.Landed {
		t.Fatalf("land: %+v %v", res, err)
	}
	if m := r.fanSpeed(t); m.InstanceCount != 1 || m.Instance != "f1" {
		t.Fatalf("a read of both then one of f1 in one batch: want f1 alone live, got %+v", m)
	}
}

// A table's rows are live only while its driver still reads the table
// (#1217's rule carried over): a spec whose poll no longer reads records,
// or no longer emits the key, keeps none of them live.
func TestARowEndsWhenItsSpecStopsReadingTheTable(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: tableSpec("blowers")}); err != nil {
		t.Fatalf("read another table: %v", err)
	}
	if m := r.fanSpeed(t); m.InstanceCount != 2 {
		t.Fatalf("the poll still reads a table emitting fan-speed: want 2 live instances until its next read, got %+v", m)
	}
	plain := []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"path": "/fans"},
			"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)
	if _, err := r.gw.UpdateDriver(r.ctx, "", r.drv.ID, storage.DriverPatch{Spec: plain}); err != nil {
		t.Fatalf("read no table: %v", err)
	}
	if m := r.fanSpeed(t); m.InstanceCount != 0 {
		t.Fatalf("a poll reading no table: want no row live, got %+v", m)
	}
}
