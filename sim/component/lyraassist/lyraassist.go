// Package lyraassist is the Lyra Assist T1 (#3176), a Go component family of
// one model: an assistive listening transmitter, the FM kind a large teaching
// space carries by its seat count. It takes the room's program audio (the
// instructor's microphones off the DSP) and transmits it on one channel of the
// 72-76 MHz band to the receivers listeners borrow at the door. What an
// operator watches it for is whether it is on, the channel it is on (the one
// the receivers are tuned to) and whether audio reaches it.
//
// Its one face is a small HTTP JSON API on 80 behind a basic login (lyra /
// lyra): its status, its transmitter, a control route each for power and
// channel, and a reboot. Lyra's microphones speak SNMP; this is a different
// API, which is why it is a family of its own.
//
// In a room with a lab calendar the input level rides the program audio while
// a class someone attends runs and rests at the noise floor otherwise, as a
// microphone's does (behave.MicLevel), and at the floor whatever the room does
// while the transmitter is in standby. An open transmitter in a room with no
// calendar walks the level on its own.
package lyraassist

import (
	"fmt"
	"strconv"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/component/internal/bind"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Name is the family's id, the profile name its components carry.
const Name = "lyra-assist"

// Row is one model of the transmitter line.
type Row struct {
	// Product is the catalog product the row simulates, Model how it names
	// itself.
	Product, Model string
	Firmware       string
	// Band is the band it transmits on; Channels how many it divides it into.
	Band     string
	Channels int
}

// Summary describes the product where the console lists it.
func (r Row) Summary() string {
	return fmt.Sprintf("Lyra %s assistive listening transmitter (FM, %s)", r.Model, r.Band)
}

// Rows is the model table: the Assist line, one model.
var Rows = []Row{
	{Product: "lyra-assist-t1", Model: "Assist T1", Firmware: "1.8.0", Band: "72-76 MHz", Channels: 17},
}

// The state paths of the transmitter.
const (
	pathUptime    = "status.device.uptime"
	pathBootEpoch = "status.device.boot_epoch"
	pathPower     = "status.device.power"
	pathChannel   = "status.transmitter.channel"
	pathLevel     = "status.transmitter.level"
	pathBand      = "configuration.transmitter.band"
	pathModel     = "configuration.device.model"
	pathMaker     = "configuration.device.manufacturer"
	pathSerial    = "configuration.device.serial"
	pathFirmware  = "configuration.firmware.version"
)

// program is how the input level moves: the instructor's voice off the DSP
// while a class runs, the noise floor otherwise.
var program = behave.MicParams{
	Speech: behave.Band{Lo: -30, Hi: -10, Step: 3}, Quiet: -45, Opening: -22,
	FloorBand: behave.Band{Lo: -72, Hi: -66, Step: 1.5}, Center: -69,
	Unplaced: behave.Band{Lo: -70, Hi: -12, Step: 4},
}

// channels are the channel numbers the band is divided into, as the control
// route takes them.
func channels(r Row) []string {
	out := make([]string, r.Channels)
	for i := range out {
		out[i] = strconv.Itoa(i + 1)
	}
	return out
}

func stateFor(r Row) map[string]any {
	return map[string]any{
		"status": map[string]any{
			"device":      map[string]any{"boot_epoch": 0, "power": "on"},
			"transmitter": map[string]any{"channel": "7", "level": -69.0},
			"network":     map[string]any{"ipv4": map[string]any{"address": "", "mac": ""}},
		},
		"configuration": map[string]any{
			"device":      map[string]any{"serial": "", "model": r.Model, "manufacturer": "Lyra"},
			"firmware":    map[string]any{"version": r.Firmware},
			"transmitter": map[string]any{"band": r.Band},
			"network":     map[string]any{"hostname": ""},
		},
	}
}

// Spec is the family.
func Spec() spec.Spec {
	return spec.Spec{
		Name: Name,
		Identity: spec.Identity{
			Manufacturer: "Lyra", Model: "Assist", ComponentType: "assistive-listening-transmitter",
			Summary: "Lyra Assist assistive listening transmitter",
		},
		Models: spec.Table(Rows, func(r Row) spec.Model {
			return spec.Model{
				Product: r.Product, Model: r.Model, Summary: r.Summary(),
				State: map[string]any{"configuration": map[string]any{
					"device": map[string]any{"model": r.Model}, "firmware": map[string]any{"version": r.Firmware},
					"transmitter": map[string]any{"band": r.Band},
				}},
			}
		}),
		Interfaces: []wire.Interface{
			{
				Name: "http-api", Protocol: "http", Port: 80, Doc: wire.Doc{Summary: "Lyra Assist JSON control API"},
				Auth: wire.Auth{Type: "basic", DefaultUser: "lyra", DefaultPassword: "lyra", Realm: "Lyra Assist T1", Enforce: true},
			},
			{Name: "icmp", Protocol: "icmp", Doc: wire.Doc{Summary: "ICMP ping reachability"}},
		},
		State:   stateFor(Rows[0]),
		HTTP:    routes(Rows[0]),
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Ticks:   []spec.Tick{programLevel()},
	}
}

// programLevel is the input level following the room's class
// (behave.MicLevel): the transmitter hears audio while someone attends and it
// is on, and its floor otherwise, and always its floor in standby.
func programLevel() spec.Tick {
	return spec.Tick{
		Name: "program_level", Interval: bind.Seconds(10), OnStart: true, Writes: []string{pathLevel},
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			room := c.Room
			if spec.String(d, pathPower) != "on" {
				// In standby it hears nothing, calendar or not: read as a
				// room nobody is in, which rests the level at its floor.
				room = calendar.RoomState{HasCalendar: true}
			}
			prev := behave.MicState{Active: room.Attendees > 0, LevelDB: spec.Float(d, pathLevel)}
			return []surface.Change{{Path: pathLevel, Value: behave.MicLevel(prev, room, program, c.Rand)}}
		},
	}
}

type statusDoc struct {
	Model        string `json:"model"`
	Manufacturer string `json:"manufacturer"`
	Serial       string `json:"serial"`
	Firmware     string `json:"firmware"`
	Uptime       int64  `json:"uptime"`
}

type transmitterDoc struct {
	Power   string  `json:"power"`
	Channel string  `json:"channel"`
	Band    string  `json:"band"`
	LevelDB float64 `json:"input_level_dbfs"`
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

func routes(r Row) []spec.HTTPRoute {
	okAck := func(spec.Component) any { return ack{true} }
	return []spec.HTTPRoute{
		{Match: "GET /api/status", Summary: "Transmitter identity, firmware and uptime", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			return document(statusDoc{spec.String(d, pathModel), spec.String(d, pathMaker), spec.String(d, pathSerial), spec.String(d, pathFirmware), spec.Int64(d, pathUptime)})
		}},
		{Match: "GET /api/transmitter", Summary: "Power, channel, band and the program audio's input level", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			return document(transmitterDoc{spec.String(d, pathPower), spec.String(d, pathChannel), spec.String(d, pathBand), spec.Float(d, pathLevel)})
		}},
		httpapi.Control{
			Match: "POST /api/transmitter/power", Summary: "Turn the transmitter on or put it in standby", Example: "{\"power\": \"standby\"}\n",
			Fields: []httpapi.Field{{Path: pathPower, Name: "power", Kind: httpapi.Choice, Values: []string{"on", "standby"}}},
			Ack:    okAck,
		}.Route(),
		httpapi.Control{
			Match: "POST /api/transmitter/channel", Summary: "Move the transmitter to another channel of its band", Example: "{\"channel\": \"3\"}\n",
			Fields: []httpapi.Field{{Path: pathChannel, Name: "channel", Kind: httpapi.Choice, Values: channels(r)}},
			Ack:    okAck,
		}.Route(),
		httpapi.Action{
			Match: "POST /api/admin/reboot", Summary: "Reboot transmitter (clears uptime, back to its own channel)", Example: "{}",
			Writes: func(d spec.Component) []surface.Change {
				return append([]surface.Change{{Path: pathBootEpoch, Value: d.Now().Unix()}}, httpapi.Reset(d, pathPower, pathChannel)...)
			},
			Ack: actionAck{true, "reboot"},
		}.Route(),
	}
}
