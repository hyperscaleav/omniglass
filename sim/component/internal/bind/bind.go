// Package bind joins the shared behavior primitives (sim/behave) to the state
// paths a family keeps them in (#2832): each function builds a spec.Tick that
// reads a component's typed state, calls one primitive and returns the paths it
// wants written. A primitive is pure and knows no path; a family's ticks are
// mostly one of these. Only a behavior no primitive owns is written inline in
// the family.
//
// The state a bound tick keeps follows one layout, the one the components have
// always kept, so a collector, a test or the console reads the same paths:
//
//	status.device.power            the component's power
//	status.sim.{busy,known,awake}  the room-following bookkeeping
//	status.sim.until               when the last call's cooldown ends (unix seconds)
//
// It sits under sim/component/internal, so only families import it and the
// registry scan skips it.
package bind

import (
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/nvp"
)

// The state paths of a room-following component.
const (
	PathPower = "status.device.power"
	PathBusy  = "status.sim.busy"
	PathKnown = "status.sim.known"
	PathAwake = "status.sim.awake"
	PathUntil = "status.sim.until"
)

// RoomDefaults is the bookkeeping state a room-following component starts with,
// to be merged into a family's status tree under "sim".
func RoomDefaults() map[string]any {
	return map[string]any{"busy": false, "known": false, "awake": false, "until": int64(0)}
}

// Seconds is an interval written as the profiles wrote it, in whole seconds.
func Seconds(n int) time.Duration { return time.Duration(n) * time.Second }

// PowerFollowsRoom is the tick of a display or projector that wakes for its
// room's meetings and sleeps after them (behave.PowerFollowsRoom and
// behave.InputFollowsMeeting): power and input follow the room, the input is
// the conferencing one on the wake edge only, and a room with no calendar
// leaves both as they were. input is the state path of the component's selected
// input.
func PowerFollowsRoom(input string) spec.Tick {
	return spec.Tick{
		Name: "room_meeting", Interval: Seconds(30), OnStart: true,
		Writes: []string{PathBusy, PathKnown, PathUntil, PathPower, input, PathAwake},
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			prev := behave.PowerState{Power: spec.String(d, PathPower), Busy: spec.Bool(d, PathBusy), Known: spec.Bool(d, PathKnown),
				Awake: spec.Bool(d, PathAwake), Until: spec.Int64(d, PathUntil)}
			next, woke := behave.PowerFollowsRoom(prev, c.Room, c.Now, behave.DefaultPower)
			return []surface.Change{
				{Path: PathBusy, Value: next.Busy},
				{Path: PathKnown, Value: next.Known},
				{Path: PathUntil, Value: next.Until},
				{Path: PathPower, Value: next.Power},
				{Path: input, Value: behave.InputFollowsMeeting(spec.String(d, input), woke, behave.DefaultPower)},
				{Path: PathAwake, Value: next.Awake},
			}
		},
	}
}

// Drift is the tick of a reading that wanders inside a band (behave.Drift):
// the value at path, a step at a time, drawn from the component's own source.
func Drift(name string, every time.Duration, path string, band behave.Band, round func(float64) float64) spec.Tick {
	return spec.Tick{
		Name: name, Interval: every, Writes: []string{path},
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			return []surface.Change{{Path: path, Value: behave.Drift(spec.Float(d, path), band, c.Rand, round)}}
		},
	}
}

// Wear is the tick of a part that ages only while the component is on
// (behave.Wear): the hours at path grow by the params' share each tick the
// power reads on, and hold in standby.
func Wear(name string, every time.Duration, path string, p behave.WearParams) spec.Tick {
	return spec.Tick{
		Name: name, Interval: every, Writes: []string{path},
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			lit := spec.String(d, PathPower) == behave.DefaultPower.On
			return []surface.Change{{Path: path, Value: behave.Wear(spec.Float(d, path), lit, p)}}
		},
	}
}

// DriftWhole is Drift for a reading kept in whole numbers (millivolts,
// milliamps): the value at path, a step at a time, written as the integer it
// is rounded to.
func DriftWhole(name string, every time.Duration, path string, band behave.Band) spec.Tick {
	return spec.Tick{
		Name: name, Interval: every, Writes: []string{path},
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			return []surface.Change{{Path: path, Value: int64(behave.Drift(spec.Float(d, path), band, c.Rand, behave.Places(0)))}}
		},
	}
}

// CycleNext is what a request to switch something on, off or cycle writes
// now: the state to hold at once and the unix second the cycle ends at (zero
// for none). A request for on or off holds that state and ends any cycle
// under way. The cycle word (a PDU's "reboot", a switch's "cycle") cuts the
// thing now and marks when it comes back, delay ahead.
func CycleNext(state, cycleWord string, now time.Time, delay time.Duration) (next string, until int64) {
	if state == cycleWord {
		return "off", now.Add(delay).Unix()
	}
	return state, 0
}

// CycleBack is the tick that brings back what a cycle cut once its mark has
// passed (CycleNext), each second, so a poll sees the thing off for about the
// delay and then on. count says how many things the component holds now and
// most how many its largest model holds (the paths the tick may write); state
// and until are the paths of thing i. extra says what else changes when thing
// i comes back, and extraWrites the paths it writes. A mark that has ended
// (0) is never acted on, so a thing switched off by hand after a cycle stays
// off.
func CycleBack(name string, most int, count func(spec.Component) int, state, until func(i int) string,
	extraWrites []string, extra func(d spec.Component, c spec.TickContext, i int) []surface.Change) spec.Tick {
	writes := append([]string(nil), extraWrites...)
	for i := range most {
		writes = append(writes, state(i), until(i))
	}
	return spec.Tick{
		Name: name, Interval: Seconds(1), Writes: writes,
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			var out []surface.Change
			for i := range count(d) {
				if mark := spec.Int64(d, until(i)); mark > 0 && c.Now.Unix() >= mark {
					out = append(out, surface.Change{Path: state(i), Value: "on"}, surface.Change{Path: until(i), Value: int64(0)})
					if extra != nil {
						out = append(out, extra(d, c, i)...)
					}
				}
			}
			return out
		},
	}
}

// NVPRoom is the NVP room surface (sim/surface/nvp) over the component's own state:
// the input and the scene it reads are the paths the surface names, and the
// changes a command reports are applied by the engine, so the surface's own Set
// has nothing to write.
func NVPRoom(d spec.Component) nvp.Room {
	read := func(path string) func() string { return func() string { return spec.String(d, path) } }
	return nvp.Room{
		Inputs: nvp.DefaultInputs, Scenes: nvp.DefaultScenes,
		Input:  nvp.Field[string]{Get: read(nvp.PathInput), Set: func(string) {}},
		Scene:  nvp.Field[string]{Get: read(nvp.PathScene), Set: func(string) {}},
		Serial: read("configuration.device.serial"),
	}
}
