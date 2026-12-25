// Package uccplatform is the UCC platform (#2836), a Go component family of one: the
// meeting platform's account-wide cloud service (#1282). It is one service that
// speaks for every room on the account, the shape of a real meeting platform's admin
// plane, where one API key reads every room and one webhook subscription hears about
// all of them. It is the proving sim for the fan-out (ADR-1282): a driver polling GET
// /api/rooms reads the room list as records, each naming its room by id, and the
// webhook posts name the room in their body, so each value lands on the system the
// service manages by that id and any other room stays an unmatched record.
//
// It answers the shapes a real cloud UCC platform's reference documents (#2865,
// reference/README.md), under our own names: a room list, the dashboard's rooms
// with their health and issues, a room's own managed components and details, the
// management list, and a room issue post as each issue appears and clears, beside its own room
// webhooks.
//
//	GET /api/account             the account's own id
//	GET /api/rooms               each room's id, name, location and status
//	                             (Available, InMeeting, Offline), token-paged
//	GET /api/metrics/rooms       each room's status, health, issues, selected
//	                             camera, microphone and speaker, the address of its
//	                             room computer and the meeting it holds, token-paged
//	GET /api/metrics/rooms/{id}  one room's dashboard record and live meeting
//	GET /api/rooms/{id}/devices  one room's managed components: type, model, maker,
//	                             version, address, status
//	GET /api/devices             every managed component (a codec, bar, controller or
//	                             scheduling panel; a camera or a microphone is a
//	                             room's peripheral, not managed): model,
//	                             maker, app version, room, type and status numbers,
//	                             token-paged
//
// Course datapoints (HTTP, token auth):
//
//	status.rooms.<id>.state         idle or in-call
//	status.rooms.<id>.meeting       the meeting in progress, empty when idle
//	status.rooms.<id>.participants  people in the meeting
//
// The account is one component for the whole fleet and speaks for every room the
// world covers, and lists every component of those rooms the world says a meeting
// platform manages. The ids are the world's (a room is its system's name, a component
// has the stable id the world gives it); the driver's match proposes the manages
// relationship from each id to its system or component, by the serial number each
// component says (#3760), the lab seed makes the ones it knows (#3889), and an id
// nothing places stays an unmatched record. The rooms the world places read off the lab calendar: a room is in a
// call exactly when its meeting has somebody in it, a booked meeting nobody came to
// leaves the room available but still booked, and the platform posts
// room.meeting.started and room.meeting.ended at each boundary. A room or a component the
// world does not name (an id a demo invents) keeps the state its routes gave it. The
// dev fleet's fixture rooms and components are the account only where no world places
// any (#2932): on a world, the account's rooms are read from it, not hard-coded.
//
// The family replaced the ucc-platform YAML profile; its wire matched the profile's before the
// profile was deleted (#2826); the driver contract test now holds it.
package uccplatform

import (
	"github.com/hyperscaleav/omniglass/sim/component/internal/bind"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Name is the family's id, the profile name its components carry: the product it is
// a family of one for.
const Name = "ucc-platform"

// Row is one model of the service.
type Row struct {
	// Product is the catalog product the row simulates, Model how it names
	// itself.
	Product, Model string
	Firmware       string
}

// Rows is the model table: the account-wide platform, one model.
var Rows = []Row{{Product: Name, Model: "UCC Platform (account)", Firmware: "cloud-2026.10"}}

// The state paths of the platform.
const (
	pathBootEpoch  = "status.device.boot_epoch"
	pathUptime     = "status.device.uptime"
	pathRooms      = "status.rooms"
	pathComponents = "status.devices"
	pathTold       = "status.sim.told"
	pathAnnounce   = "status.sim.announce"
	pathIssues     = "status.sim.issues"
	pathTarget     = "configuration.webhook.target_url"
	pathScheme     = "configuration.webhook.scheme"
	pathSecret     = "configuration.webhook.secret"
	pathFault      = "configuration.webhook.fault"
	pathLeftOut    = "configuration.listing.left_out"
	pathRoomsLeft  = "configuration.listing.rooms_left_out"
	pathModel      = "configuration.device.model"
)

// roomPath and componentPath are a field of one room or component the platform holds.
func roomPath(id, field string) string      { return pathRooms + "." + id + "." + field }
func componentPath(id, field string) string { return pathComponents + "." + id + "." + field }

// The rooms on the account when no world places any (the dev fleet's, which has
// none). The dev seed relates the first four ids to the lab's conference systems;
// zr-boardroom-b is a room the platform knows and no relationship names, so it stays an
// unmatched record until an operator makes one.
func seedRooms() map[string]any {
	room := func(name, state, meeting string, participants int) map[string]any {
		return map[string]any{"name": name, "state": state, "meeting": meeting, "participants": participants}
	}
	return map[string]any{
		"zr-boardroom-a":   room("Boardroom A", "idle", "", 0),
		"zr-huddle-north":  room("Huddle North", "in-call", "m-1001", 3),
		"zr-briefing-av":   room("Briefing", "idle", "", 0),
		"zr-auditorium-av": room("Auditorium", "idle", "", 0),
		"zr-boardroom-b":   room("Boardroom B", "in-call", "m-1002", 2),
	}
}

// fixtureRoom says whether id is one of the dev fleet's fixture rooms
// (seedRooms): the account's rooms when no world places any, dropped once one
// does (#2932), so a lab on a world lists the world's rooms alone.
func fixtureRoom(id string) bool {
	_, ok := seedRooms()[id]
	return ok
}

// fixtureComponent is fixtureRoom for the fixture components (seedComponents).
func fixtureComponent(id string) bool {
	_, ok := seedComponents()[id]
	return ok
}

// spareComponent is a bar in a drawer that somebody enrolled on the account and
// nobody added to Omniglass. The platform lists it in every world, in no room, so
// a lab always has one record whose serial number nothing has (#3760).
const spareComponent = "zd-spare-bar"

// Components the platform lists that no room of the world places. Nothing matches
// either of them, so each stays unmatched until an operator relates it.
func seedComponents() map[string]any {
	return map[string]any{
		spareComponent: map[string]any{"name": "Spare video bar", "room_id": "zr-boardroom-b", "type": "bar", "status": "online", "firmware": "2.6.1", "last_seen": 0,
			"vendor": "Kestrel", "model": "Vroom", "serial": "SN-0000SPARE1", "mac": "02:00:5e:00:53:01"},
		"zd-annex-codec": map[string]any{"name": "Annex codec", "room_id": "zr-annex-2", "type": "codec", "status": "offline", "firmware": "2.6.1", "last_seen": 0},
	}
}

func stateFor(r Row) map[string]any {
	return map[string]any{
		"status": map[string]any{
			"device": map[string]any{"boot_epoch": 0},
			// What the calendar tick has told the server: the meeting each placed
			// room was last told of ("-" for none), and this tick's post.
			"sim": map[string]any{"told": map[string]any{}, "announce": map[string]any{"kind": "", "room": "", "meeting": ""},
				// The issues each room was last told of (#2865).
				"issues": map[string]any{}},
			"rooms":   seedRooms(),
			"devices": seedComponents(),
		},
		"configuration": map[string]any{
			"device":   map[string]any{"serial": "", "model": r.Model, "manufacturer": "Shinra Cloud"},
			"firmware": map[string]any{"version": r.Firmware},
			"network":  map[string]any{"hostname": ""},
			"webhook":  map[string]any{"target_url": "", "scheme": "hmac", "secret": "", "fault": ""},
			// Ids of components the managed list leaves out, as a fault: the
			// platform still has them, it just stops listing them (#3633). The
			// rooms it leaves out are named beside them (#3756).
			"listing": map[string]any{"left_out": "", "rooms_left_out": ""},
		},
	}
}

// Spec is the family.
func Spec() spec.Spec {
	return spec.Spec{
		Name: Name,
		Identity: spec.Identity{
			Manufacturer: "Shinra Cloud", Model: "UCC Platform (account)", ComponentType: "cloud-service",
			Summary: "Account-wide meeting platform: every room's and device's state over one API and one webhook",
		},
		Models: spec.Table(Rows, func(r Row) spec.Model {
			return spec.Model{Product: r.Product, Model: r.Model}
		}),
		Interfaces: []wire.Interface{
			{
				Name: "http-api", Protocol: "http", Port: 443, TLS: true, APISurface: "ucc-platform",
				Doc:  wire.Doc{Summary: "UCC platform admin HTTP API + dashboard", Tags: []string{"management", "api", "cloud"}},
				Auth: wire.Auth{Type: "header", Header: "X-UCC-Token", APIKey: "ucc-lab-token", Enforce: true, PublicPaths: []string{"/"}},
			},
			{Name: "icmp", Protocol: "icmp", Doc: wire.Doc{Summary: "ICMP ping reachability", Tags: []string{"monitoring"}}},
		},
		State: stateFor(Rows[0]),
		HTTP:  routes(),
		// Uptime is read-derived: now minus the boot anchor, never a timer.
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Ticks: []spec.Tick{
			calendarTick(),
			// The account's periodic digest (#1747): every thirty seconds it posts the
			// batched rooms.state report the report route posts, so a scale lab's
			// account is heard on its own. Before the account is subscribed its target
			// is empty and nothing is sent.
			{Name: "rooms_report", Interval: bind.Seconds(30), Run: reportTick},
		},
		// How the simulator subscribes this service to its webhook endpoint (#1370,
		// ADR-1370): the subscribe route, called with the endpoint's URL and signing
		// key when the service's component holds a webhook endpoint, as the service's
		// own admin would. A lab's posts flow from the start. The driver and the
		// provision route make it a scale lab's webhook sender (#1747): the lab seeds
		// a ucc-webhook endpoint on its component, and the simulator adds each room
		// the component manages to the account through the provision route, so the
		// account's periodic report names every room it manages.
		Webhook: &wire.WebhookSubscribe{Subscribe: "/api/webhooks", Driver: "ucc-webhook", Provision: "/api/rooms"},
	}
}
