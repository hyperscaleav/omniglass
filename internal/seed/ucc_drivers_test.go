package seed

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// shippedSpec is a seeded driver's spec, parsed as the write path parses it.
func shippedSpec(t *testing.T, id string) *driver.Spec {
	t.Helper()
	sp, err := ShippedDriverSpec(id)
	if err != nil {
		t.Fatal(err)
	}
	return sp
}

// bake carries a function whole with each emit's lane, as attach does.
func bake(fn string, records string, id *driver.IdentitySpec, emits []driver.Emit) *driver.BakedFunction {
	lanes := map[string]string{"participant-count": driver.LaneMetric, "call-started": driver.LaneEvent, "call-ended": driver.LaneEvent, "room-issue": driver.LaneEvent}
	b := &driver.BakedFunction{Driver: "test", Function: fn, Records: records, Identity: id}
	for _, e := range emits {
		name, instance, _ := driver.SplitEmitName(e.Name)
		lane := lanes[name]
		if lane == "" {
			lane = driver.LaneProperty
		}
		b.Emits = append(b.Emits, driver.BakedEmit{Name: name, Instance: instance, Lane: lane, Extract: e.Extract, Transform: e.Transform, Message: e.Message, Attributes: e.Attributes})
	}
	return b
}

// pollNamed is a shipped driver's poll by name.
func pollNamed(t *testing.T, id, name string) driver.Poll {
	t.Helper()
	for _, p := range shippedSpec(t, id).Polls {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("%s has no poll %s", id, name)
	return driver.Poll{}
}

// platformGet is what the simulated UCC platform answers at path.
func platformGet(t *testing.T, path string) []byte {
	t.Helper()
	e := shipped.Engine(t)
	if err := e.LoadComponents([]sim.ComponentSnapshot{{ComponentID: "p", Hostname: "p", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-UCC-Token", "ucc-lab-token")
	e.Components()[0].ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body)
	}
	return rec.Body.Bytes()
}

// TestTheShippedUCCDriversReadThePlatform pins the shipped drivers to what
// the simulated UCC platform actually answers (#1282): ucc-rooms reads its
// room list as one identified record per room, each a call state the
// catalog admits and a numeric participant count, and ucc-webhook's
// batched-report listener reads every room of a report the same way.
func TestTheShippedUCCDriversReadThePlatform(t *testing.T) {
	e := shipped.Engine(t)
	if err := e.LoadComponents([]sim.ComponentSnapshot{{ComponentID: "p", Hostname: "p", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/rooms", bytes.NewBuffer(nil))
	req.Header.Set("X-UCC-Token", "ucc-lab-token")
	e.Components()[0].ServeHTTP(rec, req)
	body := rec.Body.Bytes()

	check := func(what string, fn *driver.BakedFunction, p driver.Payload) {
		t.Helper()
		got, faults := fn.Interpret(p, time.Now())
		if len(faults) > 0 {
			t.Fatalf("%s faulted: %v", what, faults)
		}
		rooms := map[string]bool{}
		for _, s := range got {
			if s.Identity == nil || s.Identity.Key != "ucc-room-id" {
				t.Fatalf("%s: a sample with no ucc-room-id identity: %+v", what, s)
			}
			rooms[s.Identity.Value] = true
			if s.Name == "call-state" && s.Text != "active" && s.Text != "idle" {
				t.Errorf("%s: call-state %q is outside the catalog's enum", what, s.Text)
			}
			if s.Name == "room-status" && s.Text != "available" && s.Text != "in-meeting" && s.Text != "offline" {
				t.Errorf("%s: room-status %q is outside the catalog's enum", what, s.Text)
			}
		}
		if len(rooms) != 5 || !rooms["zr-huddle-north"] || !rooms["zr-boardroom-b"] {
			t.Errorf("%s read rooms %v, want the platform's five", what, rooms)
		}
	}

	poll := shippedSpec(t, "ucc-rooms").Polls[0]
	check("ucc-rooms", bake(poll.Name, poll.Records, poll.Identity, poll.Emits), driver.HTTPPayload(body, &poll.Request))

	var rooms struct {
		Rooms []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"rooms"`
	}
	if err := json.Unmarshal(body, &rooms); err != nil {
		t.Fatal(err)
	}
	type rec2 struct {
		RoomID string `json:"room_id"`
		State  string `json:"state"`
	}
	report := struct {
		Event string `json:"event"`
		Rooms []rec2 `json:"rooms"`
	}{Event: "rooms.state"}
	for _, r := range rooms.Rooms {
		// The batched report speaks in the call vocabulary, not the list's.
		report.Rooms = append(report.Rooms, rec2{r.ID, map[string]string{"InMeeting": "in-call", "Available": "idle", "Offline": "idle"}[r.Status]})
	}
	post, _ := json.Marshal(report)
	for _, l := range shippedSpec(t, "ucc-webhook").Listeners {
		if l.Name == "rooms-state" {
			check("ucc-webhook rooms-state", bake(l.Name, l.Records, l.Identity, l.Emits), driver.HTTPPayload(post, nil))
			return
		}
	}
	t.Fatal("ucc-webhook has no rooms-state listener")
}

// TestTheShippedRoomListDeclaresTokenPaging pins ucc-rooms to the platform's
// paging (#2789): its rule names the platform's own cursor field and
// parameter, and the platform answers a page_size and hands back the
// next_page_token of the room that opens the next page, empty on the last.
func TestTheShippedRoomListDeclaresTokenPaging(t *testing.T) {
	pg := shippedSpec(t, "ucc-rooms").Polls[0].Request.Paginate
	if pg == nil || pg.Style != driver.PageCursor || pg.CursorFrom != "next_page_token" || pg.CursorParam != "next_page_token" || pg.SizeParam != "page_size" {
		t.Fatalf("ucc-rooms paginate = %+v", pg)
	}
	e := shipped.Engine(t)
	if err := e.LoadComponents([]sim.ComponentSnapshot{{ComponentID: "p", Hostname: "p", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	token := ""
	for pages := 0; pages < 10; pages++ {
		target := "/api/rooms?page_size=2"
		if token != "" {
			target += "&next_page_token=" + token
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("X-UCC-Token", "ucc-lab-token")
		e.Components()[0].ServeHTTP(rec, req)
		var page struct {
			Rooms []struct {
				ID string `json:"id"`
			} `json:"rooms"`
			Next string `json:"next_page_token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("%s: %v\n%s", target, err, rec.Body)
		}
		for _, r := range page.Rooms {
			ids = append(ids, r.ID)
		}
		if token = page.Next; token == "" {
			break
		}
	}
	if len(ids) != 5 {
		t.Errorf("paged rooms %v, want the five, each once", ids)
	}
}

// TestTheShippedDriverReadsThePlatformsDevices pins ucc-rooms's devices poll to
// what the platform answers at /api/devices (#2790, #2865): one identified record
// per managed device, by the platform's device id, its status number read as a
// platform state the catalog admits, its model, manufacturer and app version; and
// its paging rule names the platform's own cursor.
func TestTheShippedDriverReadsThePlatformsDevices(t *testing.T) {
	sp := shippedSpec(t, "ucc-rooms")
	if len(sp.Polls) != 3 || sp.Polls[0].Name != "rooms" || sp.Polls[1].Name != "dashboard" || sp.Polls[2].Name != "devices" {
		t.Fatalf("ucc-rooms polls = %d, want its rooms, its dashboard and its devices", len(sp.Polls))
	}
	poll := pollNamed(t, "ucc-rooms", "devices")
	if pg := poll.Request.Paginate; pg == nil || pg.Style != driver.PageCursor || pg.CursorFrom != "next_page_token" || pg.CursorParam != "next_page_token" || pg.SizeParam != "page_size" {
		t.Fatalf("the devices poll paginate = %+v", pg)
	}
	fn := bake(poll.Name, poll.Records, poll.Identity, poll.Emits)
	got, faults := fn.Interpret(driver.HTTPPayload(platformGet(t, "/api/devices"), &poll.Request), time.Now())
	if len(faults) > 0 {
		t.Fatalf("the devices poll faulted: %v", faults)
	}
	read := map[string]map[string]string{}
	for _, s := range got {
		if s.Identity == nil || s.Identity.Key != "ucc-device-id" {
			t.Fatalf("a sample with no ucc-device-id identity: %+v", s)
		}
		if read[s.Name] == nil {
			read[s.Name] = map[string]string{}
		}
		read[s.Name][s.Identity.Value] = s.Text
	}
	if st := read["platform-state"]; len(st) != 2 || st["zd-spare-bar"] != "online" || st["zd-annex-codec"] != "offline" {
		t.Errorf("platform-state = %v, want the platform's two held devices", st)
	}
	for _, name := range []string{"model-number", "manufacturer", "software-version"} {
		if len(read[name]) != 2 {
			t.Errorf("%s read %v, want a value for each device", name, read[name])
		}
	}
	if read["software-version"]["zd-spare-bar"] != "2.6.1" {
		t.Errorf("software-version = %v, want the app version the platform lists", read["software-version"])
	}
}

// TestTheShippedDriverReadsThePlatformsDashboard pins ucc-rooms's dashboard poll
// (#2865): every room carries a health, its first issue, each selected
// peripheral's name and whether it is connected, and the meeting it
// holds, each fanned out by its room id.
func TestTheShippedDriverReadsThePlatformsDashboard(t *testing.T) {
	poll := pollNamed(t, "ucc-rooms", "dashboard")
	if pg := poll.Request.Paginate; pg == nil || pg.CursorFrom != "next_page_token" || poll.Records != "rooms" {
		t.Fatalf("the dashboard poll = %+v", poll)
	}
	fn := bake(poll.Name, poll.Records, poll.Identity, poll.Emits)
	got, faults := fn.Interpret(driver.HTTPPayload(platformGet(t, "/api/metrics/rooms?page_size=300"), &poll.Request), time.Now())
	if len(faults) > 0 {
		t.Fatalf("the dashboard poll faulted: %v", faults)
	}
	byRoom := map[string]map[string]string{}
	for _, s := range got {
		if s.Identity == nil || s.Identity.Key != "ucc-room-id" {
			t.Fatalf("a sample with no ucc-room-id identity: %+v", s)
		}
		key := s.Name
		if s.Instance != "" {
			key += "[" + s.Instance + "]"
		}
		if byRoom[s.Identity.Value] == nil {
			byRoom[s.Identity.Value] = map[string]string{}
		}
		byRoom[s.Identity.Value][key] = s.Text
	}
	if len(byRoom) != 5 {
		t.Fatalf("the dashboard read rooms %v, want the platform's five", byRoom)
	}
	for room, v := range byRoom {
		for _, key := range []string{"platform-health", "platform-issue", "camera-name", "microphone-name", "speaker-name",
			"camera-connection", "microphone-connection", "speaker-connection", "meeting-topic", "meeting-host"} {
			if _, ok := v[key]; !ok {
				t.Errorf("%s carries no %s: %v", room, key, v)
			}
		}
		for _, p := range []string{"camera", "microphone", "speaker"} {
			if st := v[p+"-connection"]; st != "connected" {
				t.Errorf("%s reads its %s %q with nothing unplugged", room, p, st)
			}
		}
	}
	if b := byRoom["zr-boardroom-b"]; b["camera-name"] != "Spare video bar" || b["platform-health"] != "healthy" {
		t.Errorf("zr-boardroom-b reads %v, want its bar's camera and healthy", b)
	}
}

// TestTheShippedDashboardReadsIssuesAndDisconnections drives the shipped dashboard
// poll's regexes over a room the platform lists issues for (#2865 review): the
// first issue reads as the room's issue, a listed camera disconnection reads the
// camera disconnected, and a microphone the list does not name reads connected.
func TestTheShippedDashboardReadsIssuesAndDisconnections(t *testing.T) {
	poll := pollNamed(t, "ucc-rooms", "dashboard")
	fn := bake(poll.Name, poll.Records, poll.Identity, poll.Emits)
	body := []byte(`{"rooms":[{"id":"r","health":"warning","issues":["Room Controller disconnected","Selected camera has disconnected"],` +
		`"camera":"c","microphone":"m","speaker":"s","live_meeting":{"participants":0,"topic":"","host":""}}],"next_page_token":""}`)
	got, faults := fn.Interpret(driver.HTTPPayload(body, &poll.Request), time.Now())
	if len(faults) > 0 {
		t.Fatalf("faults %v", faults)
	}
	read := map[string]string{}
	for _, s := range got {
		read[s.Name] = s.Text
	}
	if read["platform-issue"] != "Room Controller disconnected" || read["camera-connection"] != "disconnected" ||
		read["microphone-connection"] != "connected" || read["speaker-connection"] != "connected" || read["platform-health"] != "warning" {
		t.Errorf("read %v", read)
	}
}

// TestTheShippedWebhookReadsARoomIssue pins ucc-webhook's room-issue listener to
// the reference's alert shape (#2865), read from the reference fixture itself: the
// room by payload.object.id, the issue as the message, its kind and component as
// words.
func TestTheShippedWebhookReadsARoomIssue(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "sim", "component", "uccplatform", "reference", "webhook-room-alert.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	obj := doc["payload"].(map[string]any)["object"].(map[string]any)
	obj["id"], obj["issue"], obj["alert_kind"], obj["component"] = "hq-r1", "Room Controller disconnected", 1, 2
	post, _ := json.Marshal(doc)
	for _, l := range shippedSpec(t, "ucc-webhook").Listeners {
		if l.Name != "room-issue" {
			continue
		}
		got, faults := bake(l.Name, l.Records, l.Identity, l.Emits).Interpret(driver.HTTPPayload(post, nil), time.Now())
		if len(faults) > 0 || len(got) != 1 {
			t.Fatalf("room-issue read %+v, faults %v", got, faults)
		}
		e := got[0]
		var attrs map[string]any
		_ = json.Unmarshal(e.Attributes, &attrs)
		if e.Identity == nil || e.Identity.Value != "hq-r1" || e.Name != "room-issue" || e.Text != "Room Controller disconnected" ||
			attrs["kind"] != "triggered" || attrs["component"] != "controller" {
			t.Errorf("room-issue = %+v, attributes %v", e, attrs)
		}
		return
	}
	t.Fatal("ucc-webhook has no room-issue listener")
}
