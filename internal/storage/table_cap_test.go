package storage_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// The cap holds across batches landing at once (#2902): two outposts reading
// one component's tables each count the instances it holds before either
// commits, so without a lock between them each would see room and together
// pass the cap. The test makes the race certain: a held trend lock (which
// every metric insert takes shared, after the cap) stops the first batch past
// its cap check, the second starts only once the first waits there, and both
// are released together. The second batch's new rows are refused and recorded
// on its table read the way a one-batch refusal is.
func TestTheInstanceCapHoldsAcrossTwoBatchesLandingAtOnce(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-u"}, all, all); err != nil {
		t.Fatalf("create the second outpost: %v", err)
	}
	// The same fan table over https, the component's second endpoint (one
	// endpoint per transport on a component), read by the second outpost.
	tls := []byte(strings.Replace(string(tableSpec("fans")), `"transport": "http"`, `"transport": "https"`, 1))
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "rack-table-tls", Label: "Rack table (TLS)", Version: "1.0.0", Spec: tls}); err != nil {
		t.Fatalf("create the https driver: %v", err)
	}
	name, node, c := "rack-table-tls", "edge-u", "rack-t"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &c, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.2"}}, all); err != nil {
		t.Fatalf("attach the second outpost's endpoint: %v", err)
	}
	var task2, outpost2 string
	if err := r.conn.QueryRow(r.ctx, `select t.id, o.user_id::text from task t join endpoint e on e.id = t.endpoint_id
		join outpost o on o.user_id = e.outpost_id where e.component = $1::uuid and o.name = 'edge-u' and t.spec->>'function' = 'fans'`,
		r.comp).Scan(&task2, &outpost2); err != nil {
		t.Fatalf("the second outpost's table task: %v", err)
	}

	// The component holds 100 short of the cap.
	const room, each = 100, 150
	rows := map[string]float64{}
	var order []string
	for i := 0; i < storage.MaxInstancesPerKey-room; i++ {
		in := fmt.Sprintf("h%04d", i)
		rows[in], order = 1, append(order, in)
	}
	r.read(t, rows, order...)

	batch := func(id, task, outpost, endpoint, prefix string) storage.IngestBatch {
		w := storage.OutpostWriter(r.comp, endpoint)
		w.Outpost = outpost
		g := storage.IngestGroup{TaskID: task, Writer: w, TableRead: &storage.TableReadWrite{}}
		for i := 0; i < each; i++ {
			in := fmt.Sprintf("%s%04d", prefix, i)
			g.TableRead.Instances = append(g.TableRead.Instances, in)
			g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed",
				Instance: in, Source: endpoint, Value: 1, TS: r.base})
		}
		return storage.IngestBatch{BatchID: id, Groups: []storage.IngestGroup{g}}
	}

	blocker, err := pgx.Connect(r.ctx, r.conn.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close(r.ctx)
	hold, err := blocker.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hold.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.TrendLockKey); err != nil {
		t.Fatalf("hold the trend lock: %v", err)
	}
	waiting := func(n int) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			var got int
			if err := r.conn.QueryRow(r.ctx, `select count(*) from pg_stat_activity
				where datname = current_database() and wait_event_type = 'Lock'`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got >= n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("want %d landings waiting on a lock, got %d", n, got)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	type landed struct {
		res storage.LandResult
		err error
	}
	first, second := make(chan landed, 1), make(chan landed, 1)
	go func() {
		res, err := r.gw.LandBatch(r.ctx, batch("outpost-t", r.task, r.outpost, "http", "a"))
		first <- landed{res, err}
	}()
	waiting(1) // the first batch is past its cap check, at its first metric insert
	go func() {
		res, err := r.gw.LandBatch(r.ctx, batch("outpost-u", task2, outpost2, "https", "b"))
		second <- landed{res, err}
	}()
	waiting(2)
	if err := hold.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []chan landed{first, second} {
		if l := <-ch; l.err != nil || !l.res.Landed {
			t.Fatalf("land: %+v %v", l.res, l.err)
		}
	}

	if n := r.count(t, `select count(*) from table_instance ti join endpoint e on e.id = ti.endpoint_id
		where e.component = $1::uuid and ti.ended_at is null`); n != storage.MaxInstancesPerKey {
		t.Fatalf("two batches of %d new rows landing at once with room for %d: want the cap's %d instances, got %d", each, room, storage.MaxInstancesPerKey, n)
	}
	if n := r.count(t, `select count(*) from metric_series where owner_id = $1::uuid`); n != storage.MaxInstancesPerKey {
		t.Fatalf("want the cap's %d series, got %d", storage.MaxInstancesPerKey, n)
	}
	// The first batch admitted the room and refused the rest; the second,
	// counting behind it, refused every new row. Each refusal is on its own
	// table read and told by its own fault, as a one-batch refusal is.
	refused := func(outpost string) int {
		t.Helper()
		var n int
		if err := r.conn.QueryRow(r.ctx, `select tr.refused_instances from table_read tr join endpoint e on e.id = tr.endpoint_id
			join outpost o on o.user_id = e.outpost_id where e.component = $1::uuid and o.name = $2`, r.comp, outpost).Scan(&n); err != nil {
			t.Fatalf("the table read of %s: %v", outpost, err)
		}
		return n
	}
	if a, b := refused("edge-t"), refused("edge-u"); a != each-room || b != each {
		t.Fatalf("refused on the table reads: want %d (edge-t) and %d (edge-u), got %d and %d", each-room, each, a, b)
	}
	faults := r.faults(t)
	if len(faults) != 2 || !strings.Contains(faults[0], "max_instances") || !strings.Contains(faults[0], "b0000") ||
		!strings.Contains(faults[1], "max_instances") || !strings.Contains(faults[1], fmt.Sprintf("a%04d", room)) {
		t.Fatalf("the refusals: want a fault naming max_instances and b0000, then one naming a%04d, got %q", room, faults)
	}
}
