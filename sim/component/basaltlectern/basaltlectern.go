// Package basaltlectern is the Basalt Lectern L2 (#3176), a Go component family
// of one model: the computer built into a teaching space's lectern, the one the
// instructor signs in to and presents from. An operator watches it through the
// management agent it runs, the way a fleet of room PCs is watched: whether the
// agent is alive and beating, whether someone is signed in, how long the
// computer has been up, and whether its disk is filling.
//
// Its one face is the agent's local JSON API over http on 8085, behind the
// agent key in the X-Agent-Key header: the agent's own health and heartbeat,
// the system (identity, uptime, processor, memory and disk), the console
// session, a sign-out and a reboot.
//
// The heartbeat is read off the clock: the agent beats every interval since the
// computer booted, so its age is the time since boot modulo the interval, with
// no timer. In a room with a lab calendar the session follows the room's
// classes (behave.LoginFollowsRoom): the instructor is signed in while a class
// runs and signed out between them. A room with no calendar keeps its session.
package basaltlectern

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
const Name = "basalt-lectern"

// Row is one model of the lectern computer line.
type Row struct {
	// Product is the catalog product the row simulates, Model how it names
	// itself.
	Product, Model string
	// DiskGB is the size of its disk.
	DiskGB float64
}

// Summary describes the product where the console lists it.
func (r Row) Summary() string { return fmt.Sprintf("Basalt %s lectern computer", r.Model) }

// Rows is the model table: the Lectern line, one model.
var Rows = []Row{
	{Product: "basalt-lectern-l2", Model: "Lectern L2", DiskGB: 512},
}

// The agent: its version and how often it beats.
const (
	agentVersion      = "4.2.1"
	heartbeatInterval = 60
	// instructor is who the lectern's session is signed in as.
	instructor = "instructor"
)

// The state paths of the computer.
const (
	pathUptime    = "status.device.uptime"
	pathBootEpoch = "status.device.boot_epoch"
	pathAgent     = "status.agent.state"
	// pathMissed is the beats the agent has missed: none while it beats, more
	// once it hangs (#3220), each adding an interval to its heartbeat's age.
	pathMissed  = "status.agent.missed_beats"
	pathSession = "status.session.state"
	pathUser    = "status.session.user"
	pathCPU     = "status.system.cpu_percent"
	pathMemory  = "status.system.memory_percent"
	pathDisk    = "status.system.disk_percent"
	pathModel   = "configuration.device.model"
	pathMaker   = "configuration.device.manufacturer"
	pathSerial  = "configuration.device.serial"
	pathDiskGB  = "configuration.device.disk_gb"
	pathVersion = "configuration.agent.version"
	pathOS      = "configuration.os.version"
)

// The bands the load walks in.
var (
	cpuBand    = behave.Band{Lo: 4, Hi: 65, Step: 6}
	memoryBand = behave.Band{Lo: 35, Hi: 80, Step: 3}
	diskBand   = behave.Band{Lo: 40, Hi: 85, Step: 0.2}
)

func stateFor(r Row) map[string]any {
	return map[string]any{
		"status": map[string]any{
			"device":  map[string]any{"boot_epoch": 0},
			"agent":   map[string]any{"state": "ok", "missed_beats": 0},
			"session": map[string]any{"state": behave.DefaultLogin.LoggedOut, "user": ""},
			"system":  map[string]any{"cpu_percent": 12.0, "memory_percent": 48.0, "disk_percent": 55.0},
			"network": map[string]any{"ipv4": map[string]any{"address": "", "mac": ""}},
		},
		"configuration": map[string]any{
			"device":  map[string]any{"serial": "", "model": r.Model, "manufacturer": "Basalt", "disk_gb": r.DiskGB},
			"agent":   map[string]any{"version": agentVersion},
			"os":      map[string]any{"version": "Basalt OS 12.4"},
			"network": map[string]any{"hostname": ""},
		},
	}
}

// Spec is the family.
func Spec() spec.Spec {
	return spec.Spec{
		Name: Name,
		Identity: spec.Identity{
			Manufacturer: "Basalt", Model: "Lectern", ComponentType: "computer",
			Summary: "Basalt Lectern computer, watched through its management agent",
		},
		Models: spec.Table(Rows, func(r Row) spec.Model {
			return spec.Model{
				Product: r.Product, Model: r.Model, Summary: r.Summary(),
				State: map[string]any{"configuration": map[string]any{"device": map[string]any{"model": r.Model, "disk_gb": r.DiskGB}}},
			}
		}),
		Interfaces: []wire.Interface{
			{
				Name: "http-api", Protocol: "http", Port: 8085, Doc: wire.Doc{Summary: "Basalt management agent JSON API"},
				Auth: wire.Auth{Type: "header", Header: "X-Agent-Key", APIKey: "basalt-agent-key", Enforce: true},
			},
			{Name: "icmp", Protocol: "icmp", Doc: wire.Doc{Summary: "ICMP ping reachability"}},
		},
		State:   stateFor(Rows[0]),
		HTTP:    routes(),
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Ticks: []spec.Tick{
			roomSession(),
			bind.Drift("cpu_drift", bind.Seconds(30), pathCPU, cpuBand, behave.Places(1)),
			bind.Drift("memory_drift", bind.Seconds(60), pathMemory, memoryBand, behave.Places(1)),
			bind.Drift("disk_drift", bind.Seconds(300), pathDisk, diskBand, behave.Places(1)),
		},
		// The fault an AV team chases inside a lectern computer (#3220): its
		// management agent hung, still answering its API but no longer
		// beating, so whatever it reports of the computer is stale. A stale
		// agent is the computer's own truth, which a shipped rule raises.
		Faults: []spec.Fault{{
			Name: "agent-stale", Summary: "The management agent has stopped beating, so what it reports of the computer is half an hour stale",
			Pins: []spec.FaultPin{{Path: pathMissed, Value: fmt.Sprint(staleBeats)}},
		}},
	}
}

// staleBeats are the beats a hung agent has missed: half an hour of them.
const staleBeats = 30

// roomSession signs the instructor in while the room's class runs and out
// between classes (behave.LoginFollowsRoom). A room with no calendar keeps the
// session.
func roomSession() spec.Tick {
	return spec.Tick{
		Name: "room_session", Interval: bind.Seconds(30), OnStart: true, Writes: []string{pathSession, pathUser},
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			state := behave.LoginFollowsRoom(spec.String(d, pathSession), c.Room, behave.DefaultLogin)
			return []surface.Change{{Path: pathSession, Value: state}, {Path: pathUser, Value: userOf(state)}}
		},
	}
}

// userOf is who a session in that state is signed in as: nobody when signed
// out.
func userOf(state string) string {
	if state == behave.DefaultLogin.LoggedIn {
		return instructor
	}
	return ""
}

type heartbeatDoc struct {
	Interval int64 `json:"interval_seconds"`
	Age      int64 `json:"age_seconds"`
}

type agentDoc struct {
	Status    string       `json:"status"`
	Version   string       `json:"version"`
	Heartbeat heartbeatDoc `json:"heartbeat"`
}

type usageDoc struct {
	UsedPercent float64 `json:"used_percent"`
}

type diskDoc struct {
	TotalGB     float64 `json:"total_gb"`
	FreeGB      float64 `json:"free_gb"`
	UsedPercent float64 `json:"used_percent"`
}

type systemDoc struct {
	Model        string   `json:"model"`
	Manufacturer string   `json:"manufacturer"`
	Serial       string   `json:"serial"`
	OS           string   `json:"os"`
	Uptime       int64    `json:"uptime_seconds"`
	CPU          usageDoc `json:"cpu"`
	Memory       usageDoc `json:"memory"`
	Disk         diskDoc  `json:"disk"`
}

type sessionDoc struct {
	State string `json:"state"`
	User  string `json:"user"`
}

type actionAck struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
}

func document(v any) spec.HTTPResponse {
	return spec.HTTPResponse{ContentType: "application/json", Body: httpapi.Document(v)}
}

// heartbeatAge is how long ago the agent completed its last beat: it beats
// every interval since the computer booted, and each beat it has missed adds
// an interval.
func heartbeatAge(d spec.Component) int64 {
	since := d.Now().Unix() - spec.Int64(d, pathBootEpoch)
	if since < 0 {
		since = 0
	}
	return since%heartbeatInterval + spec.Int64(d, pathMissed)*heartbeatInterval
}

func routes() []spec.HTTPRoute {
	signOut := func(spec.Component) []surface.Change {
		return []surface.Change{{Path: pathSession, Value: behave.DefaultLogin.LoggedOut}, {Path: pathUser, Value: ""}}
	}
	return []spec.HTTPRoute{
		{Match: "GET /api/v1/agent", Summary: "The agent's health, version and heartbeat", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			return document(agentDoc{spec.String(d, pathAgent), spec.String(d, pathVersion), heartbeatDoc{heartbeatInterval, heartbeatAge(d)}})
		}},
		{Match: "GET /api/v1/system", Summary: "Identity, uptime, processor, memory and disk", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			total, used := spec.Float(d, pathDiskGB), spec.Float(d, pathDisk)
			return document(systemDoc{
				Model: spec.String(d, pathModel), Manufacturer: spec.String(d, pathMaker), Serial: spec.String(d, pathSerial),
				OS: spec.String(d, pathOS), Uptime: spec.Int64(d, pathUptime),
				CPU: usageDoc{spec.Float(d, pathCPU)}, Memory: usageDoc{spec.Float(d, pathMemory)},
				Disk: diskDoc{TotalGB: total, FreeGB: behave.Round(1, total*(100-used)/100), UsedPercent: used},
			})
		}},
		{Match: "GET /api/v1/session", Summary: "Who is signed in at the console", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			return document(sessionDoc{spec.String(d, pathSession), spec.String(d, pathUser)})
		}},
		httpapi.Action{
			Match: "POST /api/v1/session/logoff", Summary: "Sign the console's user out", Example: "{}",
			Writes: signOut, Ack: actionAck{true, "logoff"},
		}.Route(),
		httpapi.Action{
			Match: "POST /api/v1/system/reboot", Summary: "Reboot the computer (clears uptime, signs its user out)", Example: "{}",
			Writes: func(d spec.Component) []surface.Change {
				return append([]surface.Change{{Path: pathBootEpoch, Value: d.Now().Unix()}}, signOut(d)...)
			},
			Ack: actionAck{true, "reboot"},
		}.Route(),
	}
}
