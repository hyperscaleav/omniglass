package spec

import (
	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/calendar"
)

// A service that speaks for many rooms (a booking platform, a meeting platform,
// a recording service) reads the world the simulator holds and the lab calendar
// through the component's clock: which rooms it covers, what each holds now, what is
// booked in it, and which components it lists (#2836). Rooms is that read, handed to
// a family's handler or tick through RoomsOf; the engine answers it from the one
// memo of room readings every component shares, so a service reading thousands of
// rooms reads each once a second however many components ask.

// ServedRoom is a room a service speaks for: the system that sits in it (the id
// the lab's installer binds), where it is, and the name a company gives it.
type ServedRoom struct {
	System, Site, Building, Room, Label string
}

// Calendar is the room as a calendar key.
func (r ServedRoom) Calendar() calendar.Room {
	return calendar.Room{Site: r.Site, Building: r.Building, Room: r.Room}
}

// ListedComponent is a component of a covered room that a meeting platform lists: its
// id, name, kind and firmware as the world gives them, the system of the room it
// sits in, and whether the arbiter has it unplugged (and since when, unix seconds).
// Manufacturer and Model are its product's as the catalog holds them, and Address
// the address it answers on where this simulator serves it, empty where another
// does (#2865). Serial and MAC are the ones the component reports of itself,
// which is how a person, or a driver's match, knows it for the same one (#3760).
type ListedComponent struct {
	ID, Name, System, Type, Firmware string
	Manufacturer, Model, Address     string
	Serial, MAC                      string
	Offline                          bool
	Since                            int64
}

// Rooms is what a service reads of the rooms it speaks for.
type Rooms interface {
	// Served is the rooms the service speaks for (the world's covers, each with
	// its system), else the room the component sits in when it has one, else none.
	Served() []ServedRoom
	// Covered is the rooms the world says the service covers, none when the
	// world names none (a component's own room is never covered).
	Covered() []ServedRoom
	// Place is the room of a system in the world.
	Place(system string) (calendar.Room, bool)
	// State is a room's phase and the facts every component in it shares.
	State(room calendar.Room) calendar.RoomState
	// MeetingNow is the meeting held in a room now, a no-show included.
	MeetingNow(room calendar.Room) (calendar.Entry, bool)
	// Bookings is a room's booked meetings alone, as a scheduling surface reads
	// them; a room with no calendar reads free and empty.
	Bookings(room calendar.Room) behave.Bookings
	// Offline says whether a system's room reads offline on a meeting platform:
	// a codec or a bar in it that the arbiter has unplugged.
	Offline(system string) bool
	// Listed is the components of the covered rooms a platform lists, in id order.
	Listed() []ListedComponent
	// Manage is the listed component with this id, as a platform that manages
	// it can act on it (#3633). False for an id nobody lists, and for a
	// component this simulator does not serve or that takes no such request.
	Manage(id string) (Managed, bool)
}

// Managed is a listed component as the platform that manages it can ask things
// of it: a UCC platform reads its volume, sets it and reboots it.
type Managed interface {
	// Volume is the output volume as a ratio from 0 to 1, false when it has none.
	Volume() (float64, bool)
	// SetVolume sets the output volume, a ratio from 0 to 1.
	SetVolume(ratio float64) error
	// Reboot restarts it, which clears a hang.
	Reboot() error
}

// roomsProvider is a component that can say what its rooms hold.
type roomsProvider interface{ Rooms() Rooms }

// RoomsOf is the rooms the component reads: the engine's component answers from the
// world and the lab calendar, a component with neither (a unit test's) reads none.
func RoomsOf(d Component) Rooms {
	if p, ok := d.(roomsProvider); ok {
		return p.Rooms()
	}
	return noRooms{}
}

type noRooms struct{}

func (noRooms) Served() []ServedRoom                            { return nil }
func (noRooms) Covered() []ServedRoom                           { return nil }
func (noRooms) Place(string) (calendar.Room, bool)              { return calendar.Room{}, false }
func (noRooms) MeetingNow(calendar.Room) (calendar.Entry, bool) { return calendar.Entry{}, false }
func (noRooms) Offline(string) bool                             { return false }
func (noRooms) Listed() []ListedComponent                       { return nil }
func (noRooms) Manage(string) (Managed, bool)                   { return nil, false }
func (noRooms) State(calendar.Room) calendar.RoomState {
	return calendar.RoomState{Phase: calendar.PhaseIdle, Occupancy: calendar.PhaseIdle}
}
func (noRooms) Bookings(calendar.Room) behave.Bookings {
	return behave.Bookings{State: behave.StateFree}
}

// A component that sends webhooks, or reports a named event on its event stream,
// does so through these. A component that cannot (a unit test's) drops them, so a
// handler is written once.

// Post is one webhook a component sends: where, what and how it is signed. An empty
// URL is a component not yet subscribed, and sends nothing.
type Post struct {
	URL     string
	Body    []byte
	Headers map[string]string
	// Sign is how the post is authenticated, nil for none.
	Sign *Signing
}

// Signing is how a sender authenticates its post (#1024): its scheme (hmac,
// token, basic or none), its secret (the hmac key, the token, or user:password),
// the header the signature or token rides and the prefix before it, the header
// carrying the signed unix timestamp (hmac then signs the timestamp, a dot and
// the body), the header carrying each post's delivery id, and a fault that posts
// as a sender gone wrong: bad-signature, stale (a timestamp ten minutes old) or
// redeliver (the same delivery twice).
type Signing struct {
	Scheme, Secret, Fault               string
	Header, Prefix, Timestamp, Delivery string
}

type poster interface{ Post(Post) }

// Send posts a webhook as the component, when the component can.
func Send(d Component, p Post) {
	if s, ok := d.(poster); ok {
		s.Post(p)
	}
}
