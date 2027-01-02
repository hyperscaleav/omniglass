package storage_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Retention drops one endpoint's row (#4548). What another endpoint lost at
// the same instance name is still removed, as long as its values are stored.

// outletRig is the end row rig with a second endpoint whose table has outlets,
// named as the first table's rows are.
type outletRig struct {
	*endRowRig
	outletTask string
}

func newOutletRig(t *testing.T, key string) *outletRig {
	t.Helper()
	r := &outletRig{endRowRig: newEndRowRig(t, rowLanes[0])}
	spec := `{"version": 1, "transport": "https",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "outlets", "schedule": {"every": "30s"}, "request": {"path": "/outlets"},
			"records": "@this", "row": "outlet", "instance": {"jsonpath": "id"},
			"emits": [{"name": "` + key + `", "extract": {"jsonpath": "v"}}]}]}`
	_, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "outlet-table", Label: "Outlet table", Version: "1.0.0", Spec: []byte(spec)})
	r.must(t, err)
	name, node, c := "outlet-table", "edge-t", "rack-t"
	_, err = r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &c, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.2"}}, all)
	r.must(t, err)
	r.must(t, r.conn.QueryRow(r.ctx, `select t.id from task t join endpoint e on e.id = t.endpoint_id
		where e.component = $1::uuid and t.spec->>'function' = 'outlets'`, r.comp).Scan(&r.outletTask))
	return r
}

// outlet lands one complete read of the outlet table: outlet "1" in trouble.
func (r *outletRig) outlet(t *testing.T, key string) {
	t.Helper()
	r.seq++
	ts := r.base.Add(time.Duration(r.seq) * time.Second)
	w := storage.OutpostWriter(r.comp, "https")
	w.Outpost = r.outpost
	g := storage.IngestGroup{TaskID: r.outletTask, Writer: w, TableRead: &storage.TableReadWrite{Instances: []string{"1"}}}
	if key == "fan-speed" {
		g.Metrics = []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp, Key: key, Instance: "1", Source: "https", Value: 1400, TS: ts}}
	} else {
		g.Properties = []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.comp, Key: key, Instance: "1", Source: "https", Value: "off", TS: ts}}
	}
	res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("outlets-%d", r.seq), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land outlets: %+v %v", res, err)
	}
	r.settle(t)
}

// longAgo moves the end of one endpoint's ended rows back a month.
func (r *outletRig) longAgo(t *testing.T, endpoint string) {
	t.Helper()
	_, err := r.conn.Exec(r.ctx, `update table_instance ti set ended_at = ti.ended_at - interval '30 days'
		from endpoint e where e.id = ti.endpoint_id and e.name = $1 and ti.ended_at is not null`, endpoint)
	r.must(t, err)
}

// ageOut drops one endpoint's raw samples, as retention has by the time its
// ended rows are pruned.
func (r *outletRig) ageOut(t *testing.T, endpoint string) {
	t.Helper()
	_, err := r.conn.Exec(r.ctx, `delete from metric m using metric_series s where s.id = m.series_id and s.source = $1`, endpoint)
	r.must(t, err)
}

func (r *outletRig) prune(t *testing.T, endpoint string, want int64) {
	t.Helper()
	r.ageOut(t, endpoint)
	n, err := r.gw.PruneEndedInstances(r.ctx, time.Now().Add(-7*24*time.Hour), 100)
	r.must(t, err)
	if n != want {
		t.Fatalf("pruned %d, want %d", n, want)
	}
}

func (r *outletRig) losses(t *testing.T) (n int) {
	t.Helper()
	r.must(t, r.conn.QueryRow(r.ctx, `select count(*) from value_lost where instance = '1'`).Scan(&n))
	return n
}

// twoEnded has one kind of rule read outlet "1", ends the port of that name and
// then the outlet, and moves the port's end a month back. Its rules read fan
// "2" too, so that a later read has them run again.
func twoEnded(t *testing.T, reader, key string) *outletRig {
	t.Helper()
	r := newOutletRig(t, key)
	row, reduce := `slot.seat["power-state"]["1"] == "off"`, `any(n, # == "off") ? 1.0 : 0.0`
	if key == "fan-speed" {
		row, reduce = `slot.seat["fan-speed"]["1"] > 1000`, `max(n) > 1000 ? 1.0 : 0.0`
	}
	other := ` || slot.seat["fan-speed"]["2"] > 1000`
	switch reader {
	case "system":
		r.systemRule(t, row+other)
	case "calc":
		r.calcRule(t, rules.OwnerComponent, key, "1", reduce)
		r.eventRule(t, "trouble", `value > 0`)
	case "syscalc":
		r.calcRule(t, rules.OwnerSystem, key, "1", reduce)
		r.systemRule(t, `system["trouble"] > 0`+other)
	}
	r.ports(t, map[string]bool{"1": false, "2": false})
	r.outlet(t, key)
	r.alarms(t, "reported", 1)
	// The port ends while the outlet still gives its value, then the outlet.
	var http string
	r.must(t, r.conn.QueryRow(r.ctx, `select id::text from endpoint where component = $1::uuid and name = 'http'`, r.comp).Scan(&http))
	r.ports(t, map[string]bool{"2": false})
	_, err := r.conn.Exec(r.ctx, `update table_instance set ended_at = now(), end_reason = 'expired' where endpoint_id = $1::uuid and instance = '1'`, http)
	r.must(t, err)
	_, err = r.gw.EndInstance(r.ctx, "", "rack-t", "1", nil, all, all)
	r.must(t, err)
	r.settle(t)
	r.alarms(t, "both ended", 0)
	r.longAgo(t, "http")
	return r
}

func TestPruningOneEndpointsRowKeepsWhatAnotherLost(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, key string }{{"another type", "power-state"}, {"the same type", "fan-speed"}} {
		for _, reader := range rowReaders[1:] {
			t.Run(c.name+"/"+reader, func(t *testing.T) {
				t.Parallel()
				r := twoEnded(t, reader, c.key)
				r.prune(t, "http", 1)
				r.ports(t, map[string]bool{"2": false})
				r.alarms(t, "pruned the port", 0)
				if r.losses(t) == 0 {
					t.Error("the outlet's loss was dropped while its values are stored")
				}
				// The outlet ages out too, and takes its loss with it.
				r.longAgo(t, "https")
				r.prune(t, "https", 1)
				if n := r.losses(t); n != 0 {
					t.Errorf("%d losses left with nothing stored, want none", n)
				}
			})
		}
	}
}

// Both endpoints' rows go in one pass, and neither counts for the other.
func TestPruningBothEndpointsRowsDropsTheLoss(t *testing.T) {
	t.Parallel()
	r := twoEnded(t, "calc", "fan-speed")
	r.longAgo(t, "https")
	r.ageOut(t, "http")
	r.prune(t, "https", 2)
	if n := r.losses(t); n != 0 {
		t.Errorf("%d losses left with nothing stored, want none", n)
	}
}

// A deleted endpoint's instances age out with what was lost of them, and leave
// what another endpoint lost.
func TestPruningADeletedEndpointsInstanceDropsItsLoss(t *testing.T) {
	t.Parallel()
	for _, deleted := range []string{"https", "http"} {
		t.Run(deleted, func(t *testing.T) {
			t.Parallel()
			r := twoEnded(t, "calc", "fan-speed")
			var id string
			r.must(t, r.conn.QueryRow(r.ctx, `select id::text from endpoint where component = $1::uuid and name = $2`, r.comp, deleted).Scan(&id))
			r.must(t, r.gw.DeleteEndpoint(r.ctx, "", id, all, all))
			// The delete's follow-up writes down what is lost (#4547, #4611), so the
			// values may only age out once it is done, as they do on a server.
			storage.ExportWaitRecordValues(r.gw)
			_, err := r.conn.Exec(r.ctx, `update deleted_endpoint_instance set ended_at = now() - interval '30 days'`)
			r.must(t, err)
			r.ageOut(t, "http")
			r.ageOut(t, deleted)
			_, err = r.gw.PruneEndedInstances(r.ctx, time.Now().Add(-7*24*time.Hour), 100)
			r.must(t, err)
			// The port's end is a month old either way, so only the outlet's
			// values can be left.
			if got, want := r.losses(t) > 0, deleted == "http"; got != want {
				t.Errorf("after the %s endpoint is pruned, a loss is left = %v, want %v", deleted, got, want)
			}
		})
	}
}

// A loss written for another reason, such as a link that ended, is of values
// stored under the service's source. Pruning the component's own row of that
// name leaves it.
func TestPruningARowKeepsALossOfAnotherSourcesValues(t *testing.T) {
	t.Parallel()
	r := &outletRig{endRowRig: newEndRowRig(t, rowLanes[0])}
	r.ports(t, map[string]bool{"1": false, "2": false})
	for _, q := range []string{
		`insert into property (owner_kind, component_id, property_type_id, instance, value, ts, provenance, source)
			select owner_kind, component_id, property_type_id, instance, value, ts, provenance, 'svc/http' from property where instance = '1' limit 1`,
		`insert into value_lost (component_id, property_type_id, instance, said_at, lost_at)
			select component_id, property_type_id, instance, ts, now() from property where source = 'svc/http'`,
	} {
		_, err := r.conn.Exec(r.ctx, q)
		r.must(t, err)
	}
	_, err := r.gw.EndInstance(r.ctx, "", "rack-t", "1", nil, all, all)
	r.must(t, err)
	r.longAgo(t, "http")
	r.prune(t, "http", 1)
	if n := r.losses(t); n != 1 {
		t.Errorf("%d losses left, want the one of the service's value", n)
	}
}
