package storage_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A component's ports (#3808): the lab switch's ports and the lab PDU's
// outlets, found by their real drivers' declarations (gantry-poe-snmp,
// ferrite-pdu-snmp) with no port listed anywhere, each showing every value
// reported under it, the LLDP neighbor its driver maps to it, and what is
// plugged into it. Values land through the real ingest path (LandBatch).

// land lands one complete read of comp's poll fn through ingest: each row's
// values by key (a number a metric, text a property), its rows exactly the
// ones given, in order.
func (r *switchRig) land(t *testing.T, comp, fn string, rows map[string]map[string]any, order []string) {
	t.Helper()
	ctx := context.Background()
	conn := connectDSN(t, r.dsn)
	var task, outpost string
	if err := conn.QueryRow(ctx, `select t.id, (select user_id::text from outpost where name = $3) from task t
		join endpoint e on e.id = t.endpoint_id where e.component = $1::uuid and t.spec->>'function' = $2`,
		r.ids[comp], fn, r.outpost).Scan(&task, &outpost); err != nil {
		t.Fatalf("the %s task of %s: %v", fn, comp, err)
	}
	ts := r.tick()
	w := storage.OutpostWriter(r.ids[comp], "snmp")
	w.Outpost = outpost
	g := storage.IngestGroup{TaskID: task, Writer: w, TableRead: &storage.TableReadWrite{Instances: order}}
	for _, row := range order {
		for key, v := range rows[row] {
			switch v := v.(type) {
			case float64:
				g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.ids[comp], Key: key,
					Instance: row, Source: "snmp", Value: v, TS: ts})
			default:
				g.Properties = append(g.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: r.ids[comp], Key: key,
					Instance: row, Source: "snmp", Value: fmt.Sprint(v), TS: ts})
			}
		}
	}
	res, err := r.gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("%s-%s-%d", comp, fn, ts.UnixNano()), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land %s of %s: %+v %v", fn, comp, res, err)
	}
}

// landPorts lands the switch's port table: n ports ge1 to geN, each up at a
// gigabit with its PoE draw, its error count and its ifIndex.
func (r *switchRig) landPorts(t *testing.T, n int) {
	t.Helper()
	rows := map[string]map[string]any{}
	var order []string
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("ge%d", i)
		rows[name] = map[string]any{"link-state": "up", "link-speed": 1000.0, "port-poe-power": float64(i) + 0.5,
			"port-error-count": float64(10 + i), "port-index": fmt.Sprint(i)}
		order = append(order, name)
	}
	r.land(t, "sw-r", "ports", rows, order)
}

func (r *switchRig) portsOf(t *testing.T, comp string, read, systemRead scope.Set) []storage.Port {
	t.Helper()
	got, err := r.gw.ComponentPorts(context.Background(), comp, read, systemRead)
	if err != nil {
		t.Fatalf("ports of %s: %v", comp, err)
	}
	return got
}

func valueOf(p storage.Port, key string) string {
	for _, v := range p.Values {
		if v.Key == key {
			return strings.Trim(string(v.Value), `"`)
		}
	}
	return ""
}

func TestTheSwitchShowsEachPortWithEverythingReportedUnderIt(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	r.landPorts(t, 8)
	r.land(t, "sw-r", "neighbors", map[string]map[string]any{
		"0.2.1": {"lldp-neighbor-name": "cam-r", "lldp-neighbor-port-id": "eth0"},
		"0.4.1": {"lldp-neighbor-name": "tp-r", "lldp-neighbor-port-id": "eth0"},
	}, []string{"0.2.1", "0.4.1"})

	ports := r.portsOf(t, "sw-r", all, all)
	var names []string
	for _, p := range ports {
		names = append(names, p.Name)
	}
	if want := []string{"ge1", "ge2", "ge3", "ge4", "ge5", "ge6", "ge7", "ge8"}; !slices.Equal(names, want) {
		t.Fatalf("ports = %v, want %v", names, want)
	}
	ge2 := ports[1]
	if ge2.Type != "rj45" || ge2.TypeLabel != "RJ45" || ge2.Row != "port" || ge2.Presence != storage.PresenceLive || ge2.StateKey != "link-state" {
		t.Fatalf("ge2 = %+v, want a live RJ45 port whose state is its link", ge2)
	}
	var protocols []string
	for _, p := range ge2.Protocols {
		protocols = append(protocols, p.Name+":"+p.Fact)
	}
	if want := []string{"network:link", "poe:power"}; !slices.Equal(protocols, want) {
		t.Fatalf("ge2 protocols = %v, want %v", protocols, want)
	}
	for key, want := range map[string]string{"link-state": "up", "link-speed": "1000", "port-poe-power": "2.5", "port-error-count": "12", "port-index": "2"} {
		if got := valueOf(ge2, key); got != want {
			t.Errorf("ge2 %s = %q, want %q", key, got, want)
		}
	}
	if len(ge2.Rows) != 1 || ge2.Rows[0].Row != "neighbor" || ge2.Rows[0].Instance != "0.2.1" {
		t.Fatalf("ge2 rows = %+v, want its LLDP neighbor 0.2.1", ge2.Rows)
	}
	if len(ports[3].Rows) != 1 || ports[3].Rows[0].Instance != "0.4.1" || len(ports[0].Rows) != 0 {
		t.Fatalf("ge4 rows = %+v, ge1 rows = %+v; want the neighbor on 4 alone", ports[3].Rows, ports[0].Rows)
	}
}

func TestASwitchWithMorePortsShowsThemAllFromTheSameDriver(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	r.landPorts(t, 24)
	ports := r.portsOf(t, "sw-r", all, all)
	if len(ports) != 24 || ports[23].Name != "ge24" || valueOf(ports[23], "port-index") != "24" {
		t.Fatalf("got %d ports (last %+v), want ge1 to ge24", len(ports), ports[len(ports)-1])
	}
}

func TestThePDUShowsItsOutletsAsPortsWithTheirState(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.component(t, "pdu-r")
	r.ids["pdu-r"] = componentID(t, r.dsn, "pdu-r")
	drv, comp, outpost := "ferrite-pdu-snmp", "pdu-r", r.outpost
	if _, err := r.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.9.41", "community": "sw-r-community"}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true}}, all); err != nil {
		t.Fatalf("attach ferrite-pdu-snmp: %v", err)
	}
	r.land(t, "pdu-r", "outlets", map[string]map[string]any{
		"1": {"outlet-state": "on"}, "2": {"outlet-state": "on"}, "3": {"outlet-state": "on"}, "4": {"outlet-state": "off"},
	}, []string{"1", "2", "3", "4"})
	ports := r.portsOf(t, "pdu-r", all, all)
	var got []string
	for _, p := range ports {
		got = append(got, p.Name+"="+valueOf(p, p.StateKey)+"/"+p.Type+"/"+p.Row)
	}
	if want := []string{"1=on/iec-outlet/outlet", "2=on/iec-outlet/outlet", "3=on/iec-outlet/outlet", "4=off/iec-outlet/outlet"}; !slices.Equal(got, want) {
		t.Fatalf("outlets = %v, want %v", got, want)
	}
	if len(ports[0].Protocols) != 1 || ports[0].Protocols[0].Label != "AC power" {
		t.Fatalf("outlet 1 protocols = %+v, want AC power", ports[0].Protocols)
	}
}

func TestAPortNamesWhatIsPluggedInAndItsSystemOnlyAsFarAsTheReaderReads(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.landPorts(t, 4)
	// Two cameras with one label, in two systems, on ge2 and ge3.
	for _, s := range []struct{ name, label string }{{"room-a", "Room A"}, {"room-b", "Room B"}} {
		if _, err := r.gw.CreateSystem(ctx, r.actor, storage.SystemSpec{Name: s.name, Label: s.label}, all, all, all); err != nil {
			t.Fatalf("create system %s: %v", s.name, err)
		}
	}
	for _, c := range []struct{ name, system string }{{"cam-a", "room-a"}, {"cam-b", "room-b"}} {
		sys := c.system
		if _, err := r.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: c.name, Label: "Camera", SystemName: &sys}, all, all, all, all, all); err != nil {
			t.Fatalf("create %s: %v", c.name, err)
		}
	}
	for comp, port := range map[string]string{"cam-a": "ge2", "cam-b": "ge3"} {
		if _, err := storagetest.Connect(ctx, r.gw, r.actor, comp, storagetest.Link{Upstream: "sw-r", Kind: connection.KindNetworkLink, Port: port}, all); err != nil {
			t.Fatalf("plug %s into %s: %v", comp, port, err)
		}
	}

	ports := r.portsOf(t, "sw-r", all, all)
	ends := func(p storage.Port) string {
		var out []string
		for _, e := range p.PluggedIn {
			out = append(out, e.Name+"|"+e.Label+"|"+e.SystemLabel+"|"+e.Kind)
		}
		return strings.Join(out, ",")
	}
	if got := ends(ports[1]); got != "cam-a|Camera|Room A|network-link" {
		t.Fatalf("ge2 plugged in = %q, want cam-a in Room A", got)
	}
	if got := ends(ports[2]); got != "cam-b|Camera|Room B|network-link" {
		t.Fatalf("ge3 plugged in = %q, want cam-b in Room B", got)
	}

	// A reader of the switch and cam-a alone sees cam-a and not cam-b, and no
	// system it cannot read.
	ids := map[string]string{"sw-r": r.ids["sw-r"], "cam-a": componentID(t, r.dsn, "cam-a")}
	narrow := scope.Set{IDs: []string{ids["sw-r"], ids["cam-a"]}}
	ports = r.portsOf(t, "sw-r", narrow, scope.Set{})
	if got := ends(ports[1]); got != "cam-a|Camera||network-link" {
		t.Fatalf("narrow ge2 = %q, want cam-a with no system named", got)
	}
	if got := ends(ports[2]); got != "" {
		t.Fatalf("narrow ge3 = %q, want nothing (cam-b is out of read)", got)
	}
	// A reader who cannot read the switch is not told it exists.
	if _, err := r.gw.ComponentPorts(ctx, "sw-r", scope.Set{IDs: []string{ids["cam-a"]}}, all); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Fatalf("ports of an unreadable switch = %v, want not found", err)
	}
}

func TestAComponentWhoseDriverDeclaresNoPortsHasNone(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ports := r.portsOf(t, "cam-r", scope.Set{All: true}, scope.Set{All: true})
	if ports == nil || len(ports) != 0 {
		t.Fatalf("ports of a camera with no endpoint = %#v, want an empty list", ports)
	}
}

func componentID(t *testing.T, dsn, name string) string {
	t.Helper()
	var id string
	if err := connectDSN(t, dsn).QueryRow(context.Background(), `select id::text from component where name = $1`, name).Scan(&id); err != nil {
		t.Fatalf("id of %s: %v", name, err)
	}
	return id
}

// The port type catalog (#3808) is boot seed: the table holds exactly the
// catalog's port types, and a type the code no longer ships is deleted on
// the next boot.
func TestTheBootSeedHoldsThePortTypesToTheCatalog(t *testing.T) {
	t.Parallel()
	f := newDepFixture(t)
	ctx := context.Background()
	conn := connectDSN(t, f.dsn)
	rows := func() []string {
		t.Helper()
		got, err := conn.Query(ctx, `select name || ':' || array_to_string(protocols, ',') from port_type order by name`)
		if err != nil {
			t.Fatal(err)
		}
		defer got.Close()
		var out []string
		for got.Next() {
			var s string
			if err := got.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	want := []string{"iec-outlet:ac_power", "rj45:network,poe", "sfp:network"}
	if got := rows(); !slices.Equal(got, want) {
		t.Fatalf("port_type rows = %v, want %v", got, want)
	}
	if _, err := conn.Exec(ctx, `insert into port_type (name, protocols) values ('retired', '{network}')`); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.ReconcilePortTypes(ctx, connection.PortTypes()); err != nil {
		t.Fatal(err)
	}
	if got := rows(); !slices.Equal(got, want) {
		t.Fatalf("after the reconcile port_type rows = %v, want %v (the retired type gone)", got, want)
	}
}
