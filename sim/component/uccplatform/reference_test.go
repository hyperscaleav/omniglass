package uccplatform

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

// kinds flattens a JSON document into its leaf paths and each one's JSON kind
// (string, number, bool, object, array): an array's elements are one path,
// [], read from its first element, and an empty array or object is a leaf.
func kinds(prefix string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			out[prefix] = "object"
		}
		for k, e := range x {
			kinds(strings.TrimPrefix(prefix+"."+k, "."), e, out)
		}
	case []any:
		if len(x) == 0 {
			out[prefix] = "array"
			return
		}
		kinds(prefix+"[]", x[0], out)
	case string:
		out[prefix] = "string"
	case float64:
		out[prefix] = "number"
	case bool:
		out[prefix] = "bool"
	case nil:
		out[prefix] = "null"
	}
}

func decode(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, b)
	}
	return v
}

// TestThePlatformAnswersTheReferenceShapes holds each simulated route to the
// reference example it is designed to (#2865, reference/README.md): every field
// the simulator answers is a field of the reference, of the same JSON kind, but
// for the one extension the README names (the live meeting on the dashboard's
// list). A field the simulator leaves out is allowed; one it invents is not.
func TestThePlatformAnswersTheReferenceShapes(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	start := f.Clock.Add(-30 * time.Minute)
	w := healthWorld(map[string]bool{}, "dev-touch")
	w.meeting = map[string]calendar.Entry{"r1": calendar.MeetingEntry(start, start.Add(time.Hour), calendar.Room{Site: "hq", Building: "tower", Room: "r1"},
		calendar.Meeting{Actual: 3, Organizer: "Quinn", Outcome: calendar.OutcomeHeld})}
	f.RoomsRead = w
	runCalendar(f)
	call(t, f, "POST /api/webhooks", `{"url": "https://hooks.example/ucc", "scheme": "hmac", "secret": "k"}`)
	f.RoomsRead = healthWorld(map[string]bool{}, "dev-touch", "dev-cam")
	runCalendar(f)
	f.RoomsRead = w
	runCalendar(f)

	get := func(match string, params map[string]string) []byte {
		res := route(t, match).Handle(f, spec.HTTPRequest{Params: params, Query: map[string]string{"page_size": "1"}})
		b, _ := res.Body.([]byte)
		if res.Status >= 400 {
			t.Fatalf("%s: %d %s", match, res.Status, b)
		}
		return b
	}
	call(t, f, "POST /api/rooms/meetings/start", `{"room": "sys-b", "id": "m-9", "topic": "Sync"}`)
	call(t, f, "POST /api/rooms/participants/join", `{"room": "sys-b", "participants": 2}`)
	call(t, f, "POST /api/rooms/participants/leave", `{"room": "sys-b", "participants": 1}`)
	call(t, f, "POST /api/rooms/meetings/end", `{"room": "sys-b"}`)
	posted := map[string][]byte{}
	for _, p := range f.Posts {
		posted[p.Headers["X-UCC-Event"]] = p.Body
	}
	var alert []byte
	for _, p := range f.Posts {
		if p.Headers["X-UCC-Event"] == eventIssue {
			alert = p.Body
		}
	}
	if alert == nil {
		t.Fatal("the platform posted no room issue post to hold to the reference")
	}
	one := map[string]string{"id": "sys-a"}
	cases := []struct {
		fixture    string
		answer     []byte
		extensions []string
	}{
		{"rooms-list.json", get("GET /api/rooms", nil), nil},
		{"dashboard-rooms-list.json", get("GET /api/metrics/rooms", nil), []string{"rooms[].live_meeting.", "peripherals[]."}},
		{"dashboard-room-detail.json", get("GET /api/metrics/rooms/{id}", one), nil},
		{"room-devices.json", get("GET /api/rooms/{id}/devices", one), nil},
		{"devices-list.json", get("GET /api/devices", nil), nil},
		{"webhook-room-alert.json", alert, nil},
		{"webhook-meeting-started.json", posted[eventStarted], nil},
		{"webhook-meeting-ended.json", posted[eventEnded], nil},
		{"webhook-participant-joined.json", posted[eventJoined], nil},
		{"webhook-participant-left.json", posted[eventLeft], nil},
	}
	for _, c := range cases {
		raw, err := os.ReadFile(filepath.Join("reference", c.fixture))
		if err != nil {
			t.Fatal(err)
		}
		ref, got := map[string]string{}, map[string]string{}
		kinds("", decode(t, raw), ref)
		kinds("", decode(t, c.answer), got)
		paths := make([]string, 0, len(got))
		for p := range got {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		extended := 0
		for _, p := range paths {
			ext := false
			for _, e := range c.extensions {
				ext = ext || strings.HasPrefix(p, e)
			}
			want, ok := ref[p]
			if got[p] == "array" && !ok {
				// An empty array is the reference's array, whatever it holds.
				for r := range ref {
					ok = ok || strings.HasPrefix(r, p+"[]")
				}
				want = "array"
			}
			switch {
			case ext:
				extended++
			case !ok:
				t.Errorf("%s: the simulator answers %s, which the reference does not document", c.fixture, p)
			case want != got[p]:
				t.Errorf("%s: %s is a %s, the reference's is a %s", c.fixture, p, got[p], want)
			}
		}
		if len(c.extensions) > 0 && extended == 0 {
			t.Errorf("%s: the extension %v is no longer answered; drop it from the README and this test", c.fixture, c.extensions)
		}
		if len(paths) < 4 {
			t.Errorf("%s: the simulator answered %v, too little to hold to the reference", c.fixture, paths)
		}
	}
	// Every reference the README names is on disk.
	readme, _ := os.ReadFile(filepath.Join("reference", "README.md"))
	for _, c := range cases {
		if !strings.Contains(string(readme), "`"+c.fixture+"`") {
			t.Errorf("the README does not cite %s", c.fixture)
		}
	}
}
