// Package borealbeam is the Boreal Beam laser installation projector (#2832),
// a Go component family of one model. A projector is not a display: its light
// source wears out by the hour, and it carries a shutter that blanks the image
// without powering down; those are what an operator watches it for. Control is
// the Boreal web admin behind HTTP Digest (power, the shutter, the input) and
// monitoring is SNMP on the Boreal enterprise arc; the projector follows its
// room's meetings like the Edge display, and its light source ages only while
// it is on.
//
// The family replaced the boreal-beam-340 YAML profile; its wire matched the profile's before the
// profile was deleted (#2826); the driver contract test now holds it.
package borealbeam

import (
	"fmt"
	"math"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/component/internal/bind"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
	"github.com/hyperscaleav/omniglass/sim/surface/snmp"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Name is the family's id, the profile name its components carry.
const Name = "boreal-beam"

// Row is one model of the projector line.
type Row struct {
	// Product is the catalog product the row simulates, Model how it names
	// itself.
	Product, Model string
	// Firmware is the version it ships with.
	Firmware string
	// LightSourceHours are the hours on its laser source when it starts: a
	// source is rated for about 20,000, and this one is a few years into a
	// lecture hall's timetable.
	LightSourceHours float64
	// LightSourceRatedHours is the life the source is rated for: the hours at
	// which its brightness has fallen to half and it is due a replacement.
	LightSourceRatedHours int
	// FilterHours are the hours its air filter has run since its last clean,
	// and FilterIntervalHours the hours between cleans.
	FilterHours         float64
	FilterIntervalHours int
}

// Rows is the model table: the Beam line, one model.
var Rows = []Row{
	{Product: "boreal-beam-340", Model: "Beam 340", Firmware: "1.12.0", LightSourceHours: 12480.5, LightSourceRatedHours: 20000,
		FilterHours: 412.5, FilterIntervalHours: 2000},
}

// The state paths of the projector.
const (
	pathPower       = bind.PathPower
	pathUptime      = "status.device.uptime"
	pathBootEpoch   = "status.device.boot_epoch"
	pathHours       = "status.projector.light_source_hours"
	pathShutter     = "status.projector.shutter"
	pathInput       = "status.projector.input"
	pathTemperature = "status.projector.temperature"
	pathRated       = "configuration.projector.light_source_rated_hours"
	pathFilterHours = "status.projector.filter_hours"
	pathFilterEvery = "configuration.projector.filter_interval_hours"
	// pathSync is each input's source: present while something plugged into
	// it sends a picture, absent with nothing there (#3175).
	pathSync     = "status.projector.sync"
	pathModel    = "configuration.device.model"
	pathSerial   = "configuration.device.serial"
	pathFirmware = "configuration.firmware.version"
)

// The choices the projector offers: it has no off, only standby.
var (
	powers   = []string{"on", "standby"}
	shutters = []string{"open", "closed"}
	inputs   = []string{"hdmi1", "hdmi2"}
)

const enterprise = 55520

func stateFor(r Row) map[string]any {
	return map[string]any{
		"status": map[string]any{
			"device": map[string]any{"power": "on", "boot_epoch": 0},
			"projector": map[string]any{
				"light_source_hours": r.LightSourceHours, "shutter": "open", "input": "hdmi1", "temperature": 36,
				"filter_hours": r.FilterHours,
				// The room's own source is cabled to hdmi1 and always sends;
				// hdmi2 is the lectern's laptop input, empty until one is
				// plugged in.
				"sync": map[string]any{"hdmi1": "present", "hdmi2": "absent"},
			},
			"sim":     bind.RoomDefaults(),
			"network": map[string]any{"ipv4": map[string]any{"address": "", "mac": ""}},
		},
		"configuration": map[string]any{
			"device":    map[string]any{"serial": "", "model": r.Model, "manufacturer": "Boreal"},
			"firmware":  map[string]any{"version": r.Firmware},
			"projector": map[string]any{"light_source_rated_hours": r.LightSourceRatedHours, "filter_interval_hours": r.FilterIntervalHours},
			"network":   map[string]any{"hostname": ""},
		},
	}
}

// Spec is the family.
func Spec() spec.Spec {
	return spec.Spec{
		Name: Name,
		Identity: spec.Identity{
			Manufacturer: "Boreal", Model: "Beam", ComponentType: "projector",
			Summary: "Boreal Beam laser installation projector",
		},
		Models: spec.Table(Rows, func(r Row) spec.Model {
			return spec.Model{Product: r.Product, Model: r.Model, Summary: fmt.Sprintf("Boreal %s laser installation projector", r.Model)}
		}),
		Interfaces: []wire.Interface{
			{
				Name: "web-admin", Protocol: "http", Port: 80, Doc: wire.Doc{Summary: "Web-based management"},
				Auth: wire.Auth{
					Type: "digest", DefaultUser: "admin", DefaultPassword: "boreal", Realm: "Boreal Beam Admin",
					Algorithm: "MD5", Enforce: true, ExpirePath: "/api/admin/sessions/expire",
				},
			},
			{
				Name: "snmp", Protocol: "snmp", Port: 161, Doc: wire.Doc{Summary: "SNMP monitoring"},
				Auth: wire.Auth{Community: "public", RefusedCommunity: "revoked"},
			},
			{Name: "icmp", Protocol: "icmp", Doc: wire.Doc{Summary: "ICMP ping reachability"}},
		},
		State:   stateFor(Rows[0]),
		HTTP:    routes(),
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Ticks: []spec.Tick{
			bind.PowerFollowsRoom(pathInput),
			// The light source ages only while it is lit: a minute on adds a
			// minute's hours, standby adds none.
			bind.Wear("light_source_aging", bind.Seconds(60), pathHours, behave.DefaultLightSource),
			// The filter clogs by the same lit hours.
			bind.Wear("filter_aging", bind.Seconds(60), pathFilterHours, behave.DefaultLightSource),
			bind.Drift("temperature_drift", bind.Seconds(60), pathTemperature, behave.Band{Lo: 30, Hi: 48, Step: 1}, behave.SigFigs(3)),
		},
		Surface: surfaceOf,
		Faults:  faults(Rows[0]),
	}
}

// faults are what goes wrong inside a projector that an AV team chases
// (#3175): its lamp near the end of its rated life, its filter past the clean
// interval, and no signal on an input because a cable came out. Each holds the
// state a real one would show, and the projector's own faces report it.
func faults(r Row) []spec.Fault {
	return []spec.Fault{
		{
			Name: "lamp-near-end", Summary: "The light source has run 97% of its rated life, so its picture is dim and it is due a replacement",
			Pins: []spec.FaultPin{{Path: pathHours, Value: fmt.Sprint(r.LightSourceRatedHours * 97 / 100)}},
		},
		{
			Name: "filter-due", Summary: "The air filter has run past its clean interval, so the projector runs hot until it is cleaned",
			Pins: []spec.FaultPin{{Path: pathFilterHours, Value: fmt.Sprint(r.FilterIntervalHours + 140)}},
		},
		{
			Name: "no-sync", Summary: "No picture on an input (the selected one unless named): the cable came out or the source sends nothing",
			Input: pathInput, Inputs: inputs,
			Pins: []spec.FaultPin{{Path: pathSync + ".{input}", Value: "absent"}},
		},
		{
			// The projector stays on the input named and ignores set-input (#3208): the pin holds the path set-input writes.
			Name: "input-ignored", Summary: "The projector ignores set-input and stays on the input named, whatever the room asks it to show",
			Input: pathInput, Inputs: inputs,
			Pins: []spec.FaultPin{{Path: pathInput, Value: "{input}"}},
		},
	}
}

// lifeLeft is the share of its rated life the light source has left, in whole
// percent, none below zero.
func lifeLeft(hours float64, rated int) int {
	if rated <= 0 {
		return 0
	}
	return max(0, int(math.Round(100*(1-hours/float64(rated)))))
}

// filterState is whether the filter is due a clean: due once its hours reach
// the interval.
func filterState(hours float64, interval int) string {
	if interval > 0 && hours >= float64(interval) {
		return "due"
	}
	return "clean"
}

// signal is the sync on the selected input: present while its source sends a
// picture, absent with nothing there.
func signal(d spec.Component) string {
	if spec.String(d, pathSync+"."+spec.String(d, pathInput)) == "present" {
		return "present"
	}
	return "absent"
}

// statusDoc is GET /api/status: identity, power, and the projector's own
// readings.
type statusDoc struct {
	Component struct {
		Model    string `json:"model"`
		Serial   string `json:"serial"`
		Firmware string `json:"firmware"`
		Uptime   int64  `json:"uptime"`
		Power    string `json:"power"`
	} `json:"device"`
	Projector struct {
		LightSourceHours float64 `json:"light_source_hours"`
		Shutter          string  `json:"shutter"`
		Input            string  `json:"input"`
		Temperature      float64 `json:"temperature"`
	} `json:"projector"`
}

func statusRoute(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
	var doc statusDoc
	doc.Component.Model, doc.Component.Serial, doc.Component.Firmware = spec.String(d, pathModel), spec.String(d, pathSerial), spec.String(d, pathFirmware)
	doc.Component.Uptime, doc.Component.Power = spec.Int64(d, pathUptime), spec.String(d, pathPower)
	doc.Projector.LightSourceHours, doc.Projector.Shutter = spec.Float(d, pathHours), spec.String(d, pathShutter)
	doc.Projector.Input, doc.Projector.Temperature = spec.String(d, pathInput), spec.Float(d, pathTemperature)
	return spec.HTTPResponse{ContentType: "application/json", Body: httpapi.Document(doc)}
}

type (
	powerAck struct {
		OK    bool   `json:"ok"`
		Power string `json:"power"`
	}
	shutterAck struct {
		OK      bool   `json:"ok"`
		Shutter string `json:"shutter"`
	}
	inputAck struct {
		OK    bool   `json:"ok"`
		Input string `json:"input"`
	}
	actionAck struct {
		OK     bool   `json:"ok"`
		Action string `json:"action"`
	}
)

func routes() []spec.HTTPRoute {
	return []spec.HTTPRoute{
		{Match: "GET /api/status", Summary: "Projector status (identity, power, light source, shutter, input)", Handle: statusRoute},
		httpapi.Control{
			Match: "POST /api/projector/power", Summary: "Set projector power (on, standby)", Example: "{\"power\": \"standby\"}\n",
			Fields: []httpapi.Field{{Path: pathPower, Name: "power", Kind: httpapi.Choice, Values: powers}},
			Ack:    func(d spec.Component) any { return powerAck{true, spec.String(d, pathPower)} },
		}.Route(),
		// The shutter blanks the image with the light source still lit: the
		// projector stays on and warm, so the picture is back at once.
		httpapi.Control{
			Match: "POST /api/projector/shutter", Summary: "Open or close the shutter (open, closed)", Example: "{\"shutter\": \"closed\"}\n",
			Fields: []httpapi.Field{{Path: pathShutter, Name: "shutter", Kind: httpapi.Choice, Values: shutters}},
			Ack:    func(d spec.Component) any { return shutterAck{true, spec.String(d, pathShutter)} },
		}.Route(),
		httpapi.Control{
			Match: "POST /api/projector/input", Summary: "Switch the projector input (hdmi1, hdmi2)", Example: "{\"input\": \"hdmi2\"}\n",
			Fields: []httpapi.Field{{Path: pathInput, Name: "input", Kind: httpapi.Choice, Values: inputs}},
			Ack:    func(d spec.Component) any { return inputAck{true, spec.String(d, pathInput)} },
		}.Route(),
		httpapi.Action{
			Match: "POST /api/admin/reboot", Summary: "Reboot projector (clears uptime, opens the shutter)", Example: "{}",
			Writes: func(d spec.Component) []surface.Change {
				return append([]surface.Change{{Path: pathBootEpoch, Value: d.Now().Unix()}}, httpapi.Reset(d, pathShutter)...)
			},
			Ack: actionAck{true, "reboot"},
		}.Route(),
	}
}

// surfaceOf is the SNMP agent: the MIB-II system group, then the Boreal arc.
// The power state (.1.1.1.0) and the serial (.5.2.0) sit where the Edge keeps
// them, firmware at .5.1.0 is the Beam's own (the Edge withholds it), and the
// projector's own branch is .6: light-source hours, shutter, input,
// temperature.
func surfaceOf(d spec.Component) spec.Surface {
	oids := snmp.System{
		Descr: func() string { return spec.String(d, pathModel) }, UptimeSeconds: func() int64 { return spec.Int64(d, pathUptime) },
		DescrPath: pathModel, UptimePath: pathUptime,
	}.OIDs()
	arc := func(suffix string) string { return fmt.Sprintf("1.3.6.1.4.1.%d.%s", enterprise, suffix) }
	text := func(suffix, path string) surface.OID {
		return surface.Text(arc(suffix), func() string { return spec.String(d, path) }).At(path)
	}
	oids = append(oids,
		text("1.1.1.0", pathPower),
		text("6.1.0", pathHours),
		text("6.2.0", pathShutter),
		text("6.3.0", pathInput),
		surface.Integer(arc("6.4.0"), func() int { return spec.Int(d, pathTemperature) }).At(pathTemperature),
		// The light source's rated life and the share of it left, the
		// filter's hours since its clean and whether one is due, and the sync
		// on the selected input (#3175).
		surface.Integer(arc("6.5.0"), func() int { return spec.Int(d, pathRated) }).At(pathRated),
		surface.Integer(arc("6.6.0"), func() int { return lifeLeft(spec.Float(d, pathHours), spec.Int(d, pathRated)) }).At(pathHours),
		text("6.7.0", pathFilterHours),
		surface.Text(arc("6.8.0"), func() string { return filterState(spec.Float(d, pathFilterHours), spec.Int(d, pathFilterEvery)) }).At(pathFilterHours),
		surface.Text(arc("6.9.0"), func() string { return signal(d) }).At(pathSync),
	)
	oids = append(oids, snmp.Identity{
		Enterprise: enterprise,
		Firmware:   func() string { return spec.String(d, pathFirmware) }, FirmwarePath: pathFirmware,
		Serial: func() string { return spec.String(d, pathSerial) }, SerialPath: pathSerial,
	}.OIDs()...)
	return spec.Surface{OIDs: oids}
}
