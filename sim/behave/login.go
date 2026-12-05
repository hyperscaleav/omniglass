package behave

import "github.com/hyperscaleav/omniglass/sim/calendar"

// LoginParams name a lectern computer's console session as its management
// agent reports it.
type LoginParams struct{ LoggedIn, LoggedOut string }

// DefaultLogin is the Basalt agent's (#3176).
var DefaultLogin = LoginParams{LoggedIn: "logged-in", LoggedOut: "logged-out"}

// LoginFollowsRoom is a lectern computer's session: someone signed in while a
// meeting someone attends runs (the instructor at the lectern), signed out
// otherwise, as a teaching space's computer signs its user out between
// classes. A no-show signs nobody in. A room with no calendar keeps the
// session it had.
func LoginFollowsRoom(prev string, room calendar.RoomState, p LoginParams) string {
	switch {
	case !room.HasCalendar:
		return prev
	case room.CallActive:
		return p.LoggedIn
	}
	return p.LoggedOut
}
