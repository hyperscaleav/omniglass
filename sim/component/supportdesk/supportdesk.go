// Package supportdesk is the Shinra support desk (#3633), a Go component family of
// one: the cloud service where people open a ticket about a system. It shows the
// other way a service can send its own data: it pushes a record only when that
// record changes, so on a good day it says nothing for hours. A long silence proves
// nothing about it, so it also answers a health check.
//
// Its push face holds a bearer token for a user who may push as its component and do
// nothing else, and posts through POST /telemetry:push. Each record names itself by
// its support-space-id; the manages relationship the lab seeds says which system
// that is.
//
// Pushed datapoints, per record, when they change:
//
//	support-ticket-state (property)  open while something is wrong in the system's
//	                                 room, none otherwise
//
// Polled datapoints (HTTPS, behind an api key header):
//
//	GET /api/health  the service's state, version and uptime, and its account
//
// A ticket is open while a scripted problem on the lab calendar acts on the room.
package supportdesk

import (
	"time"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Name is the family's id, the profile name its components carry: the product it is
// a family of one for.
const Name = "support-desk"

// Row is one model of the service.
type Row struct {
	// Product is the catalog product the row simulates, Version the software
	// it reports.
	Product, Version string
}

// Rows is the model table: the support desk, one model.
var Rows = []Row{{Product: Name, Version: "2026.11.1"}}

// The state paths of the service.
const (
	pathBootEpoch = "status.device.boot_epoch"
	pathUptime    = "status.device.uptime"
	pathHealth    = "status.service.state"
	pathVersion   = "configuration.software.version"
)

// account is the id of the account the service serves.
const account = "support-lab-account"

// recordKey is the key the service's records name themselves by.
const recordKey = "support-space-id"

// look is how often the service looks for a ticket opened or closed.
const look = 5 * time.Second

// What a system's ticket state reads.
const (
	ticketOpen = "open"
	ticketNone = "none"
)

// Spec is the family.
func Spec() spec.Spec {
	return spec.Spec{
		Name: Name,
		Identity: spec.Identity{
			Manufacturer: "Shinra Cloud", Model: "Support Desk", ComponentType: "cloud-service",
			Summary: "Support desk that pushes a system's ticket state when it changes, and answers a health check",
		},
		Models: spec.Table(Rows, func(r Row) spec.Model { return spec.Model{Product: r.Product, Model: "Support Desk"} }),
		Interfaces: []wire.Interface{
			{
				Name: "http-api", Protocol: "http", Port: 443, TLS: true, APISurface: "support-desk",
				Doc:  wire.Doc{Summary: "Support desk JSON API", Tags: []string{"management", "api", "cloud"}},
				Auth: wire.Auth{Type: "header", Header: "X-Support-Key", APIKey: "support-lab-key", Enforce: true},
			},
			{Name: "icmp", Protocol: "icmp", Doc: wire.Doc{Summary: "ICMP ping reachability", Tags: []string{"monitoring"}}},
		},
		State: map[string]any{
			"status": map[string]any{
				"device":  map[string]any{"boot_epoch": 0},
				"service": map[string]any{"state": "ok"},
			},
			"configuration": map[string]any{"software": map[string]any{"version": Rows[0].Version}},
		},
		HTTP: []spec.HTTPRoute{
			{Match: "GET /api/health", Summary: "Service status, version, uptime and account", Handle: healthRoute},
		},
		// Uptime is read-derived: now minus the boot anchor, never a timer.
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Push:    &spec.PushFace{Every: look, OnChange: true, Key: recordKey, Record: record},
	}
}

func healthRoute(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
	return spec.HTTPResponse{ContentType: "application/json", Body: httpapi.Document(struct {
		Status  string `json:"status"`
		Version string `json:"version"`
		Uptime  int64  `json:"uptime"`
		Account string `json:"account_id"`
	}{spec.String(d, pathHealth), spec.String(d, pathVersion), spec.Int64(d, pathUptime), account})}
}

// record is what the desk knows about one system: whether a ticket is open on it. A
// system the world does not place has none.
func record(d spec.Component, system string) (spec.Record, error) {
	state := ticketNone
	rooms := spec.RoomsOf(d)
	if room, placed := rooms.Place(system); placed && rooms.State(room).Impaired {
		state = ticketOpen
	}
	return spec.Record{Properties: map[string]string{"support-ticket-state": state}}, nil
}
