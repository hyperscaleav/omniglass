package sim

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// uccComponentWorld is a meeting platform account over a world of three rooms and
// the components in them: a bar, a codec, a controller and a display each, the
// display the one a meeting platform does not list. The ids are the world's.
func uccComponentWorld(t *testing.T, at *time.Time, problems ...calendar.ProblemSpec) (*Component, []world.Listing) {
	t.Helper()
	k := calTestKnobs()
	e := shippedEngine(t)
	cal := calendar.New(7, func(calendar.Room) (calendar.Knobs, bool) { return k, true })
	if len(problems) > 0 {
		cal = cal.WithProblems(func(r calendar.Room) []calendar.ProblemSpec {
			if r.Room == "r2" {
				return problems
			}
			return nil
		})
	}
	e.SetCalendar(cal)
	w := &world.World{Version: world.Version}
	site := world.Site{Name: "hq"}
	svc := world.Service{Name: "ucc-hq", Profile: "ucc-platform", Webhook: true}
	for _, n := range []string{"r1", "r2", "r3"} {
		sys := "hq-" + n
		r := world.Room{Name: n, Building: "tower", System: sys}
		for _, dv := range []struct{ slot, platform, fw string }{
			{"video-bar", "bar", "2.7.3"}, {"codec", "codec", "2.7.3"}, {"touch-control", "controller", "4.1.2"}, {"main-display", "", "9.9"},
		} {
			name := sys + "-" + dv.slot + "-1"
			r.Components = append(r.Components, world.Component{Name: name, Slot: dv.slot, ID: "dev-" + name, Product: dv.slot, Platform: dv.platform, Firmware: dv.fw})
		}
		site.Rooms = append(site.Rooms, r)
		svc.Covers = append(svc.Covers, world.Cover{System: sys, Site: "hq", Building: "tower", Room: n})
	}
	w.Sites, w.Services = []world.Site{site}, []world.Service{svc}
	e.SetWorld(w)
	if err := e.LoadComponents([]ComponentSnapshot{{ComponentID: "ucc-hq", Hostname: "ucc-hq", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	d := e.Components()[0]
	d.SetClock(func() time.Time { return *at })
	return d, w.Listed("ucc-hq")
}

// uccListed is one managed component of the management list, in the
// reference's shape (#2865).
type uccListed struct {
	ID         string `json:"device_id"`
	Name       string `json:"device_name"`
	Type       int    `json:"device_type"`
	State      int    `json:"device_status"`
	Firmware   string `json:"app_version"`
	RoomID     string `json:"room_id"`
	LastOnline string `json:"last_online"`
	Serial     string `json:"serial_number"`
	MAC        string `json:"mac_address"`
}

// The platform says the same serial number and MAC of a component as the
// component says of itself, whichever simulator serves it and whatever id the
// server gave it, so a driver can match the two (#3760).
func TestThePlatformSaysTheSerialNumberTheComponentSays(t *testing.T) {
	at := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	platform, _ := uccComponentWorld(t, &at)
	elsewhere := shippedEngine(t)
	elsewhere.SetWorld(platform.world())
	if err := elsewhere.LoadComponents([]ComponentSnapshot{
		{ComponentID: "01a2-a-server-id", Hostname: "hq-r1-video-bar-1", LoopbackIP: "127.0.0.9", ProfileName: "kestrel-bar", Version: 1},
		{ComponentID: "01a2-another", Hostname: "not-in-the-world", LoopbackIP: "127.0.0.10", ProfileName: "kestrel-bar", Version: 1},
	}); err != nil {
		t.Fatal(err)
	}
	bar := elsewhere.byHostname("hq-r1-video-bar-1")
	listed, _ := walkComponents(t, platform, 100)
	for _, l := range listed {
		if l.Name != "hq-r1-video-bar-1" {
			continue
		}
		if l.Serial == "" || l.Serial != bar.ReadPath("configuration.device.serial") || l.MAC != bar.ReadPath("status.network.ipv4.mac") {
			t.Errorf("the platform says %s %s, the bar %v %v", l.Serial, l.MAC, bar.ReadPath("configuration.device.serial"), bar.ReadPath("status.network.ipv4.mac"))
		}
		if other := elsewhere.byHostname("not-in-the-world").ReadPath("configuration.device.serial"); other == "" || other == l.Serial {
			t.Errorf("a component the world does not name says %v", other)
		}
		return
	}
	t.Fatal("the platform does not list the bar")
}

// Status is the component's status in words: online or offline.
func (l uccListed) Status() string { return map[int]string{1: "online", 0: "offline"}[l.State] }

// LastSeen is when the platform last heard from the component, unix seconds.
func (l uccListed) LastSeen() int64 {
	ts, err := time.Parse(time.RFC3339, l.LastOnline)
	if err != nil {
		return 0
	}
	return ts.Unix()
}

// walkComponents reads the component list a page of n at a time, following each
// answer's token to the last.
func walkComponents(t *testing.T, d *Component, n int) (out []uccListed, pages int) {
	t.Helper()
	token := ""
	for {
		var doc struct {
			Components    []uccListed `json:"devices"`
			NextPageToken string      `json:"next_page_token"`
		}
		path := fmt.Sprintf("/api/devices?page_size=%d", n)
		if token != "" {
			path += "&next_page_token=" + token
		}
		if err := json.Unmarshal(uccCall(t, d, http.MethodGet, path, ""), &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Components) > n {
			t.Fatalf("a page of %d holds %d devices", n, len(doc.Components))
		}
		out = append(out, doc.Components...)
		pages++
		if token = doc.NextPageToken; token == "" {
			return out, pages
		}
		if pages > 100 {
			t.Fatal("the device list never ends")
		}
	}
}

// The platform's component list is the world's (#2790): paged, every component of
// the rooms the account covers that a meeting platform manages appears once,
// in id order, carrying the world's id, name, room, kind and firmware, whatever
// the size of the page, and the dev fleet's fixture components are not listed
// beside them (#2932) but for the spare bar nobody added, in no room (#3760); a
// display, which a meeting platform does not list,
// appears nowhere.
func TestTheUCCPlatformListsTheWorldsComponentsPaged(t *testing.T) {
	at := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	d, listed := uccComponentWorld(t, &at)
	if len(listed) != 9 {
		t.Fatalf("the world lists %d devices, want 3 rooms of 3", len(listed))
	}
	for _, size := range []int{1, 2, 4, 11, 300} {
		got, pages := walkComponents(t, d, size)
		if want := (len(listed) + size) / size; pages != want {
			t.Errorf("page size %d took %d pages, want %d", size, pages, want)
		}
		if len(got) != len(listed)+1 {
			t.Fatalf("page size %d read %d devices, want the %d the world lists and the spare bar", size, len(got), len(listed))
		}
		byID := map[string]uccListed{}
		for i, g := range got {
			if _, dup := byID[g.ID]; dup {
				t.Fatalf("device %s is on two pages", g.ID)
			}
			byID[g.ID] = g
			if i > 0 && got[i-1].ID >= g.ID {
				t.Fatalf("devices out of id order: %s then %s", got[i-1].ID, g.ID)
			}
		}
		for _, l := range listed {
			g, ok := byID[l.ID]
			if !ok {
				t.Fatalf("page size %d never lists %s", size, l.ID)
			}
			if g.Name != l.Name || g.RoomID != l.System || g.Type != map[string]int{"bar": 0, "codec": 0, "controller": 1}[l.Type] || g.Firmware != l.Firmware || g.Status() != "online" || g.LastSeen() != at.Unix() {
				t.Errorf("%s reads %+v, want the world's %+v online, seen now", l.ID, g, l)
			}
		}
		if g, ok := byID["zd-spare-bar"]; !ok || g.RoomID != "" || g.Serial == "" {
			t.Errorf("the spare bar reads %+v, want it in no room with a serial number", g)
		}
		if _, ok := byID["dev-hq-r1-main-display-1"]; ok {
			t.Error("a display, which a meeting platform does not list, is on the list")
		}
		if _, ok := byID["zd-annex-codec"]; ok {
			t.Error("the dev fleet's fixture codec is listed beside the world's")
		}
	}
}

// A component the platform holds goes offline and online by the platform's own
// route, and each change posts device.status.changed naming the room and the
// component by id, signed as every post is; a participant's posts are the
// reference's envelope.
func TestTheUCCPlatformPostsAComponentStatusChange(t *testing.T) {
	at := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	d, _ := uccComponentWorld(t, &at)
	var c caught
	sub, _ := json.Marshal(map[string]string{"url": c.server(t).URL, "scheme": "hmac", "secret": "ucc-lab-signing-key"})
	uccCall(t, d, http.MethodPost, "/api/webhooks", string(sub))
	uccCall(t, d, http.MethodPost, "/api/devices/status", `{"device":"hq-spare-bar","room":"hq-new-room","status":"offline"}`)
	uccCall(t, d, http.MethodPost, "/api/rooms/participants/join", `{"room":"hq-walk-in","participants":4}`)
	uccCall(t, d, http.MethodPost, "/api/rooms/participants/leave", `{"room":"hq-walk-in","participants":2}`)
	posts := c.wait(t, 3)
	got := map[string]map[string]any{}
	for _, p := range posts {
		var b map[string]any
		if err := json.Unmarshal(p.Body, &b); err != nil {
			t.Fatalf("a post is not JSON: %v: %s", err, p.Body)
		}
		ev, _ := b["event"].(string)
		header, _, _ := readUCCPost(t, p)
		if header == "" || p.Header.Get("X-UCC-Signature") == "" {
			t.Errorf("post %s is unsigned or names no event", p.Body)
		}
		got[ev] = b
	}
	if b := got["device.status.changed"]; b["device_id"] != "hq-spare-bar" || b["room_id"] != "hq-new-room" || b["status"] != "offline" {
		t.Errorf("device post = %v", b)
	}
	// The participant posts are the reference's envelope (#2865): the room is
	// the meeting's host, and the participant is named, not counted.
	host := func(b map[string]any) any {
		p, _ := b["payload"].(map[string]any)
		o, _ := p["object"].(map[string]any)
		return o["host_id"]
	}
	if b := got["meeting.participant_joined"]; host(b) != "hq-walk-in" || b["room_id"] != nil {
		t.Errorf("joined post = %v", b)
	}
	if b := got["meeting.participant_left"]; host(b) != "hq-walk-in" || b["room_id"] != nil {
		t.Errorf("left post = %v", b)
	}
	// A route's `now` is the component's clock (#2800), the one pinned here.
	devs, _ := walkComponents(t, d, 300)
	for _, g := range devs {
		if g.ID == "hq-spare-bar" && (g.Status() != "offline" || g.LastSeen() != at.Unix()) {
			t.Errorf("the held bar reads %+v after going offline", g)
		}
	}
	if rooms := readRoomDocs(t, d); rooms["hq-walk-in"].Participants != 0 {
		t.Errorf("the room reads %d participants with no meeting held, want 0", rooms["hq-walk-in"].Participants)
	}
}

// #2769: a component a scripted problem has unplugged reads offline on the
// platform's components list for as long as the problem is on the calendar, last
// seen when it began, and its room reads offline when the dark component is its
// codec or its bar; a pinned or lossy problem, a problem on another role and a
// problem's own end change nothing of the sort. The reading is the calendar's,
// not the unplugged component's own state: the listed component is never served.
func TestAnUnpluggedComponentReadsOfflineOnThePlatform(t *testing.T) {
	open := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	problem := func(name, role string, imp calendar.Impairment) calendar.ProblemSpec {
		return calendar.ProblemSpec{Name: name, Cadence: "daily", At: "10:00", For: time.Hour,
			Scope: calendar.Scope{Rooms: []string{"hq-r2"}, Role: role}, Impairment: imp}
	}
	statuses := func(d *Component) (map[string]uccListed, map[string]string) {
		devs, _ := walkComponents(t, d, 50)
		byName := map[string]uccListed{}
		for _, g := range devs {
			byName[g.Name] = g
		}
		var rooms struct {
			Rooms []struct{ ID, Status string }
		}
		if err := json.Unmarshal(uccCall(t, d, http.MethodGet, "/api/rooms?page_size=50", ""), &rooms); err != nil {
			t.Fatal(err)
		}
		st := map[string]string{}
		for _, r := range rooms.Rooms {
			st[r.ID] = r.Status
		}
		return byName, st
	}
	at := open.Add(-time.Minute)
	d, _ := uccComponentWorld(t, &at,
		problem("codec-dark", "codec", calendar.Impairment{Unplugged: true}),
		problem("touch-slow", "touch-control", calendar.Impairment{LossPct: 40}))
	tick := func() { d.TickBehavior("rooms_calendar") }
	tick()
	devs, rooms := statuses(d)
	for _, n := range []string{"hq-r2-codec-1", "hq-r2-video-bar-1", "hq-r2-touch-control-1"} {
		if devs[n].Status() != "online" {
			t.Errorf("before the window, %s reads %q", n, devs[n].Status())
		}
	}
	if rooms["hq-r2"] == "Offline" {
		t.Error("the room reads offline before the window")
	}

	at = open.Add(5 * time.Minute)
	tick()
	devs, rooms = statuses(d)
	if g := devs["hq-r2-codec-1"]; g.Status() != "offline" || g.LastSeen() != open.Unix() {
		t.Errorf("the unplugged codec reads %q last seen %d, want offline since %d", g.Status(), g.LastSeen(), open.Unix())
	}
	for _, n := range []string{"hq-r2-video-bar-1", "hq-r2-touch-control-1", "hq-r1-codec-1", "hq-r3-codec-1"} {
		if devs[n].Status() != "online" {
			t.Errorf("during the window, %s reads %q: a lossy problem, another role or another room took it offline", n, devs[n].Status())
		}
	}
	if rooms["hq-r2"] != "Offline" || rooms["hq-r1"] == "Offline" || rooms["hq-r3"] == "Offline" {
		t.Errorf("rooms read %v, want only hq-r2 offline", rooms)
	}

	at = open.Add(time.Hour)
	tick()
	devs, rooms = statuses(d)
	if devs["hq-r2-codec-1"].Status() != "online" || rooms["hq-r2"] == "Offline" {
		t.Errorf("after the window the codec reads %q and the room %q", devs["hq-r2-codec-1"].Status(), rooms["hq-r2"])
	}
}

// #2799: the platform asks the arbiter, not the calendar alone, so a component an
// operator unplugged reads offline on its components list and takes its room's
// status with it, and plugging it back in clears both.
func TestAnOperatorsUnplugReadsOfflineOnThePlatform(t *testing.T) {
	at := time.Date(2026, 11, 26, 10, 5, 0, 0, time.UTC)
	d, _ := uccComponentWorld(t, &at)
	d.TickBehavior("rooms_calendar")
	arb := d.arbSrc()
	codec := NewComponent("dev-hq-r2-codec-1", "hq-r2-codec-1", net.IPv4(127, 0, 0, 2), "test-profile", 1, map[string]any{})
	arb.Set("operator", map[string]Want{codec.ComponentID: {Impairment: impair.Impairment{Unplugged: true}}})
	if _, errs := arb.Settle([]*Component{codec}); len(errs) != 0 {
		t.Fatal(errs)
	}
	d.TickBehavior("rooms_calendar")
	devs, _ := walkComponents(t, d, 50)
	status := map[string]string{}
	for _, g := range devs {
		status[g.Name] = g.Status()
	}
	if status["hq-r2-codec-1"] != "offline" || status["hq-r1-codec-1"] != "online" {
		t.Errorf("after the operator's unplug the codecs read %v", status)
	}
	if !d.roomOffline("hq-r2") || d.roomOffline("hq-r1") {
		t.Error("the unplugged codec did not take its room offline")
	}
	arb.Release("operator")
	if d.roomOffline("hq-r2") {
		t.Error("the room still reads offline after the operator plugged the codec back in")
	}
}

// The rename of the simulator's own words to component moved no wire key: the
// UCC platform's list is still {"devices": [...], "next_page_token": ...}, with
// the reference's item keys (#2860, #2865).
func TestTheUCCPlatformListKeepsItsWireKeys(t *testing.T) {
	at := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	d, _ := uccComponentWorld(t, &at)
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(uccCall(t, d, http.MethodGet, "/api/devices?page_size=1", ""), &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"devices", "next_page_token"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("the list lost its %q key: %v", key, doc)
		}
	}
	if _, ok := doc["components"]; ok {
		t.Error("the list grew a components key; the platform's wire says devices")
	}
	var items []map[string]any
	if err := json.Unmarshal(doc["devices"], &items); err != nil || len(items) == 0 {
		t.Fatalf("devices: %v, %v", items, err)
	}
	for _, key := range []string{"device_id", "device_name", "room_id", "device_type", "device_status", "app_version", "last_online", "serial_number", "mac_address"} {
		if _, ok := items[0][key]; !ok {
			t.Errorf("a listed device lost its %q key: %v", key, items[0])
		}
	}
}

// A room's list of managed components names each as the reference does (#2865):
// its product's manufacturer and model as the catalog holds them, the version it
// reports, and the address it answers on where this simulator serves it (empty
// where another does).
func TestARoomsManagedComponentsNameTheirModelAndAddress(t *testing.T) {
	at := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	e := shippedEngine(t)
	w := &world.World{Version: world.Version}
	r := world.Room{Name: "r1", Building: "tower", System: "hq-r1", Components: []world.Component{
		{Name: "hq-r1-bar", Slot: "video-bar", ID: "dev-bar", Product: "kestrel-vroom", Profile: "kestrel-bar", Platform: "bar", Firmware: "2.7.3"},
		{Name: "hq-r1-touch", Slot: "touch-control", ID: "dev-touch", Product: "unserved-panel", Platform: "controller", Firmware: "4.1.2"},
	}}
	w.Sites = []world.Site{{Name: "hq", Rooms: []world.Room{r}}}
	w.Services = []world.Service{{Name: "ucc-hq", Profile: "ucc-platform", Covers: []world.Cover{{System: "hq-r1", Site: "hq", Building: "tower", Room: "r1"}}}}
	e.SetWorld(w)
	if err := e.LoadComponents([]ComponentSnapshot{
		{ComponentID: "ucc-hq", Hostname: "ucc-hq", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1},
		{ComponentID: "dev-bar", Hostname: "hq-r1-bar", LoopbackIP: "127.0.0.7", ProfileName: "kestrel-bar", Product: "kestrel-vroom", Version: 1},
	}); err != nil {
		t.Fatal(err)
	}
	var d *Component
	for _, c := range e.Components() {
		if c.ComponentID == "ucc-hq" {
			d = c
		}
	}
	d.SetClock(func() time.Time { return at })
	d.TickBehavior("rooms_calendar")
	var doc struct {
		Components []struct {
			ID           string `json:"id"`
			Manufacturer string `json:"device_manufacturer"`
			Model        string `json:"device_model"`
			Version      string `json:"app_version"`
			IP           string `json:"ip_address"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(uccCall(t, d, http.MethodGet, "/api/rooms/hq-r1/devices", ""), &doc); err != nil || len(doc.Components) != 2 {
		t.Fatalf("devices = %+v (%v)", doc, err)
	}
	if b := doc.Components[0]; b.ID != "dev-bar" || b.Manufacturer != "Kestrel" || b.Model != "VRoom" || b.Version != "2.7.3" || b.IP != "127.0.0.7" {
		t.Errorf("the served bar reads %+v", b)
	}
	if p := doc.Components[1]; p.ID != "dev-touch" || p.Manufacturer != "" || p.IP != "" {
		t.Errorf("a component another simulator serves reads %+v", p)
	}
}
