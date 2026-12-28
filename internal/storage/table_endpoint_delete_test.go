package storage_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Deleting an endpoint that read a table leaves its instances' series to
// retention (#2903, ADR-2877 point 7): the delete cascades the endpoint's
// table_instance rows, which are what PruneEndedInstances walks, so without a
// record the series would never be pruned. An instance of the same
// component read by another endpoint is untouched.
func TestADeletedEndpointsTableInstancesAgeOutLikeEndedOnes(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	all := scope.Set{All: true}

	// A second endpoint of the component (another transport) speaks for its
	// own instance, g1.
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "rack-tcp", Label: "Rack tcp", Version: "1.0.0", Spec: []byte(`{
		"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
		"commands": [{"command_type": "reboot", "request": {"line": "REBOOT"}}]}`)}); err != nil {
		t.Fatalf("create the second driver: %v", err)
	}
	drv2, node, c := "rack-tcp", "edge-t", "rack-t"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv2, Component: &c, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.2"}}, all); err != nil {
		t.Fatalf("attach the second endpoint: %v", err)
	}
	const otherName = "tcp"
	var otherTask string
	if err := r.conn.QueryRow(r.ctx, `select t.id from task t join endpoint e on e.id = t.endpoint_id
		where e.component = $1::uuid and e.name = 'tcp' limit 1`, r.comp).Scan(&otherTask); err != nil {
		t.Fatalf("the second endpoint's task: %v", err)
	}
	land := func(source, task string, rows ...string) {
		r.seq++
		ts := r.base.Add(time.Duration(r.seq) * time.Minute)
		w := storage.OutpostWriter(r.comp, source)
		w.Outpost = r.outpost
		g := storage.IngestGroup{TaskID: task, Writer: w}
		if source == "http" {
			g.TableRead = &storage.TableReadWrite{Instances: rows}
		}
		for _, in := range rows {
			g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed", Instance: in, Source: source, Value: 1000, TS: ts})
			g.Properties = append(g.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "link-state", Instance: in, Source: source, Value: "up", TS: ts})
		}
		if res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("del-%d", r.seq), Groups: []storage.IngestGroup{g}}); err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land: %+v %v", res, err)
		}
	}
	land("http", r.task, "f1", "f2")
	land(otherName, otherTask, "g1")

	held := func(in string) (series, props int) {
		series = r.count(t, `select count(*) from metric_series where owner_id = $1::uuid and instance = '`+in+`'`)
		props = r.count(t, `select count(*) from property where component_id = $1::uuid and instance = '`+in+`'`)
		return
	}
	if err := r.gw.DeleteEndpoint(r.ctx, "", "rack-t/http", all, all); err != nil {
		t.Fatalf("delete the endpoint: %v", err)
	}
	// The lane's own window has taken every raw sample (here by hand).
	if _, err := r.conn.Exec(r.ctx, `delete from metric where series_id in (select id from metric_series where owner_id = $1::uuid)`, r.comp); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(30 * 24 * time.Hour)

	// An instance ended now is not yet past the cutoff.
	if n, err := r.gw.PruneEndedInstances(r.ctx, time.Now().Add(-time.Hour), 100); err != nil || n != 0 {
		t.Fatalf("instances of a deleted endpoint, ended just now: want nothing pruned before the cutoff, got %d (%v)", n, err)
	}
	if n, err := r.gw.PruneEndedInstances(r.ctx, before, 100); err != nil || n != 2 {
		t.Fatalf("f1 and f2 of the deleted endpoint, past the cutoff: want 2 pruned, got %d (%v)", n, err)
	}
	for _, in := range []string{"f1", "f2"} {
		if series, props := held(in); series != 0 || props != 0 {
			t.Fatalf("%s of the deleted endpoint, pruned: want its series and properties gone, got %d %d", in, series, props)
		}
		if n := r.count(t, `select count(*) from property_observed where component_id = $1::uuid and instance = '`+in+`'`); n != 0 {
			t.Fatalf("%s of the deleted endpoint, pruned: want its observed stamps gone (#3091), got %d", in, n)
		}
	}
	if series, props := held("g1"); series != 1 || props == 0 {
		t.Fatalf("g1, live on another endpoint: want its series and properties kept, got %d %d", series, props)
	}
	if n, err := r.gw.PruneEndedInstances(r.ctx, before, 100); err != nil || n != 0 {
		t.Fatalf("a second prune: want nothing left, got %d (%v)", n, err)
	}
}

// A series whose raw samples retention has not taken yet is kept, as for an
// instance that ended.
func TestADeletedEndpointsInstanceWaitsOnItsRawSamples(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	all := scope.Set{All: true}
	r.read(t, map[string]float64{"f1": 1200}, "f1")
	if err := r.gw.DeleteEndpoint(r.ctx, "", "rack-t/http", all, all); err != nil {
		t.Fatalf("delete the endpoint: %v", err)
	}
	before := time.Now().Add(30 * 24 * time.Hour)
	if n, err := r.gw.PruneEndedInstances(r.ctx, before, 100); err != nil || n != 0 {
		t.Fatalf("a deleted endpoint's instance with raw samples left: want nothing pruned, got %d (%v)", n, err)
	}
	if n := r.count(t, `select count(*) from metric_series where owner_id = $1::uuid and instance = 'f1'`); n != 1 {
		t.Fatalf("its series is kept until its samples are pruned: got %d", n)
	}
}

// An endpoint recreated under the same name that reads the instance live has
// taken its series up again: the record of the delete must not prune what it
// writes. One that never reads the instance leaves the record to age out.
func TestARecreatedEndpointKeepsTheSeriesItReadsAndNotTheOnesItDoesNot(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	all := scope.Set{All: true}
	r.read(t, map[string]float64{"f1": 1200, "f2": 1300}, "f1", "f2")
	if err := r.gw.DeleteEndpoint(r.ctx, "", "rack-t/http", all, all); err != nil {
		t.Fatalf("delete the endpoint: %v", err)
	}
	name, node, c := "rack-table", "edge-t", "rack-t"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &c, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.1"}}, all); err != nil {
		t.Fatalf("recreate the endpoint: %v", err)
	}
	if err := r.conn.QueryRow(r.ctx, `select t.id from task t join endpoint e on e.id = t.endpoint_id
		where e.component = $1::uuid and t.spec->>'function' = 'fans'`, r.comp).Scan(&r.task); err != nil {
		t.Fatalf("the recreated endpoint's task: %v", err)
	}
	r.read(t, map[string]float64{"f1": 1250}, "f1") // f2 is not read again
	if _, err := r.conn.Exec(r.ctx, `delete from metric where series_id in (select id from metric_series where owner_id = $1::uuid)`, r.comp); err != nil {
		t.Fatal(err)
	}
	if n, err := r.gw.PruneEndedInstances(r.ctx, time.Now().Add(30*24*time.Hour), 100); err != nil || n != 1 {
		t.Fatalf("f2 never read by the recreated endpoint, f1 read live: want only f2 pruned, got %d (%v)", n, err)
	}
	if n := r.count(t, `select count(*) from metric_series where owner_id = $1::uuid and instance = 'f1'`); n != 1 {
		t.Fatalf("f1, live on the recreated endpoint: want its series kept, got %d", n)
	}
	if n := r.count(t, `select count(*) from metric_series where owner_id = $1::uuid and instance = 'f2'`); n != 0 {
		t.Fatalf("f2, never read again: want its series pruned, got %d", n)
	}
}
