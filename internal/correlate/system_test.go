package correlate_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// A system alarm's root (#3656): its failing members' roots first, as a
// relationship root is, then the alarms of the rules that explain it.
func TestChooseSystem(t *testing.T) {
	t.Parallel()
	display := correlate.MemberRoot{ID: "display-dead", Since: at(1)}
	pdu := correlate.MemberRoot{ID: "pdu-down", Since: at(0), Outside: true}
	pdu2 := correlate.MemberRoot{ID: "pdu2-down", Since: at(2), Outside: true}
	explainer := correlate.Alarm{ID: "no-signal", Since: at(0)}
	for _, c := range []struct {
		name       string
		members    []correlate.MemberRoot
		explaining []correlate.Alarm
		want       string
	}{
		{"nothing failing and nothing explaining", nil, nil, ""},
		{"a member dead on its own names its alarm", []correlate.MemberRoot{display}, nil, "display-dead"},
		{"every member down from outside names the earliest", []correlate.MemberRoot{pdu2, pdu}, nil, "pdu-down"},
		{"one inside beside one outside names the inside one, whichever opened first", []correlate.MemberRoot{pdu, display}, nil, "display-dead"},
		{"a member's root comes before an explaining alarm", []correlate.MemberRoot{display}, []correlate.Alarm{explainer}, "display-dead"},
		{"with no failing member, an explaining alarm roots it", nil, []correlate.Alarm{explainer}, "no-signal"},
	} {
		got, ok := correlate.ChooseSystem(c.members, c.explaining)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: ChooseSystem = %q, %v, want %q", c.name, got, ok, c.want)
		}
	}
}
