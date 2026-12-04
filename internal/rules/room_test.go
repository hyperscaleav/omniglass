package rules

import "testing"

// A criterion reads the room its component serves (#3175): the booking and
// the occupancy of the systems it is a slot-bound member of, so a rule can
// judge a sample only while the room is in use. A judge says whether it reads
// either, so a store re-judges its series when the room changes.
func TestCriteriaReadTheRoom(t *testing.T) {
	j, err := Compile(LaneProperty, "string", Criteria{Expr: `value == "absent" && component.room_booking == "booked"`},
		&Criteria{Expr: `value == "present" || component.room_booking != "booked"`})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value, booking string
		want           Action
	}{
		{"absent", "booked", Fire},
		{"absent", "free", Clear},
		{"absent", "", Clear},
		{"present", "booked", Clear},
	} {
		got, err := j.Decide(Sample{Value: tc.value, Key: "signal-state", Component: Component{RoomBooking: tc.booking}})
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%s in a room reading %q = %v, want %v", tc.value, tc.booking, got, tc.want)
		}
	}
	if !j.ReadsRoom() {
		t.Error("a rule reading component.room_booking does not say it reads the room")
	}
	occ, err := Compile(LaneProperty, "string", Criteria{Expr: `component.room_occupancy == "occupied"`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := occ.Decide(Sample{Value: "x", Component: Component{RoomOccupancy: "occupied"}}); got != Fire {
		t.Errorf("an occupied room = %v, want fire", got)
	}
	if !occ.ReadsRoom() {
		t.Error("a rule reading component.room_occupancy does not say it reads the room")
	}
	plain, err := Compile(LaneProperty, "string", Criteria{Expr: `component.name == "room_booking"`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plain.ReadsRoom() {
		t.Error("a rule reading only the component's name says it reads the room")
	}
}
