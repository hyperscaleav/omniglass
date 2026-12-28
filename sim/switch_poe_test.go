package sim

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// poeCall sends the switch's control call over its real web face, behind its
// login, and returns the status and body.
func (r *cableRig) poeCall(t *testing.T, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, "http://"+faceAddr(t, r.sw, "http-api")+"/api/ports/poe", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth("gantry", "gantry")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/ports/poe: %v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// Turning one port's power off over the control face (#4168) darkens the
// camera on it, drops its link and reads 0 delivered, and leaves every other
// port alone; turning it on brings the camera back. The codec on ge3 powers
// itself, so turning its port's power off leaves it running.
func TestTurningAPortsPowerOffDarkensWhatItPowersAndOnBringsItBack(t *testing.T) {
	r := newCableRig(t, "gantry-poe-8")
	if code, body := r.poeCall(t, `{"port": "ge2", "state": "off"}`); code != http.StatusOK {
		t.Fatalf("turn ge2 off: %d %s", code, body)
	}
	dark := r.settle(t)
	if !dark["cam-1"].Unplugged {
		t.Fatal("the camera on ge2 is up with its port's power off")
	}
	for _, id := range []string{"bar-1", "codec-1", "sw-1"} {
		if dark[id].Unplugged {
			t.Errorf("%s went dark, and only ge2's power was turned off", id)
		}
	}
	if got := fmt.Sprint(r.sw.ReadPath("status.ports.1.poe_mw")); got != "0" {
		t.Errorf("ge2 delivers %s mW with its power off, want 0", got)
	}
	if got := r.link(1); got != "down" {
		t.Errorf("ge2's link = %v, want down", got)
	}

	if code, body := r.poeCall(t, `{"port": "ge3", "state": "off"}`); code != http.StatusOK {
		t.Fatalf("turn ge3 off: %d %s", code, body)
	}
	dark = r.settle(t)
	if dark["codec-1"].Unplugged || r.link(2) != "up" {
		t.Errorf("the codec on ge3 powers itself: dark %v, link %v, want it running with ge3's power off", dark["codec-1"].Unplugged, r.link(2))
	}

	for _, port := range []string{"ge2", "ge3"} {
		if code, body := r.poeCall(t, `{"port": "`+port+`", "state": "on"}`); code != http.StatusOK {
			t.Fatalf("turn %s on: %d %s", port, code, body)
		}
	}
	dark = r.settle(t)
	if dark["cam-1"].Unplugged || r.link(1) != "up" {
		t.Error("the camera and ge2 did not come back with the port's power turned on")
	}
	if got := fmt.Sprint(r.sw.ReadPath("status.ports.1.poe_mw")); got == "0" {
		t.Error("ge2 still delivers 0 after its power was turned on")
	}
}

// A wrong login and a port the switch does not have are refused, and neither
// moves a port.
func TestTheSwitchRefusesABadPortCall(t *testing.T) {
	r := newCableRig(t, "gantry-poe-8")
	if code, _ := r.poeCall(t, `{"port": "ge99", "state": "off"}`); code != http.StatusBadRequest {
		t.Errorf("a port the switch lacks = %d, want 400", code)
	}
	req, _ := http.NewRequest(http.MethodPost, "http://"+faceAddr(t, r.sw, "http-api")+"/api/ports/poe", strings.NewReader(`{"port": "ge2", "state": "off"}`))
	req.SetBasicAuth("gantry", "wrong")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a wrong login = %d, want 401", resp.StatusCode)
	}
	if got := r.sw.ReadPath("status.ports.1.poe"); got != "on" {
		t.Errorf("ge2 = %v after two refused calls, want it left on", got)
	}
}
