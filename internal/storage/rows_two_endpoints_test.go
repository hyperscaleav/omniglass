package storage_test

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A row two endpoints list and one stops listing is gone from that one alone
// (#4598): a rule goes by what the other still reads.

// second attaches a second endpoint that reads the same table, and returns how
// to land one complete read of it.
func (r *endRowRig) second(t *testing.T) func(rows map[string]bool) {
	t.Helper()
	sealed, err := storage.NewPG(r.ctx, r.dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	r.must(t, err)
	t.Cleanup(sealed.Close)
	_, err = sealed.CreateSecret(r.ctx, "", storage.SecretSpec{Name: "rack-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, all)
	r.must(t, err)
	_, err = r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "rack-second", Label: "Rack second", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "snmp",
		"inputs": [{"name": "host", "kind": "string", "required": true},
			{"name": "port", "kind": "number", "default": "161"}, {"name": "community", "kind": "secret", "secret_type": "snmp-community", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"walk": {"columns": ["1.3.6.1.4.1.9.1", "1.3.6.1.4.1.9.2"]}}, "row": "fan",
			"emits": [{"name": "power-state", "extract": {"oid": "1.3.6.1.4.1.9.1"}}, {"name": "fan-speed", "extract": {"oid": "1.3.6.1.4.1.9.2"}}]}]}`)})
	r.must(t, err)
	name, node, c := "rack-second", "edge-t", "rack-t"
	_, err = sealed.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &c, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.2", "community": "rack-community"}, SecretRead: all, SecretBind: all, SecretAdmin: all}, all)
	r.must(t, err)
	var task string
	r.must(t, r.conn.QueryRow(r.ctx, `select t.id from task t join endpoint e on e.id = t.endpoint_id
		where e.component = $1::uuid and e.name = 'snmp' and t.spec->>'function' = 'fans'`, r.comp).Scan(&task))
	return func(rows map[string]bool) {
		t.Helper()
		r.seq++
		ts := r.base.Add(time.Duration(r.seq) * time.Second)
		w := storage.OutpostWriter(r.comp, "snmp")
		w.Outpost = r.outpost
		g := storage.IngestGroup{TaskID: task, Writer: w, TableRead: &storage.TableReadWrite{}}
		for in, bad := range rows {
			speed, power := 10.0, "on"
			if bad {
				speed, power = 1400, "off"
			}
			g.TableRead.Instances = append(g.TableRead.Instances, in)
			g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed",
				Instance: in, Source: "snmp", Value: speed, TS: ts})
			g.Properties = append(g.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "power-state",
				Instance: in, Source: "snmp", Value: power, TS: ts})
		}
		res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("second-%d", r.seq), Groups: []storage.IngestGroup{g}})
		if err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land read %d: %+v %v", r.seq, res, err)
		}
		r.settle(t)
	}
}

// endOnFirst ends the row on the first endpoint alone.
func (r *endRowRig) endOnFirst(t *testing.T, how, row string) {
	t.Helper()
	switch how {
	case "hand":
		_, err := r.gw.EndInstance(r.ctx, "", "rack-t", row, &storage.InstanceTableRef{Endpoint: "http", Poll: "fans"}, all, all)
		r.must(t, err)
	case "expired":
		r.ports(t, map[string]bool{"f1": false})
		r.ends(t, time.Now().Add(8*24*time.Hour))
	}
	r.settle(t)
}

func (r *endRowRig) raised(t *testing.T) (n int) {
	t.Helper()
	r.must(t, r.conn.QueryRow(r.ctx, `select count(*) from alarm where raised_by_rule_id is not null or system_event_rule_id is not null`).Scan(&n))
	return n
}

func TestARowEndedOnOneOfTwoEndpointsGoesByTheOther(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"hand", "expired"} {
		for _, other := range []string{"well", "troubled"} {
			t.Run(how+"/other "+other, func(t *testing.T) {
				t.Parallel()
				eachReader(t, rowReaders[1:], func(t *testing.T, base *endRowRig, reader string) {
					bothWays(t, func(t *testing.T, single bool) {
						r := newEndRowRig(t, base.lane)
						r.single = single
						lands := r.second(t)
						r.reads(t, reader, "f2")
						lands(map[string]bool{"f2": other == "troubled"})
						r.ports(t, map[string]bool{"f1": false, "f2": true})
						r.alarms(t, "reported", 1)
						r.endOnFirst(t, how, "f2")
						if other == "well" {
							r.alarms(t, "ended on the one with the bad value", 0)
							return
						}
						r.alarms(t, "the other still reads it bad", 1)
						if n := r.raised(t); n != 1 {
							t.Errorf("%d alarms raised, want the one to stay open", n)
						}
					})
				})
			})
		}
	}
}

// A row the latest read of one endpoint did not list is late, not gone: its
// newer value counts though another endpoint reads the row too.
func TestALateRowBesideAnotherEndpointStillCounts(t *testing.T) {
	t.Parallel()
	eachReader(t, rowReaders[1:], func(t *testing.T, base *endRowRig, reader string) {
		bothWays(t, func(t *testing.T, single bool) {
			r := newEndRowRig(t, base.lane)
			r.single = single
			lands := r.second(t)
			r.reads(t, reader, "f2")
			lands(map[string]bool{"f2": false})
			r.ports(t, map[string]bool{"f1": false, "f2": true})
			r.alarms(t, "reported", 1)
			r.ports(t, map[string]bool{"f1": false})
			r.alarms(t, "f2 is late", 1)
		})
	})
}

// An ended row that comes back saying what it said before moves no value, and
// nothing is written as lost while another endpoint gives it, so the return
// itself has to wake the rules.
func TestARowThatComesBackOnOneOfTwoEndpointsCountsAgain(t *testing.T) {
	t.Parallel()
	eachReader(t, rowReaders[1:], func(t *testing.T, base *endRowRig, reader string) {
		bothWays(t, func(t *testing.T, single bool) {
			r := newEndRowRig(t, base.lane)
			r.single = single
			lands := r.second(t)
			r.reads(t, reader, "f2")
			lands(map[string]bool{"f2": false})
			r.ports(t, map[string]bool{"f1": false, "f2": true})
			r.alarms(t, "reported", 1)
			r.endOnFirst(t, "hand", "f2")
			r.alarms(t, "ended", 0)
			r.ports(t, map[string]bool{"f1": false, "f2": true})
			r.alarms(t, "listed again", 1)
		})
	})
}
