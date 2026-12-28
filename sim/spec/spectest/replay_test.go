package spectest

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/snmp"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// lamp is a small component that shows everything Replay compares.
func lamp() spec.Spec {
	const level, busy = "status.lamp.level", "status.lamp.busy"
	return spec.Spec{
		Name: "replay-lamp", Identity: spec.Identity{ComponentType: "lamp", BootDelay: time.Second},
		Models:     []spec.Model{{Product: "replay-lamp-1", Model: "L1"}},
		Interfaces: []wire.Interface{{Name: "api", Protocol: "http", Port: 80}, {Name: "snmp", Protocol: "snmp", Port: 161}},
		State:      map[string]any{"status": map[string]any{"lamp": map[string]any{"level": 50, "busy": false}, "sim": map[string]any{"count": 0}}},
		HTTP: []spec.HTTPRoute{
			{Match: "GET /level", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
				return spec.JSON(map[string]any{"level": d.Read(level)})
			}},
			{Match: "POST /level", Handle: func(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
				v, ok := r.Body["level"].(float64)
				if !ok {
					return spec.Failure(400, "a level is a number")
				}
				_ = d.Write(level, v)
				return spec.JSON(true)
			}},
			{Match: "POST /reset", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
				_ = d.Write(busy, false)
				return spec.JSON(true)
			}},
		},
		Surface: func(d spec.Component) spec.Surface {
			return spec.Surface{OIDs: []surface.OID{surface.Text(snmp.OIDSysDescr, func() string { return spec.String(d, busy) }).At(busy)}}
		},
		Ticks: []spec.Tick{{
			Name: "follow", Interval: time.Hour, Writes: []string{level, busy, "status.sim.count"},
			Run: func(d spec.Component, c spec.TickContext) []surface.Change {
				return []surface.Change{{Path: busy, Value: c.Room.InUse}, {Path: "status.sim.count", Value: spec.Int(d, "status.sim.count") + 1},
					{Path: level, Value: behave.Drift(spec.Float(d, level), behave.Band{Lo: 0, Hi: 100, Step: 5}, c.Rand, behave.Places(1))}}
			},
			Emit: func(d spec.Component, _ spec.TickContext) []spec.Event {
				return []spec.Event{{Name: "log", Data: spec.String(d, level)}}
			},
		}},
		Managed: &spec.ManagedFace{Reboot: func(spec.Component) []surface.Change { return []surface.Change{{Path: level, Value: 50}} }},
	}
}

var lampBodies = []string{"", `{"level":7}`, `{"level":"x"}`}

func TestReplayFindsNothingBetweenASpecAndItself(t *testing.T) {
	r := Replay(lamp(), lamp(), "replay-lamp-1", lampBodies)
	if len(r.Differences) != 0 || len(r.Layouts) != 0 || len(r.Notes) != 0 {
		t.Fatalf("a spec beside itself: %+v", r)
	}
	if r.Ticks != 4*24 || r.Events != 4*24 || r.Checks < 200 {
		t.Errorf("the run was too small to prove anything: %d checks, %d ticks, %d events", r.Checks, r.Ticks, r.Events)
	}
}

// Replay is the proof a component moved unchanged, so each kind of mistake is
// planted here and has to show.
func TestReplayFindsEachKindOfMistake(t *testing.T) {
	for name, c := range map[string]struct {
		plant func(*spec.Spec)
		want  string
	}{
		"a reply's value": {func(s *spec.Spec) {
			s.HTTP[0].Handle = func(spec.Component, spec.HTTPRequest) spec.HTTPResponse {
				return spec.JSON(map[string]any{"level": 51})
			}
		}, "GET /level"},
		"a refusal's status": {func(s *spec.Spec) {
			was := s.HTTP[1].Handle
			s.HTTP[1].Handle = func(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
				res := was(d, r)
				if res.Status == 400 {
					res.Status = 422
				}
				return res
			}
		}, "status"},
		"a route's summary": {func(s *spec.Spec) { s.HTTP[0].Summary = "The level" }, "route GET /level"},
		"a fraction cut to a whole number": {func(s *spec.Spec) {
			s.HTTP[0].Handle = func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
				if v := spec.Float(d, "status.lamp.level"); v < 1000 {
					return spec.JSON(map[string]any{"level": d.Read("status.lamp.level")})
				}
				return spec.JSON(map[string]any{"level": spec.Int(d, "status.lamp.level")})
			}
		}, "with every value moved GET /level"},
		"a port": {func(s *spec.Spec) { s.Interfaces[0].Port = 81 }, "interface api"},
		"a starting value": {func(s *spec.Spec) {
			put := s.State["status"].(map[string]any)
			put["lamp"] = map[string]any{"level": 50, "busy": true}
		}, "the starting state"},
		"a tick's interval": {func(s *spec.Spec) { s.Ticks[0].Interval = 2 * time.Hour }, "tick follow"},
		"an event's text": {func(s *spec.Spec) {
			s.Ticks[0].Emit = func(spec.Component, spec.TickContext) []spec.Event { return []spec.Event{{Name: "log"}} }
		}, "event 0"},
		"an event never sent": {func(s *spec.Spec) { s.Ticks[0].Emit = nil }, "how many events"},
		"one more random draw": {func(s *spec.Spec) {
			was := s.Ticks[0].Run
			s.Ticks[0].Run = func(d spec.Component, c spec.TickContext) []surface.Change { c.Rand.Chance(0.5); return was(d, c) }
		}, "after follow"},
		"an OID": {func(s *spec.Spec) {
			s.Surface = func(spec.Component) spec.Surface {
				return spec.Surface{OIDs: []surface.OID{surface.Text(snmp.OIDSysDescr, func() string { return "x" }).At("status.lamp.busy")}}
			}
		}, "OID 1.3"},
		"a reset that misses a value": {func(s *spec.Spec) {
			s.HTTP[2].Handle = func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse { return spec.JSON(true) }
		}, "with every value moved POST /reset"},
		"a platform's reboot": {func(s *spec.Spec) {
			s.Managed = &spec.ManagedFace{Reboot: func(spec.Component) []surface.Change { return nil }}
		}, "after a platform reboots it"},
		"a boot delay": {func(s *spec.Spec) { s.Identity.BootDelay = 0 }, "the identity"},
	} {
		planted := lamp()
		c.plant(&planted)
		r := Replay(lamp(), planted, "replay-lamp-1", lampBodies)
		found := false
		for _, d := range r.Differences {
			found = found || strings.Contains(d.What, c.want)
		}
		if !found {
			t.Errorf("%s: nothing named %q in %d differences", name, c.want, len(r.Differences))
		}
	}
}

// Layout and a component's own notes are counted apart: neither is an answer
// that changed.
func TestReplayCountsLayoutAndNotesApart(t *testing.T) {
	planted := lamp()
	planted.HTTP[0].Handle = func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
		return spec.HTTPResponse{Body: `{ "level": ` + spec.String(d, "status.lamp.level") + ` }`}
	}
	was := planted.Ticks[0].Run
	planted.Ticks[0].Run = func(d spec.Component, c spec.TickContext) []surface.Change {
		return append(was(d, c), surface.Change{Path: "status.sim.count", Value: 0})
	}
	r := Replay(lamp(), planted, "replay-lamp-1", lampBodies)
	if len(r.Differences) != 0 || r.Layouts["GET /level"] != 97 || r.Notes["count"] == 0 {
		t.Errorf("differences %v, layouts %v, notes %v", r.Differences, r.Layouts, r.Notes)
	}
}
