// Package kestrelfolio is the Kestrel Folio D4 document camera (#3176), a Go
// component family of one model: the camera at a teaching space's lectern that
// looks down at what the instructor lays on its stage, under its own lamp, and
// passes a laptop's HDMI through when the instructor switches to it. What an
// operator watches it for is whether it is on, whether its lamp is lit, what
// it shows (its own lens or the HDMI input), its magnification, and whether
// someone left it frozen on the last page.
//
// Its one face is a small HTTP JSON API on 80 behind the basic login Kestrel's
// cameras share (admin / kestrel): a system route, a camera route, a control
// route each for power, lamp, freeze, input and magnification, and a reboot.
// No SNMP, no command line.
//
// In a room with a lab calendar it wakes for the room's classes the way a
// display does (behave.PowerFollowsRoom): on with its lamp lit and its own
// lens selected as a class starts, and to standby with its lamp out once the
// class's cooldown has run. A room with no calendar leaves it as it was.
package kestrelfolio

import (
	"fmt"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/component/internal/bind"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Name is the family's id, the profile name its components carry.
const Name = "kestrel-folio"

// Row is one model of the document camera line.
type Row struct {
	// Product is the catalog product the row simulates, Model how it names
	// itself.
	Product, Model string
	Firmware       string
	// Resolution is what it sends on its HDMI output.
	Resolution string
}

// Summary describes the product where the console lists it.
func (r Row) Summary() string { return fmt.Sprintf("Kestrel %s document camera", r.Model) }

// Rows is the model table: the Folio line, one model.
var Rows = []Row{
	{Product: "kestrel-folio-d4", Model: "Folio D4", Firmware: "2.1.0", Resolution: "1920x1080"},
}

// The state paths of the camera.
const (
	pathUptime     = "status.device.uptime"
	pathBootEpoch  = "status.device.boot_epoch"
	pathPower      = bind.PathPower
	pathLamp       = "status.camera.lamp"
	pathInput      = "status.camera.input"
	pathFreeze     = "status.camera.freeze"
	pathMag        = "status.camera.magnification"
	pathResolution = "status.output.resolution"
	pathModel      = "configuration.device.model"
	pathMaker      = "configuration.device.manufacturer"
	pathSerial     = "configuration.device.serial"
	pathFirmware   = "configuration.firmware.version"
)

// What the camera shows: its own lens, or the laptop on its HDMI input.
const (
	lens = "camera"
	hdmi = "hdmi1"
)

// power is what the camera reports as on and asleep, and the input a class's
// wake selects: its own lens.
var power = behave.PowerParams{On: "on", Standby: "standby", Conferencing: lens}

func stateFor(r Row) map[string]any {
	return map[string]any{
		"status": map[string]any{
			"device": map[string]any{"boot_epoch": 0, "power": "on"},
			"camera": map[string]any{"lamp": "on", "input": lens, "freeze": "live", "magnification": 1.0},
			"output": map[string]any{"resolution": r.Resolution},
			"sim":    bind.RoomDefaults(),
		},
		"configuration": map[string]any{
			"device":   map[string]any{"serial": "", "model": r.Model, "manufacturer": "Kestrel"},
			"firmware": map[string]any{"version": r.Firmware},
			"network":  map[string]any{"hostname": ""},
		},
	}
}

// Spec is the family.
func Spec() spec.Spec {
	return spec.Spec{
		Name: Name,
		Identity: spec.Identity{
			Manufacturer: "Kestrel", Model: "Folio", ComponentType: "document-camera",
			Summary: "Kestrel Folio document camera",
		},
		Models: spec.Table(Rows, func(r Row) spec.Model {
			return spec.Model{
				Product: r.Product, Model: r.Model, Summary: r.Summary(),
				State: map[string]any{
					"status":        map[string]any{"output": map[string]any{"resolution": r.Resolution}},
					"configuration": map[string]any{"device": map[string]any{"model": r.Model}, "firmware": map[string]any{"version": r.Firmware}},
				},
			}
		}),
		Interfaces: []wire.Interface{
			{
				Name: "http-api", Protocol: "http", Port: 80, Doc: wire.Doc{Summary: "Kestrel Folio JSON API"},
				Auth: wire.Auth{Type: "basic", DefaultUser: "admin", DefaultPassword: "kestrel", Realm: "Kestrel Folio D4", Enforce: true},
			},
			{Name: "icmp", Protocol: "icmp", Doc: wire.Doc{Summary: "ICMP ping reachability"}},
		},
		State:   stateFor(Rows[0]),
		HTTP:    routes(),
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Ticks:   []spec.Tick{roomClass()},
		// The fault an AV team chases inside a document camera (#3220): its
		// stage lamp burnt out, so the page under it is dark. The camera
		// reports the lamp failed, which a shipped rule raises wherever the
		// camera sits: a dead lamp is the camera's own truth.
		Faults: []spec.Fault{{
			Name: "lamp-out", Summary: "The stage lamp has burnt out, so the page under the camera shows dark until the lamp is replaced",
			Pins: []spec.FaultPin{{Path: pathLamp, Value: "failed"}},
		}},
	}
}

// roomClass is the camera waking for its room's classes (behave.PowerFollowsRoom):
// on the wake edge it powers on, lights its lamp and shows its own lens; when
// the class's cooldown has run it goes to standby and its lamp goes out. An
// operator's change in the middle of a class holds until the next edge, and a
// room with no calendar leaves it alone.
func roomClass() spec.Tick {
	return spec.Tick{
		Name: "room_class", Interval: bind.Seconds(30), OnStart: true,
		Writes: []string{bind.PathBusy, bind.PathKnown, bind.PathUntil, pathPower, pathInput, bind.PathAwake, pathLamp},
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			prev := behave.PowerState{Power: spec.String(d, pathPower), Busy: spec.Bool(d, bind.PathBusy), Known: spec.Bool(d, bind.PathKnown),
				Awake: spec.Bool(d, bind.PathAwake), Until: spec.Int64(d, bind.PathUntil)}
			next, woke := behave.PowerFollowsRoom(prev, c.Room, c.Now, power)
			out := []surface.Change{
				{Path: bind.PathBusy, Value: next.Busy},
				{Path: bind.PathKnown, Value: next.Known},
				{Path: bind.PathUntil, Value: next.Until},
				{Path: pathPower, Value: next.Power},
				{Path: pathInput, Value: behave.InputFollowsMeeting(spec.String(d, pathInput), woke, power)},
				{Path: bind.PathAwake, Value: next.Awake},
			}
			switch {
			case woke:
				out = append(out, surface.Change{Path: pathLamp, Value: "on"})
			case next.Power == power.Standby && prev.Power != power.Standby:
				out = append(out, surface.Change{Path: pathLamp, Value: "off"})
			}
			return out
		},
	}
}

// lampFor is the lamp a power state leaves: lit when on, out otherwise.
func lampFor(p any) string {
	if p == power.On {
		return "on"
	}
	return "off"
}

type systemDoc struct {
	Model        string `json:"model"`
	Manufacturer string `json:"manufacturer"`
	Serial       string `json:"serial"`
	Firmware     string `json:"firmware"`
	Uptime       int64  `json:"uptime"`
}

type cameraDoc struct {
	Power         string  `json:"power"`
	Lamp          string  `json:"lamp"`
	Input         string  `json:"input"`
	Freeze        string  `json:"freeze"`
	Magnification float64 `json:"magnification"`
	Resolution    string  `json:"resolution"`
}

type ack struct {
	OK bool `json:"ok"`
}

type actionAck struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
}

func document(v any) spec.HTTPResponse {
	return spec.HTTPResponse{ContentType: "application/json", Body: httpapi.Document(v)}
}

func okAck(spec.Component) any { return ack{true} }

func routes() []spec.HTTPRoute {
	return []spec.HTTPRoute{
		{Match: "GET /api/system", Summary: "System unit info (model, serial, firmware, uptime)", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			return document(systemDoc{spec.String(d, pathModel), spec.String(d, pathMaker), spec.String(d, pathSerial), spec.String(d, pathFirmware), spec.Int64(d, pathUptime)})
		}},
		{Match: "GET /api/camera", Summary: "Power, lamp, input, freeze, magnification and output resolution", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			return document(cameraDoc{
				spec.String(d, pathPower), spec.String(d, pathLamp), spec.String(d, pathInput), spec.String(d, pathFreeze),
				spec.Float(d, pathMag), spec.String(d, pathResolution),
			})
		}},
		httpapi.Control{
			Match: "POST /api/power", Summary: "Power the camera on or put it in standby", Example: "{\"power\": \"standby\"}\n",
			Fields: []httpapi.Field{{Path: pathPower, Name: "power", Kind: httpapi.Choice, Values: []string{power.On, power.Standby}}},
			// The lamp goes out in standby and lights again when it wakes, as
			// the room's wake and sleep do.
			Also: func(_ spec.Component, set map[string]any) []surface.Change {
				return []surface.Change{{Path: pathLamp, Value: lampFor(set[pathPower])}}
			},
			Ack: okAck,
		}.Route(),
		httpapi.Control{
			Match: "POST /api/camera/lamp", Summary: "Turn the stage lamp on or off", Example: "{\"lamp\": \"off\"}\n",
			Fields: []httpapi.Field{{Path: pathLamp, Name: "lamp", Kind: httpapi.Choice, Values: []string{"on", "off"}}},
			Ack:    okAck,
		}.Route(),
		httpapi.Control{
			Match: "POST /api/camera/freeze", Summary: "Freeze the picture on the last frame, or go live", Example: "{\"freeze\": \"frozen\"}\n",
			Fields: []httpapi.Field{{Path: pathFreeze, Name: "freeze", Kind: httpapi.Choice, Values: []string{"live", "frozen"}}},
			Ack:    okAck,
		}.Route(),
		httpapi.Control{
			Match: "POST /api/camera/input", Summary: "Show the camera's own lens or pass its HDMI input through", Example: "{\"input\": \"hdmi1\"}\n",
			Fields: []httpapi.Field{{Path: pathInput, Name: "input", Kind: httpapi.Choice, Values: []string{lens, hdmi}}},
			Ack:    okAck,
		}.Route(),
		httpapi.Control{
			Match: "POST /api/camera/magnification", Summary: "Set the lens magnification, as a multiple of its widest view", Example: "{\"magnification\": 2.5}\n",
			Fields: []httpapi.Field{{Path: pathMag, Name: "magnification", Kind: httpapi.Number}},
			Ack:    okAck,
		}.Route(),
		httpapi.Action{
			Match: "POST /api/admin/reboot", Summary: "Reboot camera (clears uptime, back to live on its own lens at its widest)", Example: "{}",
			Writes: func(d spec.Component) []surface.Change {
				return append([]surface.Change{{Path: pathBootEpoch, Value: d.Now().Unix()}},
					httpapi.Reset(d, pathFreeze, pathMag, pathInput)...)
			},
			Ack: actionAck{true, "reboot"},
		}.Route(),
	}
}
