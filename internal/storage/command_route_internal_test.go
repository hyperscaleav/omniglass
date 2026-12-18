package storage

import (
	"encoding/json"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

const viaA, viaB = "5b0f3a3e-27d3-4a4e-9d54-0d0f7a5c1a01", "5b0f3a3e-27d3-4a4e-9d54-0d0f7a5c1a02"

// A managed command's value is confirmed at its own instance, by the
// component's own reading or its sender's, and never by another component's.
func TestConfirmingValueTakesOnlyTheComponentAndItsSender(t *testing.T) {
	t.Parallel()
	want := &CurrentValue{Value: json.RawMessage(`"on"`)}
	val := func(v, instance, observedBy string) CurrentValue {
		return CurrentValue{Value: json.RawMessage(`"` + v + `"`), Instance: instance, observedBy: observedBy}
	}
	for name, c := range map[string]struct {
		values []CurrentValue
		got    string
	}{
		"its own":            {[]CurrentValue{val("on", "", "")}, `"on"`},
		"its sender's":       {[]CurrentValue{val("off", "", ""), val("on", "", viaA)}, `"on"`},
		"another service's":  {[]CurrentValue{val("on", "", viaB), val("off", "", "")}, `"off"`},
		"another instance's": {[]CurrentValue{val("on", "main", "")}, ""},
		"none":               {nil, ""},
	} {
		got := confirmingValue(want, c.values, viaA, "")
		if (got == nil) != (c.got == "") || (got != nil && string(got.Value) != c.got) {
			t.Errorf("%s = %+v, want %s", name, got, c.got)
		}
	}
}

func TestRoutedSeriesReadsOnlyItsOwnForm(t *testing.T) {
	t.Parallel()
	for series, want := range map[string]struct {
		via, instance string
		ok            bool
	}{
		"~" + viaA + "/":     {viaA, "", true},
		"~" + viaA + "/in/1": {viaA, "in/1", true},
		"~/main":             {"", "main", true},
		"~left/1":            {"", "", false},
		"~left":              {"", "", false},
		"main":               {"", "", false},
		"@tcp":               {"", "", false},
	} {
		if via, instance, ok := routedSeries(series); via != want.via || instance != want.instance || ok != want.ok {
			t.Errorf("%q = %q %q %v", series, via, instance, ok)
		}
	}
}

// What the sender's command carries: the caller's params, the value under the
// name the sender reads it by, and the driver's arguments over both.
func TestManagedParams(t *testing.T) {
	t.Parallel()
	how := driver.ManagedCommand{Command: "set-device-volume", Args: map[string]json.RawMessage{"record": json.RawMessage(`"$instance"`), "mode": json.RawMessage(`"soft"`)}}
	for name, c := range map[string]struct{ params, asked, sent, value, want string }{
		"nothing asked":          {"", "", "", "", `{"mode":"soft","record":"D-1"}`},
		"the value renamed":      {`{"volume": 0.4}`, "volume", "level", `0.4`, `{"level":0.4,"mode":"soft","record":"D-1"}`},
		"a param passed on":      {`{"reason": "hung"}`, "", "", "", `{"mode":"soft","reason":"hung","record":"D-1"}`},
		"the driver's arg holds": {`{"record": "D-2"}`, "", "", "", `{"mode":"soft","record":"D-1"}`},
	} {
		got, err := managedParams(how, "D-1", json.RawMessage(c.params), c.asked, c.sent, json.RawMessage(c.value), nil)
		if err != nil || string(got) != c.want {
			t.Errorf("%s = %s, %v; want %s", name, got, err, c.want)
		}
	}
}

// The driver names the instance as text; a command that takes it as a whole
// number (an outlet) is sent it as one, and text stays text where the command
// takes text (a port).
func TestManagedParamsSendAnInstanceAsTheNumberTheCommandTakes(t *testing.T) {
	t.Parallel()
	args := func(name string) driver.ManagedCommand {
		return driver.ManagedCommand{Command: "set-x", Args: map[string]json.RawMessage{name: json.RawMessage(`"$instance"`), "state": json.RawMessage(`"reboot"`)}}
	}
	schema := json.RawMessage(`{"type":"object","properties":{"outlet":{"type":"integer"},"port":{"type":"string"}}}`)
	got, err := managedParams(args("outlet"), "3", nil, "", "", nil, schema)
	if err != nil || string(got) != `{"outlet":3,"state":"reboot"}` {
		t.Errorf("an outlet = %s, %v; want the number 3", got, err)
	}
	got, err = managedParams(args("port"), "ge2", nil, "", "", nil, schema)
	if err != nil || string(got) != `{"port":"ge2","state":"reboot"}` {
		t.Errorf("a port = %s, %v; want the text ge2", got, err)
	}
	got, err = managedParams(args("outlet"), "x", nil, "", "", nil, schema)
	if err != nil || string(got) != `{"outlet":"x","state":"reboot"}` {
		t.Errorf("an outlet that is not a number = %s, %v; want it left for the schema to refuse", got, err)
	}
}
