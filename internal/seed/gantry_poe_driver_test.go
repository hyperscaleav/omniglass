package seed

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// TestTheShippedGantryPoEAPIDriverCyclesAPort (#3634): gantry-poe-api
// validates, its set-poe binding renders POST /api/ports/poe with the port as
// the switch names it, and sent to the simulated switch's http face behind its
// login it cycles that port and no other. Its one poll carries the login to
// the outpost and reads the identity document.
func TestTheShippedGantryPoEAPIDriverCyclesAPort(t *testing.T) {
	sp := shippedSpec(t, "gantry-poe-api")
	if err := sp.Validate(nil); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if sp.Transport != "http" || sp.Session == nil || sp.Session.Scheme != driver.SchemeBasic {
		t.Fatalf("transport %q session %+v, want http behind basic auth", sp.Transport, sp.Session)
	}
	var binding *driver.CommandBinding
	for i := range sp.Commands {
		if sp.Commands[i].CommandType == "set-poe" {
			binding = &sp.Commands[i]
		}
	}
	if binding == nil {
		t.Fatal("gantry-poe-api binds no set-poe")
	}
	req, err := driver.RenderRequest(binding.Request, "", map[string]any{"port": "ge2", "state": "cycle"})
	if err != nil {
		t.Fatalf("render set-poe: %v", err)
	}
	if req.Method != http.MethodPost || req.Path != "/api/ports/poe" {
		t.Fatalf("set-poe renders %s %s, want POST /api/ports/poe", req.Method, req.Path)
	}
	var body map[string]any
	if err := json.Unmarshal(req.Body, &body); err != nil || body["port"] != "ge2" || body["state"] != "cycle" || len(body) != 2 {
		t.Fatalf("set-poe body = %s (%v), want {\"port\": \"ge2\", \"state\": \"cycle\"}", req.Body, err)
	}

	e := shipped.Engine(t)
	if err := e.LoadComponents([]sim.ComponentSnapshot{{ComponentID: "sw", Hostname: "sw", LoopbackIP: "127.0.0.1", ProfileName: "gantry-poe", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	dev := e.Components()[0]
	serve := func(method, path string, payload []byte) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, bytes.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r.SetBasicAuth("gantry", "gantry")
		dev.ServeHTTP(rec, r)
		return rec
	}
	if rec := serve(req.Method, req.Path, req.Body); rec.Code != http.StatusOK {
		t.Fatalf("%s %s = %d %s", req.Method, req.Path, rec.Code, rec.Body)
	}
	until := func(port int) int64 {
		v, _ := dev.ReadPath(fmt.Sprintf("status.ports.%d.poe_until", port-1)).(int64)
		if v == 0 {
			if f, ok := dev.ReadPath(fmt.Sprintf("status.ports.%d.poe_until", port-1)).(float64); ok {
				v = int64(f)
			}
		}
		return v
	}
	if until(2) == 0 || until(1) != 0 || until(3) != 0 {
		t.Fatalf("poe_until of ports 1 to 3 = %d, %d, %d after a cycle of ge2, want only port 2 cut", until(1), until(2), until(3))
	}

	poll := sp.Polls[0]
	rec := serve(http.MethodGet, poll.Request.Path, nil)
	got, faults := bake(poll.Name, poll.Records, poll.RecordKey, poll.Emits).Interpret(driver.HTTPPayload(rec.Body.Bytes(), &poll.Request), time.Now())
	if len(faults) > 0 {
		t.Fatalf("identity poll faulted: %v", faults)
	}
	read := map[string]string{}
	for _, smp := range got {
		read[smp.Name] = smp.Text
	}
	for key, path := range map[string]string{"model-number": "configuration.device.model", "serial-number": "configuration.device.serial", "firmware-version": "configuration.firmware.version"} {
		if want := fmt.Sprint(dev.ReadPath(path)); read[key] != want {
			t.Errorf("%s = %q, want %q", key, read[key], want)
		}
	}
}

// TestTheLabDriversSayHowTheyCycleWhatTheyFeed (#3634): the PDU's control
// driver power cycles through an outlet as set-outlet reboot, and the
// switch's through a port as set-poe cycle; the switch says a reboot drops
// the power of what its ports feed, and its ports poll reads the PoE state
// each port reports, as a table.
func TestTheLabDriversSayHowTheyCycleWhatTheyFeed(t *testing.T) {
	pdu := shippedSpec(t, "ferrite-pdu-api")
	how, binding := pdu.Routed("power", "", "power-cycle", "outlet-state")
	if how == nil || binding == nil || how.Command != "set-outlet" {
		t.Fatalf("the PDU's power-cycle = %+v by %+v, want set-outlet", how, binding)
	}
	if args := how.ArgsFor("3"); string(args["outlet"]) != `"3"` || string(args["state"]) != `"reboot"` {
		t.Errorf("power-cycle of outlet 3 sends %s", args)
	}
	if p := pdu.RoutedProvide("power", ""); p == nil || p.Instances != "outlets" || p.State == nil || p.State.Key != "outlet-state" || p.RebootDropsPower {
		t.Errorf("the PDU's power provides = %+v", p)
	}

	sw := shippedSpec(t, "gantry-poe-api")
	how, binding = sw.Routed("power", "", "poe-cycle", "poe-state")
	if how == nil || binding == nil || how.Command != "set-poe" {
		t.Fatalf("the switch's poe-cycle = %+v by %+v, want set-poe", how, binding)
	}
	if args := how.ArgsFor("ge2"); string(args["port"]) != `"ge2"` || string(args["state"]) != `"cycle"` {
		t.Errorf("poe-cycle of ge2 sends %s", args)
	}
	if p := sw.RoutedProvide("power", ""); p == nil || p.Instances != "ports" || p.State == nil || p.State.Key != "poe-state" || !p.RebootDropsPower {
		t.Errorf("the switch's power provides = %+v", p)
	}
	snmp := shippedSpec(t, "gantry-poe-snmp")
	emits := false
	for _, poll := range snmp.Polls {
		if poll.Name != "ports" {
			continue
		}
		for _, e := range poll.Emits {
			emits = emits || e.Name == "poe-state"
		}
	}
	if !emits {
		t.Error("the switch's ports poll does not read poe-state")
	}
}
