package behave_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/behave"
)

// A lectern computer has someone signed in while a class someone attends runs
// and is signed out between classes and through a no-show; a room with no
// calendar keeps its session (#3176).
func TestLoginFollowsTheRoomsClass(t *testing.T) {
	for _, tc := range []struct {
		name, hms, want string
	}{
		{"a booked meeting runs", "10:30:00", "logged-in"},
		{"a walk-in runs", "09:40:00", "logged-in"},
		{"between meetings", "09:20:00", "logged-out"},
		{"a no-show holds its slot with nobody in it", "13:50:00", "logged-out"},
		{"after the day", "14:30:00", "logged-out"},
	} {
		if got := behave.LoginFollowsRoom("logged-out", roomAt(tc.hms), behave.DefaultLogin); got != tc.want {
			t.Errorf("%s (%s): %q, want %q", tc.name, tc.hms, got, tc.want)
		}
	}
	if got := behave.LoginFollowsRoom("logged-in", noCalendar, behave.DefaultLogin); got != "logged-in" {
		t.Errorf("no calendar: %q, want the session it had", got)
	}
}
