package uccplatform

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

// codec is a component the platform manages, as the world hands it over: a
// volume, a count of the reboots it was sent, and whether it takes either.
type codec struct {
	volume  float64
	hasVol  bool
	reboots int
	failing bool
}

func (c *codec) Volume() (float64, bool) { return c.volume, c.hasVol }
func (c *codec) SetVolume(r float64) error {
	if c.failing {
		return fmt.Errorf("the codec would not take it")
	}
	c.volume = r
	return nil
}
func (c *codec) Reboot() error {
	if c.failing {
		return fmt.Errorf("the codec would not take it")
	}
	c.reboots++
	return nil
}

// managing is a world that lists three components, two of which the platform
// can act on: a codec with a volume, a bar with none, and one nobody serves.
type managing struct {
	spec.Rooms
	by map[string]*codec
}

func (m managing) Listed() []spec.ListedComponent {
	return []spec.ListedComponent{
		{ID: "dev-a", Name: "a-codec", System: "sys-a", Type: "codec"},
		{ID: "dev-b", Name: "b-bar", System: "sys-a", Type: "bar"},
		{ID: "dev-c", Name: "c-codec", System: "sys-b", Type: "codec"},
	}
}

func (m managing) Manage(id string) (spec.Managed, bool) {
	c, ok := m.by[id]
	if !ok {
		return nil, false
	}
	return c, true
}

func managedFake() (*spectest.Fake, *codec, *codec) {
	f := spectest.NewFake(Spec(), Name)
	a, b := &codec{volume: 0.4, hasVol: true}, &codec{}
	f.RoomsRead = managing{by: map[string]*codec{"dev-a": a, "dev-b": b}}
	return f, a, b
}

func commandRoute(t *testing.T, f *spectest.Fake, match, id, body string) spec.HTTPResponse {
	t.Helper()
	var parsed map[string]any
	_ = json.Unmarshal([]byte(body), &parsed)
	return route(t, match).Handle(f, spec.HTTPRequest{Params: map[string]string{"id": id}, Body: parsed, Raw: []byte(body)})
}

// A reboot asked of the platform reaches the component it names, once, and the
// platform answers ok.
func TestARebootReachesTheComponentItNames(t *testing.T) {
	f, a, b := managedFake()
	res := commandRoute(t, f, "POST /api/devices/{id}/reboot", "dev-a", "{}")
	if res.Status != 0 || !strings.Contains(string(res.Body.([]byte)), `"ok": true`) {
		t.Fatalf("reboot: %d %s", res.Status, res.Body)
	}
	if a.reboots != 1 || b.reboots != 0 {
		t.Errorf("reboots: a %d, b %d", a.reboots, b.reboots)
	}
}

// An id the platform does not list, one it lists but cannot reach, and one the
// component refuses are each a refusal that says so and changes nothing.
func TestARebootOfWhatItCannotReachIsRefused(t *testing.T) {
	f, a, _ := managedFake()
	for id, want := range map[string]int{"dev-zz": 404, "dev-c": 409} {
		res := commandRoute(t, f, "POST /api/devices/{id}/reboot", id, "{}")
		if res.Status != want {
			t.Errorf("reboot %s: %d %s, want %d", id, res.Status, res.Body, want)
		}
	}
	a.failing = true
	if res := commandRoute(t, f, "POST /api/devices/{id}/reboot", "dev-a", "{}"); res.Status != 409 {
		t.Errorf("a component that refuses: %d %s", res.Status, res.Body)
	}
	if a.reboots != 0 {
		t.Errorf("a refused reboot counted: %d", a.reboots)
	}
}

// A volume set in percent reaches the component as a ratio, and the answer is
// the volume the component now holds, in percent.
func TestAVolumeIsSetInPercentAndAnsweredWithTheOneHeld(t *testing.T) {
	f, a, _ := managedFake()
	res := commandRoute(t, f, "POST /api/devices/{id}/volume", "dev-a", `{"volume": 65}`)
	var got struct {
		OK     bool    `json:"ok"`
		Volume float64 `json:"volume"`
	}
	if err := json.Unmarshal(res.Body.([]byte), &got); err != nil || res.Status != 0 || !got.OK || got.Volume != 65 {
		t.Fatalf("set 65: %d %s (%v)", res.Status, res.Body, err)
	}
	if a.volume != 0.65 {
		t.Errorf("the component holds %v, want 0.65", a.volume)
	}
}

// What is not a volume, or has none to set, is refused with nothing written.
func TestAVolumeThatCannotBeSetIsRefused(t *testing.T) {
	f, a, _ := managedFake()
	for _, tc := range []struct {
		id, body string
		want     int
	}{
		{"dev-a", `{"volume": 101}`, 400},
		{"dev-a", `{"volume": -1}`, 400},
		{"dev-a", `{"volume": "loud"}`, 400},
		{"dev-a", `{}`, 400},
		{"dev-b", `{"volume": 10}`, 409}, // a bar with no volume
		{"dev-c", `{"volume": 10}`, 409}, // nobody serves it
		{"dev-zz", `{"volume": 10}`, 404},
	} {
		if res := commandRoute(t, f, "POST /api/devices/{id}/volume", tc.id, tc.body); res.Status != tc.want {
			t.Errorf("%s %s: %d %s, want %d", tc.id, tc.body, res.Status, res.Body, tc.want)
		}
	}
	if a.volume != 0.4 {
		t.Errorf("a refused set moved the volume to %v", a.volume)
	}
}

// The volumes list names each component the platform can read a volume of, in
// id order, by the id it knows it by, in percent, and no other.
func TestTheVolumesListNamesOnlyWhatHasAVolume(t *testing.T) {
	f, a, _ := managedFake()
	a.volume = 0.725
	res := route(t, "GET /api/devices/volumes").Handle(f, spec.HTTPRequest{Query: map[string]string{}})
	var doc struct {
		Volumes []struct {
			ID     string  `json:"device_id"`
			Volume float64 `json:"volume"`
		} `json:"volumes"`
		PageSize int `json:"page_size"`
	}
	if err := json.Unmarshal(res.Body.([]byte), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Volumes) != 1 || doc.Volumes[0].ID != "dev-a" || doc.Volumes[0].Volume != 72.5 || doc.PageSize != 1 {
		t.Errorf("volumes = %+v", doc)
	}
}

// The left_out fault makes the platform stop listing a component it still has:
// the list drops it, and the platform still reboots it (#3633).
func TestTheManagedListLeavesOutWhatTheFaultNames(t *testing.T) {
	f, _, _ := managedFake()
	list := func() []string {
		res := route(t, "GET /api/devices").Handle(f, spec.HTTPRequest{Query: map[string]string{}})
		var doc struct {
			Managed []struct {
				ID string `json:"device_id"`
			} `json:"devices"`
		}
		if err := json.Unmarshal(res.Body.([]byte), &doc); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, m := range doc.Managed {
			ids = append(ids, m.ID)
		}
		return ids
	}
	if got := strings.Join(list(), " "); got != "dev-a dev-b dev-c zd-spare-bar" {
		t.Fatalf("the list = %q, want all three and the spare bar", got)
	}
	if res := route(t, "POST /api/devices/left-out").Handle(f, spec.HTTPRequest{Body: map[string]any{"devices": "dev-c"}}); res.Status != 0 {
		t.Fatalf("the fault route answered %d", res.Status)
	}
	if got := strings.Join(list(), " "); got != "dev-a dev-b zd-spare-bar" {
		t.Errorf("with dev-c left out the list = %q, want dev-a dev-b and the spare bar", got)
	}
}

func TestTheLeftOutFaultIsLiftedByAnEmptyList(t *testing.T) {
	f, _, _ := managedFake()
	set := func(ids string) {
		t.Helper()
		if res := route(t, "POST /api/devices/left-out").Handle(f, spec.HTTPRequest{Body: map[string]any{"devices": ids}}); res.Status != 0 {
			t.Fatalf("the fault route answered %d", res.Status)
		}
	}
	set("dev-a")
	set("")
	if got := spec.String(f, pathLeftOut); got != "" {
		t.Errorf("the fault holds %q after an empty list, want it lifted", got)
	}
}

// A component left out is left out of every list, the volumes too: a record
// the platform still reports in another list would never read as missing.
func TestTheLeftOutFaultLeavesTheComponentOutOfTheVolumesToo(t *testing.T) {
	f, a, _ := managedFake()
	a.volume = 0.5
	if res := route(t, "POST /api/devices/left-out").Handle(f, spec.HTTPRequest{Body: map[string]any{"devices": "dev-a"}}); res.Status != 0 {
		t.Fatalf("the fault route answered %d", res.Status)
	}
	res := route(t, "GET /api/devices/volumes").Handle(f, spec.HTTPRequest{Query: map[string]string{}})
	var doc struct {
		Volumes []struct{} `json:"volumes"`
	}
	if err := json.Unmarshal(res.Body.([]byte), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Volumes) != 0 {
		t.Errorf("the volumes still list %d components, want none", len(doc.Volumes))
	}
}

// A room left out is in no list the account serves and in no digest it posts, so
// its record reads as missing (#3756). The platform still has it, and an empty
// list brings it back.
func TestTheRoomsListLeavesOutWhatTheFaultNames(t *testing.T) {
	f, _, _ := managedFake()
	leave := func(rooms any) int {
		return route(t, "POST /api/rooms/left-out").Handle(f, spec.HTTPRequest{Body: map[string]any{"rooms": rooms}}).Status
	}
	names := func() (n int) {
		t.Helper()
		for _, match := range []string{"GET /api/rooms", "GET /api/metrics/rooms"} {
			if strings.Contains(string(route(t, match).Handle(f, spec.HTTPRequest{Query: map[string]string{}}).Body.([]byte)), "zr-huddle-north") {
				n++
			}
		}
		if strings.Contains(reportBody(f, 1), "zr-huddle-north") {
			n++
		}
		return n
	}
	if n := names(); n != 3 {
		t.Fatalf("%d of the two lists and the digest name the room at first", n)
	}
	if s := leave("zr-huddle-north"); s != 0 {
		t.Fatalf("the fault route answered %d", s)
	}
	if n := names(); n != 0 {
		t.Errorf("%d of the two lists and the digest name a room left out", n)
	}
	if rooms, _ := f.Read(pathRooms).(map[string]any); rooms["zr-huddle-north"] == nil {
		t.Error("the platform lost the room it no longer lists")
	}
	if s := leave([]any{"zr-huddle-north"}); s == 0 {
		t.Error("a list of rooms, where text is wanted, is taken")
	}
	leave("")
	if n := names(); n != 3 {
		t.Errorf("%d of the two lists and the digest name the room once it is back", n)
	}
}
