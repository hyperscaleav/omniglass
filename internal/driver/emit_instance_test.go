package driver_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// An emit's name[instance] suffix (#1252, ADR-2877 point 1): one grammar for
// every emit of every function family, parsed once at spec validation. The
// bracketed instance names which value of the key the emit is, the bare name
// is the catalog key it is held to.

// instanceSpec is a poll and a listener each emitting fan-speed against a
// catalog that holds fan-speed alone.
func instanceSpec(pollEmits, listenerEmits []string) *driver.Spec {
	emits := func(names []string) []driver.Emit {
		out := make([]driver.Emit, 0, len(names))
		for _, n := range names {
			out = append(out, driver.Emit{Name: n, Extract: driver.Extract{Regex: `^FAN (\d+)`}})
		}
		return out
	}
	return &driver.Spec{
		Version:   1,
		Transport: "tcp",
		Inputs:    []driver.Input{{Name: "host", Kind: "string", Required: true}},
		Polls: []driver.Poll{{
			Name: "status", Schedule: driver.Schedule{Every: "30s"},
			Request: driver.Request{Line: "GET FANS"}, Emits: emits(pollEmits),
		}},
		Listeners: []driver.Listener{{
			Name: "events", Match: driver.Match{Prefix: "EVT "}, Emits: emits(listenerEmits),
		}},
	}
}

func fanCatalog() fakeCatalog {
	c := catalog()
	c.lanes["fan-speed"] = "metric"
	return c
}

func TestAnEmitSuffixNamesItsInstance(t *testing.T) {
	s := instanceSpec([]string{"fan-speed[intake]", "fan-speed[exhaust]"}, []string{"fan-speed[intake]"})
	if err := s.Validate(fanCatalog()); err != nil {
		t.Fatalf("a suffixed emit against a catalog holding its bare name refused: %v", err)
	}
}

func TestAnEmitSuffixIsRefusedNamingItsPath(t *testing.T) {
	for _, name := range []string{"fan-speed[", "fan-speed[]", "[intake]", "fan[a][b]", "fan-speed]x[", "fan-speed]", "fan-speed[in]x", "fan-speed[snmp]", "fan-speed[in\x00take]", "fan-speed[ intake]"} {
		for _, family := range []string{"poll", "listener"} {
			t.Run(family+" "+name, func(t *testing.T) {
				p, l := []string{"fan-speed"}, []string{"fan-speed"}
				fn := `poll "status"`
				if family == "poll" {
					p = []string{"fan-speed", name}
				} else {
					l = []string{name}
					fn = `listener "events"`
				}
				err := instanceSpec(p, l).Validate(fanCatalog())
				if err == nil {
					t.Fatalf("emit %q validated; want a refusal", name)
				}
				if !strings.Contains(err.Error(), fn) || !strings.Contains(err.Error(), fmt.Sprintf("%q", name)) {
					t.Fatalf("refusal %q does not name the emit's path (%s, emit %q)", err, fn, name)
				}
				// The refusal is the grammar's, not the catalog's: it says
				// what an instance suffix must be.
				if !strings.Contains(err.Error(), "instance") {
					t.Fatalf("refusal %q is not the suffix grammar's", err)
				}
			})
		}
	}
}

func TestAnEmitSuffixIsHeldToItsBareName(t *testing.T) {
	err := instanceSpec([]string{"warp-factor[intake]"}, []string{"fan-speed"}).Validate(fanCatalog())
	if err == nil || !strings.Contains(err.Error(), `"warp-factor"`) {
		t.Fatalf("a suffixed emit whose bare name no catalog holds: %v, want a refusal naming warp-factor", err)
	}
}

func TestSplitEmitName(t *testing.T) {
	for _, tc := range []struct{ in, name, instance string }{
		{"fan-speed", "fan-speed", ""},
		{"fan-speed[intake]", "fan-speed", "intake"},
		{"port-poe-power[3]", "port-poe-power", "3"},
	} {
		name, inst, err := driver.SplitEmitName(tc.in)
		if err != nil || name != tc.name || inst != tc.instance {
			t.Errorf("SplitEmitName(%q) = %q, %q, %v; want %q, %q", tc.in, name, inst, err, tc.name, tc.instance)
		}
	}
}

func TestASuffixedEmitCarriesItsInstance(t *testing.T) {
	fn := &driver.BakedFunction{
		Driver: "fans", Function: "status",
		Emits: []driver.BakedEmit{
			{Name: "fan-speed", Instance: "intake", Lane: "metric", Extract: driver.Extract{Regex: `INTAKE (\d+)`}},
			{Name: "fan-speed", Instance: "exhaust", Lane: "metric", Extract: driver.Extract{Regex: `EXHAUST (\d+)`}},
			{Name: "temperature", Lane: "metric", Extract: driver.Extract{Regex: `TEMP (\d+)`}},
			{Name: "fan-speed", Instance: "spare", Lane: "metric", Extract: driver.Extract{Regex: `SPARE (\d+)`}},
		},
	}
	emitted, faults := fn.Interpret(driver.Payload{Text: "INTAKE 1200 EXHAUST 1400 TEMP 41"}, time.Now())
	got := map[string]float64{}
	for _, e := range emitted {
		got[e.Name+"/"+e.Instance] = e.Value
	}
	want := map[string]float64{"fan-speed/intake": 1200, "fan-speed/exhaust": 1400, "temperature/": 41}
	if len(got) != len(want) {
		t.Fatalf("emitted %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("emitted %v, want %v", got, want)
		}
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), `"fan-speed[spare]"`) {
		t.Fatalf("faults %v, want one naming the suffixed emit fan-speed[spare]", faults)
	}
}

// A function with an identity fans each record out to the owner its
// identity's binding names, at that owner's own value (ADR-1282), so an
// instance suffix on its emits is refused: an identified poll names its rows
// by its instance key (ADR-2877 point 11 as amended by ADR-2865), never by a
// static suffix.
func TestAnIdentifiedFunctionRefusesAnInstanceSuffix(t *testing.T) {
	s := identifiedHTTPSpec()
	s.Polls[len(s.Polls)-1].Emits[0].Name = "call-state[line-1]"
	err := s.Validate(identityCatalog())
	if err == nil || !strings.Contains(err.Error(), `"call-state[line-1]"`) || !strings.Contains(err.Error(), "record_key") {
		t.Fatalf("an identified poll emitting call-state[line-1] = %v, want a refusal naming the emit and the identity", err)
	}
}
