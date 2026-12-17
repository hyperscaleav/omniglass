// Package bookingservice is the booking service (#2836, #3633), a Go component
// family of one: a booking platform that sends what it knows itself. It is one
// component with nothing to poll. Its push face holds a bearer token for a user who
// may push as that component and do nothing else, and posts one record per system
// the world says it books, through POST /telemetry:push, every 30 seconds. Each
// record names itself by its booking-room-id; the observation relationship the lab
// seeds says which system that is. The lab mints the token per run.
//
// Pushed datapoints, per record:
//
//	booking-count  (metric)    booked meetings left in the day, the one running included
//	booking-state  (property)  booked while a booked meeting holds the room, free between
//
// Every reading is the lab calendar's booked entries for the room the system sits
// in, resolved through the world the simulator holds, on the component's clock. A
// walk-in is no booking, and a no-show is: its slot reads booked. A system the world
// does not place has no calendar and keeps a fixed meeting day, the windows in
// configuration.calendar.bookings, in UTC, which repeat every day.
//
// Its one fault, stops-pushing, is the service gone quiet: it holds its records and
// sends nothing until the fault is lifted.
package bookingservice

import (
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// Name is the family's id, the profile name its components carry: the product it is
// a family of one for.
const Name = "booking-service"

// Row is one model of the service.
type Row struct {
	// Product is the catalog product the row simulates.
	Product string
}

// Rows is the model table: the booking service, one model.
var Rows = []Row{{Product: Name}}

// The state paths of the service.
const (
	pathBootEpoch = "status.device.boot_epoch"
	pathUptime    = "status.device.uptime"
	pathPushing   = "status.push.state"
	pathDay       = "configuration.calendar.bookings"
)

// What status.push.state reads: the service pushes, or has stopped.
const (
	pushing = "pushing"
	stopped = "stopped"
)

// recordKey is the key the service's records name themselves by.
const recordKey = "booking-room-id"

// every is how often the service pushes.
const every = 30 * time.Second

// day is the meeting day of a system the world does not place: windows in UTC
// that repeat every day.
var day = []any{"09:00-10:00", "10:30-11:30", "13:00-14:00", "15:00-16:30"}

// Spec is the family.
func Spec() spec.Spec {
	return spec.Spec{
		Name: Name,
		Identity: spec.Identity{
			Manufacturer: "Shinra Cloud", Model: "Booking Service", ComponentType: "cloud-service",
			Summary: "Booking platform that pushes one record per system it books, read off the lab calendar, through /telemetry:push",
		},
		Models: spec.Table(Rows, func(r Row) spec.Model {
			return spec.Model{Product: r.Product, Model: "Booking Service"}
		}),
		State: map[string]any{
			"status":        map[string]any{"device": map[string]any{"boot_epoch": 0}, "push": map[string]any{"state": pushing}},
			"configuration": map[string]any{"calendar": map[string]any{"bookings": day}},
		},
		// Uptime is read-derived: now minus the boot anchor, never a timer.
		Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}},
		Push: &spec.PushFace{Every: every, Key: recordKey, Record: record,
			Holds: func(d spec.Component) bool { return spec.String(d, pathPushing) == stopped }},
		Faults: []spec.Fault{{
			Name: "stops-pushing", Summary: "The service has gone quiet: it sends no bookings at all, so nothing arrives until it is fixed",
			Pins: []spec.FaultPin{{Path: pathPushing, Value: stopped}},
		}},
	}
}

// reading is what a system's room holds: the meetings left in the day, the one
// running included, and whether a booked meeting holds it now.
type reading struct {
	Remaining int
	State     string
}

// readingOf is the system's booked day. A system the world places reads off the
// lab calendar's booked entries for its room; any other keeps the fixed meeting
// day the component holds, an error when that day is not a list of HH:MM-HH:MM windows.
func readingOf(d spec.Component, owner string) (reading, error) {
	rooms := spec.RoomsOf(d)
	if room, placed := rooms.Place(owner); placed {
		b := rooms.Bookings(room)
		return reading{Remaining: b.Remaining, State: b.State}, nil
	}
	list, ok := d.Read(pathDay).([]any)
	if !ok {
		return reading{}, fmt.Errorf("bookings %v is not a list of HH:MM-HH:MM windows", d.Read(pathDay))
	}
	windows := make([]string, len(list))
	for i, w := range list {
		s, ok := w.(string)
		if !ok {
			return reading{}, fmt.Errorf("booking window %v is not an HH:MM-HH:MM string", w)
		}
		windows[i] = s
	}
	parsed, err := behave.ParseWindows(windows)
	if err != nil {
		return reading{}, err
	}
	state, remaining := behave.FixedDay(d.Now(), parsed)
	return reading{Remaining: remaining, State: state}, nil
}

// record is what the service knows about one system: how many bookings are left in
// its day, and whether one holds it now.
func record(d spec.Component, system string) (spec.Record, error) {
	r, err := readingOf(d, system)
	if err != nil {
		return spec.Record{}, err
	}
	return spec.Record{
		Metrics:    map[string]float64{"booking-count": float64(r.Remaining)},
		Properties: map[string]string{"booking-state": r.State},
	}, nil
}
