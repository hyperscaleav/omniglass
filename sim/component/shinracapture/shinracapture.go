// Package shinracapture is the Shinra Capture C2 (#3176), a Go component family
// of one model: the lecture-capture appliance in a lecture hall's rack. It
// takes the hall's camera and program feeds and records the sessions its
// schedule names, keeps them on its own disk while it processes each, and hands
// them on to the account's recording service, which ingests them. It stands
// beside the recording service (recordingservice), not instead of it: the
// appliance is the box in the room an operator watches for whether it is
// recording what it should be, what it will record next and whether its disk
// is filling; the service is the platform behind every room.
//
// Its one face is an HTTPS JSON API on 443 behind the appliance key in the
// X-Capture-Key header: its status, its recorder (what it is doing, its
// storage) and its schedule.
//
// In a room with a lab calendar its work is the room's timetable: it records
// while a recorded class runs (behave.CaptureState), processes the recording
// for the recording tail after it, and its schedule is the recorded classes
// still ahead in the coming week, the one recording included
// (behave.CaptureSchedule), as a capture platform hands an appliance its
// schedule ahead of time: the
// same recorded classes the recording service counts for its room, read off
// the same calendar. A room with no calendar keeps what it was doing and its
// schedule. Its storage wanders on its own.
package shinracapture

import (
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/component/internal/bind"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Name is the family's id, the profile name its components carry.
const Name = "shinra-capture"

// Row is one model of the capture appliance line.
type Row struct {
	// Product is the catalog product the row simulates, Model how it names
	// itself.
	Product, Model string
	Firmware       string
	// StorageGB is the size of its recording disk.
	StorageGB float64
}

// Summary describes the product where the console lists it.
func (r Row) Summary() string { return fmt.Sprintf("Shinra %s lecture-capture appliance", r.Model) }

// Rows is the model table: the Capture line, one model.
var Rows = []Row{
	{Product: "shinra-capture-c2", Model: "Capture C2", Firmware: "5.3.1", StorageGB: 2000},
}

// The state paths of the appliance.
const (
	pathUptime    = "status.device.uptime"
	pathBootEpoch = "status.device.boot_epoch"
	pathState     = "status.recorder.state"
	pathSchedule  = "status.recorder.schedule"
	pathScheduled = "status.recorder.scheduled"
	pathStorage   = "status.storage.used_percent"
	pathStorageGB = "configuration.device.storage_gb"
	pathModel     = "configuration.device.model"
	pathMaker     = "configuration.device.manufacturer"
	pathSerial    = "configuration.device.serial"
	pathFirmware  = "configuration.firmware.version"
)

// scheduleHorizon is how far ahead the appliance holds its schedule.
const scheduleHorizon = 7 * 24 * time.Hour

// storageBand is where its disk wanders: recordings land and are handed on.
var storageBand = behave.Band{Lo: 15, Hi: 75, Step: 0.4}

func stateFor(r Row) map[string]any {
	return map[string]any{
		"status": map[string]any{
			"device":   map[string]any{"boot_epoch": 0},
			"recorder": map[string]any{"state": behave.DefaultCapture.Idle, "schedule": []any{}, "scheduled": 0},
			"storage":  map[string]any{"used_percent": 32.0},
			"network":  map[string]any{"ipv4": map[string]any{"address": "", "mac": ""}},
		},
		"configuration": map[string]any{
			"device":   map[string]any{"serial": "", "model": r.Model, "manufacturer": "Shinra Cloud", "storage_gb": r.StorageGB},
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
			Manufacturer: "Shinra Cloud", Model: "Capture", ComponentType: "recorder",
			Summary: "Shinra Capture lecture-capture appliance",
		},
		Models: spec.Table(Rows, func(r Row) spec.Model {
			return spec.Model{
				Product: r.Product, Model: r.Model, Summary: r.Summary(),
				State: map[string]any{"configuration": map[string]any{
					"device": map[string]any{"model": r.Model, "storage_gb": r.StorageGB}, "firmware": map[string]any{"version": r.Firmware},
				}},
			}
		}),
		Interfaces: []wire.Interface{
			{
				Name: "http-api", Protocol: "http", Port: 443, TLS: true, Doc: wire.Doc{Summary: "Shinra Capture JSON API"},
				Auth: wire.Auth{Type: "header", Header: "X-Capture-Key", APIKey: "capture-lab-key", Enforce: true},
			},
			{Name: "icmp", Protocol: "icmp", Doc: wire.Doc{Summary: "ICMP ping reachability"}},
		},
		State:   stateFor(Rows[0]),
		HTTP:    routes(),
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Ticks: []spec.Tick{
			roomCapture(),
			bind.Drift("storage_drift", bind.Seconds(300), pathStorage, storageBand, behave.Places(1)),
		},
		Faults: faults,
	}
}

// faults are what goes wrong inside a capture appliance that an AV team
// chases (#3220): its disk filled because recordings were not handed on, and
// its recorder failed partway through a class it was scheduled to record.
// Each holds the state a real one would show on its recorder route, and each
// is the appliance's own truth, so a shipped rule raises it wherever it sits.
var faults = []spec.Fault{
	{
		Name: "storage-full", Summary: "The recording disk is nearly full, so the next recording has nowhere to go",
		Pins: []spec.FaultPin{{Path: pathStorage, Value: "98.6"}},
	},
	{
		Name: "recording-failed", Summary: "The recorder failed in a scheduled recording, so the class is not being captured",
		Pins: []spec.FaultPin{{Path: pathState, Value: "failed"}},
	},
}

// roomCapture is the appliance following its room's timetable: what it is
// doing (behave.CaptureState) and, from the room's meetings over the week
// ahead (scheduleHorizon), its schedule (behave.CaptureSchedule) and how many
// that holds.
// A room with no calendar keeps both.
func roomCapture() spec.Tick {
	return spec.Tick{
		Name: "room_capture", Interval: bind.Seconds(60), OnStart: true, Writes: []string{pathState, pathSchedule, pathScheduled},
		Run: func(d spec.Component, c spec.TickContext) []surface.Change {
			out := []surface.Change{{Path: pathState, Value: behave.CaptureState(spec.String(d, pathState), c.Room, behave.DefaultCapture)}}
			if !c.Room.HasCalendar || c.Spans == nil {
				return out
			}
			sched := behave.CaptureSchedule(c.Spans(c.Now, c.Now.Add(scheduleHorizon)), c.Now)
			list := make([]any, len(sched))
			for i, s := range sched {
				list[i] = map[string]any{"start": s.Start, "end": s.End}
			}
			return append(out, surface.Change{Path: pathSchedule, Value: list}, surface.Change{Path: pathScheduled, Value: int64(len(list))})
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

type storageDoc struct {
	TotalGB     float64 `json:"total_gb"`
	FreeGB      float64 `json:"free_gb"`
	UsedPercent float64 `json:"used_percent"`
}

type recorderDoc struct {
	State   string     `json:"state"`
	Storage storageDoc `json:"storage"`
}

type entryDoc struct {
	Start string `json:"start"`
	End   string `json:"end"`
	State string `json:"state"`
}

type scheduleDoc struct {
	Count      int64      `json:"count"`
	Recordings []entryDoc `json:"recordings"`
}

type actionAck struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
}

func document(v any) spec.HTTPResponse {
	return spec.HTTPResponse{ContentType: "application/json", Body: httpapi.Document(v)}
}

func stamp(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC3339) }

// scheduleOf is the schedule as the appliance lists it: each recording's
// window, recording while the clock is inside it, scheduled before.
func scheduleOf(d spec.Component) scheduleDoc {
	list, _ := d.Read(pathSchedule).([]any)
	now := d.Now().Unix()
	out := scheduleDoc{Count: spec.Int64(d, pathScheduled), Recordings: make([]entryDoc, 0, len(list))}
	for _, v := range list {
		e, _ := v.(map[string]any)
		start, end := spec.Whole(e["start"]), spec.Whole(e["end"])
		state := "scheduled"
		if start <= now && now < end {
			state = "recording"
		}
		out.Recordings = append(out.Recordings, entryDoc{stamp(start), stamp(end), state})
	}
	return out
}

func routes() []spec.HTTPRoute {
	return []spec.HTTPRoute{
		{Match: "GET /api/status", Summary: "Appliance identity, firmware and uptime", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			return document(statusDoc{spec.String(d, pathModel), spec.String(d, pathMaker), spec.String(d, pathSerial), spec.String(d, pathFirmware), spec.Int64(d, pathUptime)})
		}},
		{Match: "GET /api/recorder", Summary: "What the recorder is doing and how full its storage is", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			total, used := spec.Float(d, pathStorageGB), spec.Float(d, pathStorage)
			return document(recorderDoc{spec.String(d, pathState), storageDoc{total, behave.Round(1, total*(100-used)/100), used}})
		}},
		{Match: "GET /api/schedule", Summary: "The recordings scheduled for the week ahead, the one recording now included", Handle: func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			return document(scheduleOf(d))
		}},
		httpapi.Action{
			Match: "POST /api/admin/reboot", Summary: "Reboot appliance (clears uptime)", Example: "{}",
			Writes: func(d spec.Component) []surface.Change {
				return []surface.Change{{Path: pathBootEpoch, Value: d.Now().Unix()}}
			},
			Ack: actionAck{true, "reboot"},
		}.Route(),
	}
}
