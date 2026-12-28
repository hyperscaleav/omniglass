package component

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// bar is the Kestrel VRoom as its profile gives it (kestrel-bar.yaml).
func bar(t *testing.T) spec.Spec { return profileOf(t, "kestrel-bar") }

// The state paths these tests read and write. The ones under status.sim are the
// call block's own notes.
const (
	pathActive       = "status.call.active"
	pathCallID       = "status.call.id"
	pathParticipants = "status.call.participants"
	pathVolume       = "status.audio.volume"
	pathSpeaker      = "status.audio.speaker_level"
	pathMute         = "status.audio.mic_mute"
	pathMic          = "status.audio.mic_level_db"
	pathCamera       = "status.video.camera_on"
	pathLoss         = "status.media.packet_loss"
	pathJitter       = "status.media.jitter_ms"
	pathPower        = "status.device.power"
	pathDialed       = "status.sim.dialed"
	pathDialLength   = "status.sim.dial_length"
	pathDialTicks    = "status.sim.dial_ticks"
	pathHungup       = "status.sim.hungup"
	pathStartAt      = "status.sim.start_at"
	pathEndAt        = "status.sim.end_at"
	pathPlanAt       = "status.sim.plan_at"
)

// A corporate place's building and room names already carry their parents
// (hq, hq-tower, hq-tower-4-01), so the video bar's sign-in must name each
// place once, not "room-hq-hq-tower-hq-tower-4-01" (#2843).
func TestTheBarsSigninNamesEachPlaceOnce(t *testing.T) {
	state := wire.ExpandIdentityTokens(bar(t).State, "hq", "hq-tower", "hq-tower-4-01", nil)
	app := state["status"].(map[string]any)["app"].(map[string]any)
	got, _ := app["ucc_signin"].(string)
	if want := "room-hq-tower-4-01@shinra.lan"; got != want {
		t.Fatalf("ucc_signin = %q, want %q", got, want)
	}
	for _, part := range []string{"hq", "hq-tower", "hq-tower-4-01"} {
		if n := strings.Count(got, part); n != 1 {
			t.Errorf("%q appears %d times in %q, want once", part, n, got)
		}
	}
}

func barOf(t *testing.T) *spectest.Fake { return spectest.NewFake(bar(t), "kestrel-vroom") }

func ask(t *testing.T, f *spectest.Fake, match string, body map[string]any) spec.HTTPResponse {
	t.Helper()
	for _, r := range f.Spec.HTTP {
		if r.Match == match {
			return r.Handle(f, spec.HTTPRequest{Body: body})
		}
	}
	t.Fatalf("no route %s", match)
	return spec.HTTPResponse{}
}

func tick(t *testing.T, name string) spec.Tick {
	t.Helper()
	for _, tk := range bar(t).Ticks {
		if tk.Name == name {
			return tk
		}
	}
	t.Fatalf("no tick %s", name)
	return spec.Tick{}
}

// run is one turn of a tick as the engine takes it: its changes written, then
// its events reported.
func run(f *spectest.Fake, tk spec.Tick, c spec.TickContext) {
	for _, ch := range tk.Run(f, c) {
		_ = f.Write(ch.Path, ch.Value)
	}
	if tk.Emit != nil {
		for _, e := range tk.Emit(f, c) {
			f.Publish(e)
		}
	}
}

// barPage is the bar's web page.
func barPage(t *testing.T, f *spectest.Fake) string {
	t.Helper()
	res := ask(t, f, "GET /", nil)
	page, _ := res.Body.([]byte)
	if res.Status > 200 || len(page) == 0 {
		t.Fatalf("GET / answered %d with %T", res.Status, res.Body)
	}
	return string(page)
}

func events(f *spectest.Fake) []string {
	var out []string
	for _, e := range f.Events {
		out = append(out, e.Name+" "+e.Data)
	}
	return out
}

func TestTheBarIsAProductThatReportsItself(t *testing.T) {
	cat, err := spec.NewCatalog(bar(t))
	if err != nil {
		t.Fatal(err)
	}
	res, ok := cat.ForProduct("kestrel-vroom")
	if !ok || res.Definition.ID() != "kestrel-bar" || res.Identity.Model != "VRoom" || res.Identity.ComponentType != "video-codec" {
		t.Fatalf("it resolves to %+v %+v", res.Definition, res.Identity)
	}
	var doc struct {
		Model, Firmware string
		Revision        string `json:"hardware_revision"`
	}
	if err := json.Unmarshal(ask(t, barOf(t), "GET /api/system", nil).Body.([]byte), &doc); err != nil || doc.Model != "VRoom" || doc.Firmware != "2.7.3" || doc.Revision != "B2" {
		t.Errorf("system = %+v (%v)", doc, err)
	}
}

// The log route is the private-API teaching point: listed as private, and what
// the page's script fetches.
func TestTheBarsLogRouteIsPrivateAndItsPageFetchesIt(t *testing.T) {
	for _, r := range bar(t).HTTP {
		if got, want := r.Private, r.Match == "GET /api/logs"; got != want {
			t.Errorf("%s: private %v, want %v", r.Match, got, want)
		}
	}
	if !strings.Contains(barPage(t, barOf(t)), "fetch(apiURL('/api/logs'))") {
		t.Error("the dashboard's script no longer fetches the private log route")
	}
}

// The app, status and log documents hold what the state holds, each value under
// its own name and of its own kind.
func TestTheBarsDocumentsHoldItsState(t *testing.T) {
	f := barOf(t)
	doc := func(match string) map[string]any {
		var out map[string]any
		if err := json.Unmarshal(ask(t, f, match, nil).Body.([]byte), &out); err != nil {
			t.Fatalf("%s: %v", match, err)
		}
		return out
	}
	app := map[string]any{"mode": "ucc", "ucc_signin": "room-{room}@shinra.lan", "touch_pair": "{room-component:newtron-panel-7}", "local_presentation": false}
	if got := doc("GET /api/app"); !reflect.DeepEqual(got, app) {
		t.Errorf("app band = %v", got)
	}
	want := map[string]any{
		"device": map[string]any{"power": "on", "uptime": 0.0, "model": "VRoom", "serial": "", "firmware": "2.7.3", "cpu_load": 14.0, "temperature": 44.0, "fan_rpm": 2400.0, "memory_used": 0.42},
		"app":    app,
		"call":   map[string]any{"active": false, "participants": 0.0},
		"audio":  map[string]any{"volume": 50.0, "mic_mute": false, "speaker_level": 50.0, "mic_level_db": -60.0},
		"video":  map[string]any{"camera_on": true, "resolution": "3840x2160", "people_count": 0.0},
		"media":  map[string]any{"packet_loss": 0.0, "jitter_ms": 0.0, "bitrate_kbps": 0.0, "frame_rate": 0.0},
	}
	if got := doc("GET /api/status"); !reflect.DeepEqual(got, want) {
		t.Errorf("status = %v", got)
	}
	recent, _ := doc("GET /api/logs")["recent"].([]any)
	if len(recent) != 8 || !reflect.DeepEqual(recent, f.Read("status.logs.recent")) || !strings.Contains(fmt.Sprint(recent[0]), "UCC client signed in") {
		t.Errorf("logs = %v", recent)
	}
}

// Someone may hold a value from the simulation page, and a head count held at
// 2.6 is still a whole number of people.
func TestTheBarsCountsAreWholeWhateverIsHeld(t *testing.T) {
	f := barOf(t)
	_ = f.Write(pathParticipants, 2.6)
	_ = f.Write("status.video.people_count", 3.9)
	_ = f.Write("status.device.uptime", 61.5)
	_ = f.Write(pathVolume, 40.5)
	for match, want := range map[string][]string{
		"GET /api/status": {`"participants": 2`, `"people_count": 3`, `"uptime": 61`, `"volume": 40.5`},
		"GET /api/call":   {`"participants": 2`},
		"GET /api/system": {`"uptime": 61`},
	} {
		body := string(ask(t, f, match, nil).Body.([]byte))
		for _, w := range want {
			if !strings.Contains(body, w+",") && !strings.Contains(body, w+"\n") {
				t.Errorf("%s has no %s: %s", match, w, body)
			}
		}
	}
}

// A dial is checked against the patterns the profile held it to before anything
// is written, names every field it refuses, and reports the call it placed.
func TestABarsDialIsCheckedThenPlacedAndReported(t *testing.T) {
	f := barOf(t)
	res := ask(t, f, "POST /api/call/dial", map[string]any{"id": "bad id", "participants": "x"})
	want := `{"error":"validation failed","fields":[{"path":"status.call.id","value":"bad id","pattern":"^[A-Za-z0-9-]{1,32}$"},{"path":"status.call.participants","value":"x","pattern":"^([1-9]|[1-5][0-9]|6[0-4])$"}]}`
	if res.Status != 400 || string(res.Body.([]byte)) != want || len(f.Writes) != 0 || len(f.Events) != 0 {
		t.Fatalf("a bad dial: %d %s, %d writes, %d events", res.Status, res.Body, len(f.Writes), len(f.Events))
	}
	if res := ask(t, f, "POST /api/call/dial", map[string]any{"id": "c9001", "participants": float64(65)}); res.Status != 400 {
		t.Errorf("65 peers: %d", res.Status)
	}
	res = ask(t, f, "POST /api/call/dial", map[string]any{"id": "c9001", "participants": "3"})
	if res.Status != 0 || f.Read(pathCallID) != "c9001" || f.Read(pathParticipants) != int64(3) || f.Read(pathActive) != true || f.Read(pathDialed) != true {
		t.Fatalf("a dial: %d, id %v peers %v active %v dialed %v", res.Status, f.Read(pathCallID), f.Read(pathParticipants), f.Read(pathActive), f.Read(pathDialed))
	}
	got := events(f)
	if len(got) != 2 || got[0] != `call-started {"id":"c9001","participants":3}` ||
		got[1] != `log {"severity":"INFO","facility":"kvroom.call","text":"Call started (id=c9001, protocol=sip, peers=3, dialed)"}` {
		t.Errorf("events = %q", got)
	}
	// With no count the call is two.
	g := barOf(t)
	ask(t, g, "POST /api/call/dial", map[string]any{"id": "c9002"})
	if g.Read(pathParticipants) != int64(2) {
		t.Errorf("a dial with no count holds %v", g.Read(pathParticipants))
	}
}

func TestABarsHangUpEndsTheCallNowAndMarksIt(t *testing.T) {
	f := barOf(t)
	ask(t, f, "POST /api/call/dial", map[string]any{"id": "c9001"})
	f.Events = nil
	ask(t, f, "POST /api/call/disconnect", nil)
	for path, want := range map[string]any{pathActive: false, pathParticipants: 0, pathDialed: false, pathHungup: true, pathStartAt: 0, pathEndAt: 0, pathPlanAt: 0, pathDialTicks: 0} {
		if got := f.Read(path); got != want {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}
	if got := events(f); len(got) != 2 || got[0] != `call-ended {"id":"c9001"}` || !strings.Contains(got[1], "reason=local-hangup") {
		t.Errorf("events = %q", got)
	}
}

// The volume sets both the volume and the speaker level; a reboot restores both
// and the mute, and a factory reset the app too.
func TestTheBarsVolumeMovesTheSpeakerAndResetsRestoreTheDefaults(t *testing.T) {
	f := barOf(t)
	ask(t, f, "POST /api/audio/volume", map[string]any{"volume": float64(77)})
	ask(t, f, "POST /api/audio/mute", map[string]any{"mute": true})
	ask(t, f, "POST /api/video/camera", map[string]any{"camera_on": false})
	if f.Read(pathVolume) != int64(77) || f.Read(pathSpeaker) != int64(77) || f.Read(pathMute) != true || f.Read(pathCamera) != false {
		t.Fatalf("volume %v speaker %v mute %v camera %v", f.Read(pathVolume), f.Read(pathSpeaker), f.Read(pathMute), f.Read(pathCamera))
	}
	ask(t, f, "POST /api/admin/reboot", nil)
	if spec.Int(f, pathVolume) != 50 || f.Read(pathMute) != false || f.Read(pathCamera) != false {
		t.Errorf("after a reboot: volume %v mute %v camera %v", f.Read(pathVolume), f.Read(pathMute), f.Read(pathCamera))
	}
	ask(t, f, "POST /api/admin/factory-reset", nil)
	if f.Read(pathCamera) != true {
		t.Errorf("after a factory reset the camera is %v", f.Read(pathCamera))
	}
}

// With no calendar the bar keeps its own schedule: it plans a slot, and when a
// dialed call has run its length the call ends, reported as the profile's feed
// did.
func TestABarsDialedCallEndsAfterItsLengthAndSaysSo(t *testing.T) {
	f := barOf(t)
	cycle, rng := tick(t, "call_cycle"), behave.NewSource("bar")
	ctx := spec.TickContext{Room: spectest.IdleRoom(), Now: f.Clock, Rand: rng}
	_ = f.Write(pathDialLength, 3)
	ask(t, f, "POST /api/call/dial", map[string]any{"id": "c9001", "participants": float64(2)})
	f.Events = nil
	for i := 0; i < 10 && f.Read(pathActive) == true; i++ {
		run(f, cycle, ctx)
	}
	if f.Read(pathActive) != false || f.Read(pathDialed) != false {
		t.Fatalf("the dialed call did not end: active %v dialed %v", f.Read(pathActive), f.Read(pathDialed))
	}
	var ended []string
	for _, e := range events(f) {
		if strings.HasPrefix(e, "call-ended ") {
			ended = append(ended, e)
		}
	}
	if len(ended) != 1 || !strings.HasPrefix(ended[0], `call-ended {"id":"c9001","participants":`) {
		t.Errorf("call-ended events = %q in %q", ended, events(f))
	}
}

// The uplink's lines are its transitions, written from the loss the tick left:
// degraded once as loss crosses 3%, recovered once it is back under 2%.
func TestTheBarsUplinkReportsItsTransitionsOnce(t *testing.T) {
	f := barOf(t)
	stats := tick(t, "media_stats")
	ctx := spec.TickContext{Room: spectest.IdleRoom(), Now: f.Clock, Rand: behave.NewSource("net")}
	_ = f.Write(pathActive, true)
	_ = f.Write(pathLoss, 0.05)
	var lines []string
	for i := 0; i < 200; i++ {
		f.Events = nil
		run(f, stats, ctx)
		for _, e := range f.Events {
			lines = append(lines, e.Data)
		}
		if i == 100 {
			_ = f.Write(pathActive, false)
		}
	}
	var degraded, recovered int
	for _, l := range lines {
		switch {
		case strings.Contains(l, `"severity":"WARN"`) && strings.Contains(l, "Uplink degraded: packet loss "):
			degraded++
		case strings.Contains(l, "Uplink recovered: loss "):
			recovered++
			if strings.Contains(l, "%!") {
				t.Errorf("a malformed line: %s", l)
			}
		}
	}
	if degraded == 0 || recovered == 0 || degraded > recovered+1 {
		t.Errorf("%d degraded and %d recovered lines: want each transition once", degraded, recovered)
	}
	// Idle, the media rests at zero and the room is quiet.
	if spec.Float(f, pathLoss) != 0 || spec.Float(f, pathJitter) != 0 || spec.Float(f, pathMic) != -60 {
		t.Errorf("idle media: loss %v jitter %v mic %v", spec.Float(f, pathLoss), spec.Float(f, pathJitter), spec.Float(f, pathMic))
	}
}

func TestTheStatusLineNamesTheBarsPowerCallAndLoad(t *testing.T) {
	f := barOf(t)
	run(f, tick(t, "status_log"), spec.TickContext{})
	want := `log {"severity":"INFO","facility":"kvroom.system","text":"Status: power=on, call=idle, cpu=14%, temp=44C, fan=2400rpm"}`
	if got := events(f); len(got) != 1 || got[0] != want {
		t.Errorf("status line = %q", got)
	}
}

// The page is the typed view: a bar in a call shows its hang-up and who is on,
// an idle one only that it is idle, and a stale text never reaches it.
func TestTheBarsPageShowsTheCallItIsIn(t *testing.T) {
	f := barOf(t)
	idle := barPage(t, f)
	if strings.Contains(idle, "End call") || !strings.Contains(idle, `<span class="pill idle">idle</span>`) {
		t.Fatalf("idle page: %s", idle)
	}
	ask(t, f, "POST /api/call/dial", map[string]any{"id": "c9001", "participants": float64(4)})
	page := barPage(t, f)
	if !strings.Contains(page, `id="hangup"`) || !strings.Contains(page, `<span class="k">participants</span><span class="v">4</span>`) {
		t.Fatalf("in-call page: %s", page)
	}
	if !strings.Contains(page, "<title>fake-kestrel-vroom, Kestrel VRoom</title>") || !strings.Contains(page, "// Browser carries the Basic auth credentials") {
		t.Error("the page lost its title or its script's comments")
	}
}

// The standby route lists the three power states as the quick set the console
// offers and refuses any other (the profile's enum-validated power route).
func TestTheBarsStandbyRouteOffersOnOffAndStandbyAndRefusesTheRest(t *testing.T) {
	for _, r := range bar(t).HTTP {
		if r.Match != "POST /api/system/standby" {
			continue
		}
		if len(r.Sets) != 1 || r.Sets[0].Path != pathPower || strings.Join(r.Sets[0].Values, ",") != "on,off,standby" {
			t.Fatalf("sets = %+v", r.Sets)
		}
		f := barOf(t)
		if res := r.Handle(f, spec.HTTPRequest{Body: map[string]any{"power": "asleep"}}); res.Status != 400 || len(f.Writes) != 0 {
			t.Fatalf("a power state it lacks: %d, %d writes", res.Status, len(f.Writes))
		}
		return
	}
	t.Fatal("no standby route")
}
