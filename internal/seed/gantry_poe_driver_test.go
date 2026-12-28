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

// TestTheShippedGantryPoEAPIDriverSwitchesAPort (#4168): gantry-poe-api
// validates, and its set-port-poe binding renders POST /api/ports/poe with
// the command's port as the text the switch names it and its state as the
// param names it. Sent to the simulated switch's http-api face behind its
// login, off turns that port's power off and no other, on turns it back, and
// a cycle cuts it and marks when it returns. Its one poll reads the identity
// the document's agent block names.
func TestTheShippedGantryPoEAPIDriverSwitchesAPort(t *testing.T) {
	sp := shippedSpec(t, "gantry-poe-api")
	if err := sp.Validate(nil); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if sp.Transport != "http" || sp.Session == nil || sp.Session.Scheme != driver.SchemeBasic {
		t.Fatalf("transport %q session %+v, want http behind basic auth", sp.Transport, sp.Session)
	}
	var binding driver.CommandBinding
	for _, c := range sp.Commands {
		if c.CommandType == "set-port-poe" {
			binding = c
		}
	}
	if binding.CommandType == "" {
		t.Fatal("gantry-poe-api binds no set-port-poe")
	}
	render := func(state string) driver.Request {
		t.Helper()
		req, err := driver.RenderRequest(binding.Request, "", map[string]any{"port": "ge2", "state": state})
		if err != nil {
			t.Fatalf("render set-port-poe %s: %v", state, err)
		}
		if req.Method != http.MethodPost || req.Path != "/api/ports/poe" {
			t.Fatalf("set-port-poe %s renders %s %s, want POST /api/ports/poe", state, req.Method, req.Path)
		}
		return req
	}
	var body map[string]any
	if err := json.Unmarshal(render("off").Body, &body); err != nil {
		t.Fatalf("set-port-poe off body: %v", err)
	}
	if body["port"] != "ge2" || body["state"] != "off" || len(body) != 2 {
		t.Fatalf("set-port-poe off body = %v, want {\"port\": \"ge2\", \"state\": \"off\"}", body)
	}
	if _, err := driver.RenderRequest(binding.Request, "", nil); err == nil {
		t.Fatal("set-port-poe rendered with no params, want a refusal")
	}

	e := shipped.Engine(t)
	if err := e.LoadComponents([]sim.ComponentSnapshot{{ComponentID: "sw", Hostname: "sw", LoopbackIP: "127.0.0.1", ProfileName: "gantry-poe", Product: "gantry-poe-8", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	dev := e.Components()[0]
	send := func(req driver.Request) {
		t.Helper()
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(req.Method, req.Path, bytes.NewReader(req.Body))
		r.Header.Set("Content-Type", "application/json")
		r.SetBasicAuth("gantry", "gantry")
		dev.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", req.Method, req.Path, rec.Code, rec.Body)
		}
	}
	poe := func(i int) string { return fmt.Sprint(dev.ReadPath(fmt.Sprintf("status.ports.%d.poe", i))) }

	send(render("off"))
	if got := []string{poe(0), poe(1), poe(2)}; got[0] != "on" || got[1] != "off" || got[2] != "on" {
		t.Fatalf("ports ge1 to ge3 after set-port-poe off on ge2 = %v, want [on off on]", got)
	}
	send(render("on"))
	if got := poe(1); got != "on" {
		t.Fatalf("ge2 after set-port-poe on = %q, want on", got)
	}
	send(render("cycle"))
	if got := poe(1); got != "off" {
		t.Fatalf("ge2 the moment a cycle lands = %q, want off", got)
	}
	if got := fmt.Sprint(dev.ReadPath("status.ports.1.poe_back_at")); got == "0" {
		t.Fatal("a cycle left no mark of when ge2 comes back")
	}

	poll := sp.Polls[0]
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, poll.Request.Path, nil)
	r.SetBasicAuth("gantry", "gantry")
	dev.ServeHTTP(rec, r)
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
