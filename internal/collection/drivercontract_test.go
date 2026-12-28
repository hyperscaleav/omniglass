//go:build linux

// The simulator serves each device on its own 127.250.x.y address, which Linux
// treats as local without configuration.

package collection_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/discovery"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/component/gantrypoe"
	"github.com/hyperscaleav/omniglass/sim/fleet"
	"github.com/hyperscaleav/omniglass/sim/simfleet"
	"github.com/hyperscaleav/omniglass/sim/simtest"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// contractKnownGaps are the (product, driver, poll, signal) rows a driver reads
// that its simulated family does not answer yet. Each is a defect in the
// family or the driver, named by the issue that tracks it; the test fails a
// row that has started to resolve, so the list only ever shrinks. It is empty:
// every signal of every polled driver resolves against its family.
var contractKnownGaps = map[string]string{}

// contractSkip is a driver face the contract leaves unpolled, and why.
type contractSkip struct {
	product, driver, reason string
}

// TestEveryShippedDriverPollResolvesAgainstItsSimulatedFamily is the driver
// contract: for every product the boot seed ships that has a driver and that
// the simulator's catalog serves, each poll the driver declares is run through
// the real collection path (the real SNMP, HTTP(S) and line clients, over
// loopback, with the credentials the simulated fleet's own secrets hold)
// against that product's simulated device, and every metric and property
// signal the poll declares must come back with a value. A family that stops
// answering a field a driver reads fails here naming the product, driver, poll
// and signal.
//
// Everything is generated: the products and their drivers come from the seed,
// the family that serves a product from the shipped simulator catalog, the
// inputs and secrets of an attach from the simulated fleet's own plan, and the
// signals from each driver's spec. A product added to the seed is covered the
// day it ships, with no list to extend. This replaces the golden wire
// transcripts (#2826).
//
// A table read is held to every row the device serves (#2891): an snmp walk's
// complete read names each row the agent answers under its columns (walked
// again here, apart from the collector), and each emit reading a column comes
// back at every one of those rows' instances. A row is named as the poll
// names it (#2892): by its index, or by the column its instance declares,
// read here from the agent's own answer for that column.
func TestEveryShippedDriverPollResolvesAgainstItsSimulatedFamily(t *testing.T) {
	cat := shipped.Catalog(t)
	lanes := contractLanes(t)
	secrets := map[string]map[string]string{}
	for _, s := range devseed.SimSecretSpecs() {
		secrets[s.Name] = s.Fields
	}

	type face struct {
		product, driver string
		spec            *driver.Spec
	}
	var faces []face
	var skips []contractSkip
	skip := func(product, drv, reason string) { skips = append(skips, contractSkip{product, drv, reason}) }

	products := map[string]string{} // product to its profile, the ones served
	for _, p := range fleetProducts() {
		if p.Driver == "" {
			skip(p.Name, "", "the product has no driver")
			continue
		}
		res, served := cat.ForProduct(p.Name)
		if !served {
			skip(p.Name, p.Driver, "no simulator family serves the product")
			continue
		}
		names := []string{p.Driver}
		if ctl, ok := simfleet.Control[p.Driver]; ok {
			names = append(names, ctl) // the device's second face
		}
		for _, name := range names {
			sp, err := fleetDriverSpec(name)
			if err != nil {
				t.Fatalf("%s: %v", p.Name, err)
			}
			switch {
			case len(sp.Polls) == 0:
				skip(p.Name, name, "the driver declares no poll (it listens or receives pushes)")
			case transport.IsPush(sp.Transport):
				skip(p.Name, name, "a push transport: the device sends, nothing polls it")
			case simfleet.Attach[name] == nil:
				t.Errorf("%s: driver %s polls over %s and its product is simulated, but the simulated fleet has no attach for it (sim/simfleet.Attach)", p.Name, name, sp.Transport)
			default:
				products[p.Name] = res.Definition.ID()
				faces = append(faces, face{p.Name, name, sp})
			}
		}
	}
	if len(faces) == 0 {
		t.Fatal("the contract covers no driver face: the seed and the simulator catalog share no polled product")
	}

	// Every covered product is served at once, each on a loopback address of
	// its own and the kernel's ports.
	engine := shipped.Engine(t)
	engine.SetPortMap(sim.EphemeralPorts)
	t.Cleanup(engine.StopAll)
	addrs := map[string]string{}
	var snaps []sim.ComponentSnapshot
	for _, name := range sortedKeys(products) {
		addrs[name] = simtest.ClaimLoopback(t)
		snaps = append(snaps, sim.ComponentSnapshot{ComponentID: name, Hostname: name, LoopbackIP: addrs[name],
			ProfileName: products[name], Product: name, Version: 1,
			// Every device sits in a room: a service that speaks for rooms
			// (booking, recording) lists the room it sits in.
			SiteCode: "contract-site", Building: "contract-building", Room: "contract-room"})
	}
	if err := engine.Sync(snaps); err != nil {
		t.Fatalf("serve the shipped products: %v", err)
	}
	served := map[string]*sim.Component{}
	for _, d := range engine.Components() {
		served[d.ComponentID] = d
	}

	snmp := collection.NewSNMPGetter()
	runner := &collection.Runner{
		SNMP:      snmp,
		SNMPWalk:  snmp,
		Line:      collection.NewLineExchanger(),
		HTTPFetch: collection.NewHTTPFetcher(),
	}
	var covered struct{ products, drivers, polls, signals, rows int }
	coveredProducts := map[string]bool{}
	coveredDrivers := map[string]bool{}

	for _, f := range faces {
		f := f
		t.Run(f.product+"/"+f.driver, func(t *testing.T) {
			if !contractSupported(f.spec.Transport) {
				skip(f.product, f.driver, fmt.Sprintf("a %s poll rides an authenticated stream the outpost holds, which the contract does not build", f.spec.Transport))
				t.Skipf("%s rides a held session", f.spec.Transport)
			}
			dev := served[f.product]
			if dev == nil {
				t.Fatalf("%s: the simulator started no device", f.product)
			}
			target, inputs, err := contractTarget(f.spec, f.driver, addrs[f.product], dev)
			if err != nil {
				t.Fatalf("%s/%s: %v", f.product, f.driver, err)
			}
			task, err := contractTask(f.spec, inputs, secrets, target)
			if err != nil {
				t.Fatalf("%s/%s: %v", f.product, f.driver, err)
			}
			if f.spec.Transport == "tcp" && len(f.spec.Listeners) > 0 {
				task.Session, task.SessionOnly = contractHoldSession(t, f.spec, target), true
			}
			coveredProducts[f.product], coveredDrivers[f.driver] = true, true
			for _, poll := range f.spec.Polls {
				fn, err := contractBake(f.driver, poll, lanes)
				if err != nil {
					t.Fatalf("%s/%s/%s: %v", f.product, f.driver, poll.Name, err)
				}
				pt := task
				pt.Fn = fn
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				samples, faults := runner.CollectDriverPoll(ctx, pt)
				cancel()
				covered.polls++
				for _, e := range faults {
					t.Errorf("product %s, driver %s, poll %s: %v", f.product, f.driver, poll.Name, e)
				}
				// A signal resolves when every record the poll read carries it:
				// a poll over many records (a room list) would otherwise pass on
				// the one record that still answers.
				records := map[int]bool{}
				got := map[int]map[int]bool{} // emit index to the records it resolved in
				var tableRows []string
				atRow := map[int]map[string]bool{} // emit index to the row instances it resolved at
				for _, s := range samples {
					if s.Lane == driver.LaneTable {
						tableRows = append(tableRows, s.Rows...)
						continue
					}
					if w := fn.Request.Walk; w != nil && contractReadsColumn(*w, fn.Emits[s.Emit]) {
						if atRow[s.Emit] == nil {
							atRow[s.Emit] = map[string]bool{}
						}
						atRow[s.Emit][s.Instance] = true
						continue
					}
					records[s.Record] = true
					if got[s.Emit] == nil {
						got[s.Emit] = map[int]bool{}
					}
					got[s.Emit][s.Record] = true
				}
				var served []string
				if w := fn.Request.Walk; w != nil {
					served = contractServedRows(t, pt.Target, pt.Secrets["community"]["community"], *w, fn.Instance)
					covered.rows += len(served)
					sort.Strings(tableRows)
					switch {
					case len(served) == 0:
						t.Errorf("product %s, driver %s, poll %s: the simulated %s family serves no row of the walked table", f.product, f.driver, poll.Name, products[f.product])
					case strings.Join(tableRows, ",") != strings.Join(served, ","):
						t.Errorf("product %s, driver %s, poll %s: the walk's complete read saw rows %v, the agent serves %v", f.product, f.driver, poll.Name, tableRows, served)
					}
				}
				for i, em := range fn.Emits {
					if em.Lane != driver.LaneMetric && em.Lane != driver.LaneProperty {
						continue // an event or a log line fires when something happens
					}
					covered.signals++
					if w := fn.Request.Walk; w != nil && contractReadsColumn(*w, em) {
						var missing []string
						for _, row := range served {
							if !atRow[i][row] {
								missing = append(missing, row)
							}
						}
						if len(missing) > 0 {
							t.Errorf("product %s, driver %s, poll %s, signal %s: the simulated %s family left it out of row(s) %v of %d it serves", f.product, f.driver, poll.Name, em.Name, products[f.product], missing, len(served))
						}
						continue
					}
					key := f.product + "/" + f.driver + "/" + poll.Name + "/" + em.Name
					var missing []int
					for r := range records {
						if !got[i][r] {
							missing = append(missing, r)
						}
					}
					sort.Ints(missing)
					resolved := len(records) > 0 && len(missing) == 0
					if issue, known := contractKnownGaps[key]; known {
						if resolved {
							t.Errorf("%s resolves now: delete it from contractKnownGaps (%s)", key, issue)
						}
						continue
					}
					switch {
					case len(records) == 0:
						t.Errorf("product %s, driver %s, poll %s, signal %s: the simulated %s family answered nothing the poll reads", f.product, f.driver, poll.Name, em.Name, products[f.product])
					case len(missing) > 0:
						t.Errorf("product %s, driver %s, poll %s, signal %s: the simulated %s family left it out of record(s) %v of %d", f.product, f.driver, poll.Name, em.Name, products[f.product], missing, len(records))
					}
				}
			}
		})
	}

	covered.products, covered.drivers = len(coveredProducts), len(coveredDrivers)
	sort.Slice(skips, func(i, j int) bool {
		if skips[i].product != skips[j].product {
			return skips[i].product < skips[j].product
		}
		return skips[i].driver < skips[j].driver
	})
	for _, s := range skips {
		t.Logf("not polled: product %q driver %q: %s", s.product, s.driver, s.reason)
	}
	t.Logf("driver contract: %d products, %d drivers, %d polls, %d metric and property signals and %d table rows resolved against their simulated families; %d driver faces skipped",
		covered.products, covered.drivers, covered.polls, covered.signals, covered.rows, len(skips))
	if covered.products == 0 || covered.polls == 0 || covered.signals == 0 {
		t.Fatalf("the contract covered nothing: %+v", covered)
	}
	// The shipped PDU reads its outlets by a walk (#2891), so a contract that
	// walked no table row has stopped holding table reads to their devices.
	if covered.rows == 0 {
		t.Errorf("the contract covered no table row: no shipped walk resolved against its simulated family")
	}
}

// contractSupported reports the transports the contract polls: snmp, http and
// https, and a tcp line (over a held session where the driver listens, as the
// outpost holds one). A driver on a websocket rides an authenticated stream the
// outpost builds from its endpoint; it is skipped with that reason.
func contractSupported(tr string) bool {
	switch {
	case tr == "snmp", driver.IsHTTP(tr), tr == "tcp":
		return true
	}
	return false
}

// contractHoldSession holds the line session the outpost holds for a tcp
// driver that declares listeners (its poll borrows the held connection, as the
// sensor's banner would otherwise read as the answer), armed as its listeners
// ask, and waits for it to come up.
func contractHoldSession(t *testing.T, sp *driver.Spec, target string) *collection.Session {
	t.Helper()
	var arm []string
	for _, l := range sp.Listeners {
		arm = append(arm, l.Arm...)
	}
	sess := collection.StartSession(collection.SessionConfig{Target: target, Timeout: 5 * time.Second, Dialer: collection.NewLineSessionDialer(), Arm: arm})
	t.Cleanup(sess.Close)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if st, _ := sess.State(); st == collection.SessionUp {
			return sess
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, why := sess.State()
	t.Fatalf("the held line session to %s is %s (%s), want up", target, st, why)
	return nil
}

// contractLanes is each catalog name's lane, from the seed's own metric,
// property and event types: what attach bakes into a task.
func contractLanes(t *testing.T) map[string]string {
	t.Helper()
	raw, err := seed.FactsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var facts struct {
		Metrics    []struct{ Name string } `json:"metric_types"`
		Properties []struct{ Name string } `json:"property_types"`
		Events     []struct{ Name string } `json:"event_types"`
	}
	if err := json.Unmarshal(raw, &facts); err != nil {
		t.Fatal(err)
	}
	lanes := map[string]string{}
	for _, m := range facts.Metrics {
		lanes[m.Name] = driver.LaneMetric
	}
	for _, p := range facts.Properties {
		lanes[p.Name] = driver.LaneProperty
	}
	for _, e := range facts.Events {
		lanes[e.Name] = driver.LaneEvent
	}
	return lanes
}

// contractBake is a poll as attach bakes it into a task spec: the request, the
// records and identity, and each emit with its catalog lane.
func contractBake(drv string, p driver.Poll, lanes map[string]string) (*driver.BakedFunction, error) {
	fn := &driver.BakedFunction{Driver: drv, Function: p.Name, Request: &p.Request, Records: p.Records, RecordKey: p.RecordKey, Instance: p.Instance}
	sched := p.Schedule
	fn.Schedule = &sched
	for _, em := range p.Emits {
		if em.Log != nil {
			fn.Emits = append(fn.Emits, driver.BakedEmit{Lane: driver.LaneLog, Message: em.Message, Attributes: em.Attributes, Log: em.Log, TS: em.TS})
			continue
		}
		// A static instance (selected-source[out1]) rides its bare key's lane.
		bare, _, err := driver.SplitEmitName(em.Name)
		if err != nil {
			return nil, fmt.Errorf("emit %q: %w", em.Name, err)
		}
		lane, ok := lanes[bare]
		if !ok {
			return nil, fmt.Errorf("emit %q is in no seeded metric, property or event type", em.Name)
		}
		fn.Emits = append(fn.Emits, driver.BakedEmit{Name: em.Name, Lane: lane, Extract: em.Extract, Transform: em.Transform,
			Message: em.Message, Attributes: em.Attributes, TS: em.TS})
	}
	return fn, nil
}

// contractTarget is where the driver's attach points on the device: the
// simulated fleet's inputs for the driver (the ports the profiles declare) with
// the spec's defaults beneath them, and the address the kernel bound the
// declared port to.
func contractTarget(sp *driver.Spec, drv, addr string, dev *sim.Component) (string, map[string]string, error) {
	inputs := map[string]string{}
	for _, in := range sp.Inputs {
		if in.Default != "" {
			inputs[in.Name] = in.Default
		}
	}
	for k, v := range simfleet.Attach[drv](addr, func(p int) int { return p }) {
		inputs[k] = v
	}
	declared, err := strconv.Atoi(inputs["port"])
	if err != nil {
		return "", nil, fmt.Errorf("the attach names no port (%q) and the spec has no default", inputs["port"])
	}
	var seen []string
	for _, f := range dev.Faces() {
		if f.Declared == declared {
			return net.JoinHostPort(addr, strconv.Itoa(int(f.Addr.Port()))), inputs, nil
		}
		seen = append(seen, fmt.Sprintf("%s:%d", f.Protocol, f.Declared))
	}
	return "", nil, fmt.Errorf("the driver reads port %d, which the device serves no face on (it serves %s)", declared, strings.Join(seen, ", "))
}

// contractTask is the task a poll rides: the transport, the target, the
// unsealed secrets the attach's inputs name, the driver's session block, and
// for https the trust the endpoint's tls-mode input chooses.
func contractTask(sp *driver.Spec, inputs map[string]string, secrets map[string]map[string]string, target string) (collection.DriverPollTask, error) {
	task := collection.DriverPollTask{Transport: sp.Transport, Target: target, Timeout: 10 * time.Second, Auth: sp.Session}
	for _, in := range sp.Inputs {
		if in.Kind != "secret" {
			continue
		}
		ref, ok := inputs[in.Name]
		if !ok {
			if in.Required {
				return task, fmt.Errorf("the attach supplies no secret for required input %q", in.Name)
			}
			continue
		}
		fields, ok := secrets[ref]
		if !ok {
			return task, fmt.Errorf("input %q references secret %q, which the simulated fleet's secrets do not hold", in.Name, ref)
		}
		if task.Secrets == nil {
			task.Secrets = map[string]map[string]string{}
		}
		task.Secrets[in.Name] = fields
	}
	if driver.IsHTTP(sp.Transport) {
		task.HTTPState = collection.NewHTTPAuthState()
		if sp.Transport == "https" {
			mode, err := driver.ParseTLSMode(inputs[driver.TLSModeInput])
			if err != nil {
				return task, err
			}
			host, _, _ := net.SplitHostPort(target)
			task.TLS = &collection.TLSTrust{Mode: mode, ServerName: host}
			if mode == driver.TLSModePin {
				task.TLS.Pin = collection.NewHostKeyPin("")
			}
		}
	}
	return task, nil
}

// contractReadsColumn reports whether a baked emit reads a column of the walk
// (one value per row) rather than the get beside it.
func contractReadsColumn(w driver.Walk, em driver.BakedEmit) bool {
	return em.Extract.OID != "" && slices.Contains(w.ColumnOIDs(), strings.TrimPrefix(em.Extract.OID, "."))
}

// contractServedRows is every row the agent serves under the walk's columns,
// walked here by GETBULK apart from the collector, sorted as text: each row's
// index, or, where the poll names its rows by a column (instance: { oid }),
// the name that column holds at the row (#2892), its index when it holds none.
func contractServedRows(t *testing.T, target, community string, w driver.Walk, named *driver.Extract) []string {
	t.Helper()
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(port)
	g := &gosnmp.GoSNMP{Target: host, Port: uint16(n), Community: community, Version: gosnmp.Version2c, Timeout: 5 * time.Second, Retries: 1, MaxRepetitions: 25}
	if err := g.Connect(); err != nil {
		t.Fatalf("snmp connect %s: %v", target, err)
	}
	defer g.Conn.Close()
	nameCol := ""
	if named != nil {
		nameCol = strings.TrimPrefix(named.OID, ".")
	}
	seen := map[string]bool{}
	names := map[string]string{}
	for _, col := range w.ColumnOIDs() {
		pdus, err := g.BulkWalkAll("." + col)
		if err != nil {
			t.Fatalf("walk %s on %s: %v", col, target, err)
		}
		for _, v := range pdus {
			if idx, ok := strings.CutPrefix(strings.TrimPrefix(v.Name, "."), col+"."); ok {
				seen[idx] = true
				if col == nameCol {
					names[idx] = strings.TrimSpace(contractText(v))
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for idx := range seen {
		if name := names[idx]; name != "" {
			out = append(out, name)
			continue
		}
		out = append(out, idx)
	}
	sort.Strings(out)
	return out
}

// contractText is a varbind's value as text: an octet string's bytes, else
// the value printed.
func contractText(v gosnmp.SnmpPDU) string {
	if b, ok := v.Value.([]byte); ok {
		return string(b)
	}
	return fmt.Sprint(v.Value)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestThePoESwitchCollectsEveryPortOfEveryModelAsAnInstance holds the PoE
// switch's port walk (#2892) to each model of its line: on the 8, the 24 and
// the 48, the ports poll lands link state, speed, PoE draw, errors and PoE setting at every
// port, each an instance named by its ifName (ge1 to geN), and its complete
// read names the same ports. The models come from the family's own table, so
// a model it gains is held here too.
func TestThePoESwitchCollectsEveryPortOfEveryModelAsAnInstance(t *testing.T) {
	const drv = "gantry-poe-snmp"
	sp, err := fleetDriverSpec(drv)
	if err != nil {
		t.Fatal(err)
	}
	var ports *driver.Poll
	for i := range sp.Polls {
		if sp.Polls[i].Name == "ports" {
			ports = &sp.Polls[i]
		}
	}
	if ports == nil {
		t.Fatalf("driver %s declares no ports poll", drv)
	}
	fn, err := contractBake(drv, *ports, contractLanes(t))
	if err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"link-state", "link-speed", "port-poe-power", "port-error-count", "poe-state", "port-index"}
	var gotKeys []string
	for _, em := range fn.Emits {
		gotKeys = append(gotKeys, em.Name)
	}
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("the ports poll emits %v, want %v", gotKeys, wantKeys)
	}
	secrets := map[string]map[string]string{}
	for _, s := range devseed.SimSecretSpecs() {
		secrets[s.Name] = s.Fields
	}
	cat := shipped.Catalog(t)
	engine := shipped.Engine(t)
	engine.SetPortMap(sim.EphemeralPorts)
	t.Cleanup(engine.StopAll)
	addrs := map[string]string{}
	var snaps []sim.ComponentSnapshot
	for _, r := range gantrypoe.Rows {
		res, ok := cat.ForProduct(r.Product)
		if !ok {
			t.Fatalf("no family serves %s", r.Product)
		}
		addrs[r.Product] = simtest.ClaimLoopback(t)
		snaps = append(snaps, sim.ComponentSnapshot{ComponentID: r.Product, Hostname: r.Product, LoopbackIP: addrs[r.Product],
			ProfileName: res.Definition.ID(), Product: r.Product, Version: 1})
	}
	if err := engine.Sync(snaps); err != nil {
		t.Fatal(err)
	}
	served := map[string]*sim.Component{}
	for _, d := range engine.Components() {
		served[d.ComponentID] = d
	}
	snmp := collection.NewSNMPGetter()
	runner := &collection.Runner{SNMP: snmp, SNMPWalk: snmp}
	for _, r := range gantrypoe.Rows {
		t.Run(r.Product, func(t *testing.T) {
			target, inputs, err := contractTarget(sp, drv, addrs[r.Product], served[r.Product])
			if err != nil {
				t.Fatal(err)
			}
			task, err := contractTask(sp, inputs, secrets, target)
			if err != nil {
				t.Fatal(err)
			}
			task.Fn = fn
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			samples, faults := runner.CollectDriverPoll(ctx, task)
			for _, e := range faults {
				t.Errorf("fault: %v", e)
			}
			var want []string
			for n := 1; n <= r.Ports; n++ {
				want = append(want, fmt.Sprintf("ge%d", n))
			}
			slices.Sort(want)
			at := map[string][]string{}
			var rows []string
			for _, s := range samples {
				if s.Lane == driver.LaneTable {
					rows = append(rows, s.Rows...)
					continue
				}
				at[fn.Emits[s.Emit].Name] = append(at[fn.Emits[s.Emit].Name], s.Instance)
			}
			slices.Sort(rows)
			if !slices.Equal(rows, want) {
				t.Errorf("the complete read names %v, want the %d ports %v", rows, r.Ports, want)
			}
			for _, k := range wantKeys {
				got := at[k]
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Errorf("%s lands at %v, want every port %v", k, got, want)
				}
			}
		})
	}
}

// The switch's tables name what is plugged into it (#2875): a rack of one
// simulated PoE switch, a video bar and a touch panel in one room, run
// through the shipped driver's ports, neighbors and forwarding polls over
// real SNMP, and the rows they land handed to discovery's matcher as the
// server's pass hands them. The bar is proposed on ge1 by its LLDP name,
// its chassis MAC and its learned address; the panel on ge4 by its LLDP
// name and address. Nothing else in the room is plugged in.
func TestThePoESwitchTablesProposeWhatIsPluggedIntoEachPort(t *testing.T) {
	const drv = "gantry-poe-snmp"
	sp, err := fleetDriverSpec(drv)
	if err != nil {
		t.Fatal(err)
	}
	secrets := map[string]map[string]string{}
	for _, s := range devseed.SimSecretSpecs() {
		secrets[s.Name] = s.Fields
	}
	cat := shipped.Catalog(t)
	engine := shipped.Engine(t)
	engine.SetPortMap(sim.EphemeralPorts)
	t.Cleanup(engine.StopAll)
	// The switch's first model, and the peers its wiring rule plugs into
	// ports 1 and 4 (gantrypoe.Peers), named by the family, never pinned here.
	rack := map[string]string{"sw-r": gantrypoe.Rows[0].Product, "bar-r": gantrypoe.Peers[0].Product, "tp-r": gantrypoe.Peers[3].Product}
	addrs := map[string]string{}
	var snaps []sim.ComponentSnapshot
	for _, host := range []string{"sw-r", "bar-r", "tp-r"} {
		res, ok := cat.ForProduct(rack[host])
		if !ok {
			t.Fatalf("no family serves %s", rack[host])
		}
		addrs[host] = simtest.ClaimLoopback(t)
		snaps = append(snaps, sim.ComponentSnapshot{ComponentID: host, Hostname: host, LoopbackIP: addrs[host],
			ProfileName: res.Definition.ID(), Product: rack[host], Version: 1, SiteCode: "HQ", Building: "1", Room: "100"})
	}
	if err := engine.Sync(snaps); err != nil {
		t.Fatal(err)
	}
	var sw *sim.Component
	for _, d := range engine.Components() {
		if d.ComponentID == "sw-r" {
			sw = d
		}
	}
	snmp := collection.NewSNMPGetter()
	runner := &collection.Runner{SNMP: snmp, SNMPWalk: snmp}
	// rows is each poll's landed values, by key then row.
	rows := func(poll string) map[string]map[string]string {
		t.Helper()
		i := slices.IndexFunc(sp.Polls, func(p driver.Poll) bool { return p.Name == poll })
		if i < 0 {
			t.Fatalf("driver %s declares no %s poll", drv, poll)
		}
		fn, err := contractBake(drv, sp.Polls[i], contractLanes(t))
		if err != nil {
			t.Fatal(err)
		}
		target, inputs, err := contractTarget(sp, drv, addrs["sw-r"], sw)
		if err != nil {
			t.Fatal(err)
		}
		task, err := contractTask(sp, inputs, secrets, target)
		if err != nil {
			t.Fatal(err)
		}
		task.Fn = fn
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		samples, faults := runner.CollectDriverPoll(ctx, task)
		for _, e := range faults {
			t.Errorf("%s fault: %v", poll, e)
		}
		out := map[string]map[string]string{}
		for _, s := range samples {
			if s.Lane == driver.LaneTable {
				continue
			}
			k := fn.Emits[s.Emit].Name
			if out[k] == nil {
				out[k] = map[string]string{}
			}
			v := s.Text
			if !s.IsText {
				v = strconv.FormatFloat(s.Value, 'f', -1, 64)
			}
			out[k][s.Instance] = v
		}
		return out
	}
	tables := discovery.SwitchTables{Switch: "sw-r"}
	ports := rows("ports")
	for name := range ports["port-index"] {
		tables.Ports = append(tables.Ports, name)
	}
	// The server reads a table's rows in their natural order (ge2 before
	// ge10); a map's order is random, so sort as it does.
	slices.SortFunc(tables.Ports, discovery.NaturalCompare)
	if len(tables.Ports) != 8 {
		t.Fatalf("the ports poll indexed %d ports, want 8: %v", len(tables.Ports), ports["port-index"])
	}
	// Each neighbor and each learned address is placed on its port the way
	// the server places it (#3808): the driver's own port_of key, matched to
	// the port whose port-index holds that value.
	portOf := func(poll, row string, values map[string]string) string {
		t.Helper()
		i := slices.IndexFunc(sp.Polls, func(p driver.Poll) bool { return p.Name == poll })
		if i < 0 || sp.Polls[i].PortOf == nil {
			t.Fatalf("driver %s's %s poll declares no port_of", drv, poll)
		}
		key, err := driver.CompilePortKey(sp.Polls[i].PortOf.Key)
		if err != nil {
			t.Fatal(err)
		}
		want, err := key.Of(row, values)
		if err != nil {
			t.Fatalf("%s row %s: %v", poll, row, err)
		}
		for name, idx := range ports[sp.Polls[i].PortOf.Lookup] {
			if idx == want {
				return name
			}
		}
		return ""
	}
	byRow := func(cols map[string]map[string]string, row string) map[string]string {
		out := map[string]string{}
		for k, vs := range cols {
			if v, ok := vs[row]; ok {
				out[k] = v
			}
		}
		return out
	}
	lldp := rows("neighbors")
	for row, name := range lldp["lldp-neighbor-name"] {
		tables.Neighbors = append(tables.Neighbors, discovery.LLDPRow{Row: row, Port: portOf("neighbors", row, byRow(lldp, row)), SystemName: name,
			ChassisID: lldp["lldp-neighbor-chassis-id"][row], PortID: lldp["lldp-neighbor-port-id"][row]})
	}
	fdb := rows("forwarding")
	for row := range fdb["fdb-port"] {
		tables.Forwarding = append(tables.Forwarding, discovery.FDBRow{Row: row, Port: portOf("forwarding", row, byRow(fdb, row))})
	}
	known := []discovery.Known{
		{ID: "bar-r", Name: "bar-r", MACs: []string{fleet.MAC("bar-r")}},
		{ID: "tp-r", Name: "tp-r"},
	}
	var got []string
	for _, p := range discovery.MatchSwitchPorts(tables, known) {
		var ev []string
		for _, e := range p.Evidence {
			ev = append(ev, e.Field)
		}
		got = append(got, p.Component+"@"+p.Port+"="+strings.Join(ev, "+"))
	}
	want := []string{
		"bar-r@ge1=lldpRemChassisId+lldpRemSysName+dot1qTpFdbAddress",
		"tp-r@ge4=lldpRemSysName",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("proposals = %v, want %v (tables %+v)", got, want, tables)
	}
}

// The shipped table reads name their rows (#2889, the architect's ruling of
// 2026-11-29 on #2910): the PDU's outlets poll says outlet and the PoE
// switch's ports poll says port, so the console's tables read "Outlet" and
// "Port" rather than the generic "Instance".
func TestTheShippedTableReadsNameTheirRows(t *testing.T) {
	for _, c := range []struct{ driver, poll, row string }{
		{"ferrite-pdu-snmp", "outlets", "outlet"},
		{"gantry-poe-snmp", "ports", "port"},
	} {
		sp, err := fleetDriverSpec(c.driver)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(sp.Polls, func(p driver.Poll) bool { return p.Name == c.poll })
		if i < 0 {
			t.Fatalf("driver %s declares no %s poll", c.driver, c.poll)
		}
		if got := sp.Polls[i].Row; got != c.row {
			t.Errorf("driver %s poll %s row = %q, want %q", c.driver, c.poll, got, c.row)
		}
	}
}

// fleetDriverSpec is a driver's spec, the shipped one of that name else the
// lab's (ADR-3250): the drivers a lab fleet runs.
func fleetDriverSpec(name string) (*driver.Spec, error) {
	if sp, err := seed.ShippedDriverSpec(name); err == nil {
		return sp, nil
	}
	return labcatalog.DriverSpec(name)
}

// fleetProducts is every product a lab fleet can name: the lab's, then the
// shipped ones.
func fleetProducts() []seed.ShippedProduct {
	var out []seed.ShippedProduct
	for _, p := range labcatalog.Products() {
		out = append(out, seed.ShippedProduct{Name: p.Name, ComponentType: p.ComponentType, Driver: p.Driver})
	}
	return append(out, seed.ShippedProducts()...)
}
