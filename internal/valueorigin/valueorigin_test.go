package valueorigin_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

func spec(t *testing.T, raw string) *driver.Spec {
	t.Helper()
	s, err := driver.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	return s
}

const uccRooms = `{"version":1,"transport":"https","polls":[
 {"name":"rooms","schedule":{"every":"30s"},"request":{"path":"/api/rooms"},"emits":[{"name":"call-state","extract":{"jsonpath":"status"}},{"name":"participant-count","extract":{"jsonpath":"n"}}]},
 {"name":"devices","schedule":{"every":"30s"},"request":{"path":"/api/devices"},"emits":[{"name":"firmware","extract":{"jsonpath":"fw"}}]}]}`

const uccHook = `{"version":1,"transport":"webhook","listeners":[
 {"name":"meeting-started","match":{"header":{"name":"X","equals":"a"}},"emits":[{"name":"call-state","extract":{"jsonpath":"e"}}]},
 {"name":"meeting-ended","match":{"header":{"name":"X","equals":"b"}},"emits":[{"name":"call-state","extract":{"jsonpath":"e"}}]}]}`

func lookup(t *testing.T) valueorigin.Lookup {
	return valueorigin.Lookup{
		Endpoints: map[string]valueorigin.Endpoint{
			"https":   {Name: "https", Transport: "https", Driver: "ucc-rooms", Spec: spec(t, uccRooms)},
			"webhook": {Name: "webhook", Transport: "webhook", Driver: "ucc-webhook", Spec: spec(t, uccHook)},
			"snmp":    {Name: "snmp", Transport: "snmp"},
		},
		Observers: map[string]valueorigin.Observer{
			"Meeting Platform": {ID: "c-1", Name: "Meeting Platform", Endpoints: map[string]valueorigin.Endpoint{
				"https": {Name: "https", Transport: "https", Driver: "ucc-rooms", Spec: spec(t, uccRooms)},
			}},
		},
	}
}

func TestPolledNamesDriverPollAndEndpoint(t *testing.T) {
	o := lookup(t).Observed("participant-count", "https", "", writerclass.Collected)
	if o.Kind != valueorigin.KindPolled || o.Driver != "ucc-rooms" || len(o.Polls) != 1 || o.Polls[0] != "rooms" || o.Endpoint != "https" || o.ObservedBy != "" {
		t.Fatalf("polled own value: %+v", o)
	}
	if got, want := o.Summary(), "Read by ucc-rooms' rooms poll over https."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if got, want := o.Label(), "ucc-rooms, poll rooms"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
}

func TestFannedNamesTheObserver(t *testing.T) {
	o := lookup(t).Observed("participant-count", "Meeting Platform/https", "", writerclass.Collected)
	if o.Kind != valueorigin.KindPolled || o.ObservedBy != "Meeting Platform" || o.ObservedByID != "c-1" || o.Driver != "ucc-rooms" || o.Polls[0] != "rooms" || o.Endpoint != "https" {
		t.Fatalf("fanned value: %+v", o)
	}
	if got, want := o.Label(), "ucc-rooms, poll rooms, observed by Meeting Platform"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	if s := o.Summary(); !strings.Contains(s, "observed by Meeting Platform") || !strings.Contains(s, "rooms poll") {
		t.Errorf("summary = %q", s)
	}
}

func TestEveryFunctionThatEmitsTheKeyIsNamed(t *testing.T) {
	o := lookup(t).Observed("call-state", "webhook", "", writerclass.Collected)
	if o.Kind != valueorigin.KindListened || len(o.Listeners) != 2 {
		t.Fatalf("listened: %+v", o)
	}
	if got, want := o.Summary(), "Heard by ucc-webhook's meeting-started and meeting-ended listeners over webhook."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

func TestEndpointWithNoEmittingFunctionIsCollected(t *testing.T) {
	o := lookup(t).Observed("uptime", "snmp", "", writerclass.Collected)
	if o.Kind != valueorigin.KindCollected || o.Endpoint != "snmp" {
		t.Fatalf("collected: %+v", o)
	}
}

func TestUnknownSourceIsAPush(t *testing.T) {
	o := lookup(t).Observed("call-state", "webex-cloud", "", writerclass.Collected)
	if o.Kind != valueorigin.KindPushed || o.Sender != "webex-cloud" {
		t.Fatalf("pushed: %+v", o)
	}
	if got, want := o.Summary(), "Pushed to the API by webex-cloud."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if got := lookup(t).Observed("call-state", "", "", writerclass.Collected).Summary(); got != "Pushed to the API." {
		t.Errorf("no sender: %q", got)
	}
}

func TestProbeAndPlatformKeys(t *testing.T) {
	o := lookup(t).Observed("icmp-reachable", "", "https", writerclass.OutpostProbe)
	if o.Kind != valueorigin.KindProbed || o.Endpoint != "https" {
		t.Fatalf("probed: %+v", o)
	}
	if got, want := o.Label(), "outpost, https"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	if got, want := o.Summary(), "Reported by the outpost itself over https, not by a driver's function."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if p := lookup(t).Observed("health", "", "", writerclass.Platform); p.Kind != valueorigin.KindPlatform {
		t.Fatalf("platform: %+v", p)
	}
}

func TestDeclaredDefaultCalculatedDerived(t *testing.T) {
	if got := valueorigin.Declared().Summary(); got != "Declared by an operator, not observed." {
		t.Errorf("declared: %q", got)
	}
	if valueorigin.Declared().Label() != "declared" {
		t.Error("declared label")
	}
	if o := valueorigin.Default(); o.Kind != valueorigin.KindDefault || o.Label() != "contract default" {
		t.Errorf("default: %+v", o)
	}
	c := valueorigin.Calculated("room-occupancy", "r-1")
	if c.Kind != valueorigin.KindCalc || c.Label() != "calc rule room-occupancy" || c.Summary() != "Calculated by calc rule room-occupancy." {
		t.Errorf("calc: %+v %q %q", c, c.Label(), c.Summary())
	}
	d := valueorigin.DerivedByRule("reachability-lost", "e-1")
	if d.Kind != valueorigin.KindDerived || d.Summary() != "Derived by event rule reachability-lost." {
		t.Errorf("derived: %+v", d)
	}
}

func TestRestrictKeepsOnlyTheObservedByName(t *testing.T) {
	o := lookup(t).Observed("participant-count", "Meeting Platform/https", "", writerclass.Collected).Restrict()
	if !o.Restricted || o.Driver != "" || o.Endpoint != "" || len(o.Polls) != 0 || o.ObservedBy != "Meeting Platform" || o.ObservedByID != "" {
		t.Fatalf("restricted: %+v", o)
	}
	if got, want := o.Label(), "observed by Meeting Platform"; got != want {
		t.Errorf("label = %q", got)
	}
	if s := o.Summary(); strings.Contains(s, "ucc-rooms") || !strings.Contains(s, "Meeting Platform") {
		t.Errorf("summary leaks or omits: %q", s)
	}
}

func TestStaticInstanceEmitMatchesItsKey(t *testing.T) {
	e := valueorigin.Endpoint{Name: "snmp", Transport: "snmp", Driver: "fans",
		Spec: spec(t, `{"version":1,"transport":"snmp","polls":[{"name":"fans","schedule":{"every":"30s"},"request":{"get":["1.2"]},"emits":[{"name":"fan-speed[intake]","extract":{"oid":"1.2"}}]}]}`)}
	l := valueorigin.Lookup{Endpoints: map[string]valueorigin.Endpoint{"snmp": e}}
	if o := l.Observed("fan-speed", "snmp", "", writerclass.Collected); o.Kind != valueorigin.KindPolled || o.Polls[0] != "fans" {
		t.Fatalf("static instance: %+v", o)
	}
}

func TestLabelCountsFunctionsPastTwo(t *testing.T) {
	o := valueorigin.Origin{Kind: valueorigin.KindListened, Driver: "ucc-webhook", Endpoint: "webhook", ObservedBy: "Meeting Platform",
		Listeners: []string{"a", "b", "c", "d", "e"}}
	if got, want := o.Label(), "ucc-webhook, 5 listeners, observed by Meeting Platform"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	if s := o.Summary(); !strings.Contains(s, "a, b, c, d and e listeners") {
		t.Errorf("the sentence keeps every name: %q", s)
	}
	two := valueorigin.Origin{Kind: valueorigin.KindListened, Driver: "d", Endpoint: "w", Listeners: []string{"a", "b"}}
	if got, want := two.Label(), "d, listeners a, b"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
}

// A source that names a transport is an endpoint's name even once the endpoint
// is gone (an event outlives it), so it is never read as a push sender.
func TestGoneEndpointIsNotAPush(t *testing.T) {
	l := lookup(t)
	l.Transports = []string{"https", "snmp"}
	o := l.Observed("call-started", "snmp-gone", "", writerclass.Collected)
	if o.Kind != valueorigin.KindPushed {
		t.Fatalf("a sender's own name stays a push: %+v", o)
	}
	l.Endpoints = nil
	o = l.Observed("call-started", "https", "", writerclass.Collected)
	if o.Kind != valueorigin.KindCollected || o.Endpoint != "https" || o.Sender != "" {
		t.Fatalf("a gone endpoint's source: %+v", o)
	}
}

// A record a service pushed names the service and no endpoint of it, so it
// reads as pushed by the service; an endpoint's name after the slash stays a
// reading, even once the endpoint is gone.
func TestAPushedRecordNamesTheServiceThatPushedIt(t *testing.T) {
	l := lookup(t)
	l.Transports = []string{"https"}
	l.Observers["bookings"] = valueorigin.Observer{ID: "b", Name: "bookings"}
	o := l.Observed("booking-count", "bookings/booking-sync", "", writerclass.Collected)
	if o.Kind != valueorigin.KindPushed || o.Sender != "bookings" {
		t.Fatalf("a pushed record: %+v, want pushed by bookings", o)
	}
	if o := l.Observed("booking-count", "bookings/https", "", writerclass.Collected); o.Kind != valueorigin.KindCollected || o.Endpoint != "https" {
		t.Fatalf("a gone endpoint of the service: %+v, want collected", o)
	}
}

// A seeder's sources are an internal tool's names: a seeded value reads as
// seeded by the scene that seeded it, never by the tool (#2864).
func TestSeededSourcesReadAsTheScene(t *testing.T) {
	for _, src := range []string{"devseed", "devseed-breadth", "training-scene"} {
		o := lookup(t).Observed("room-temperature", src, "", writerclass.Collected)
		if o.Kind != valueorigin.KindSeeded {
			t.Fatalf("%s: kind = %q, want seeded", src, o.Kind)
		}
		if got, want := o.Label(), "seeded by the training scene"; got != want {
			t.Errorf("%s label = %q, want %q", src, got, want)
		}
		if got, want := o.Summary(), "Seeded by the training scene, not observed by a device."; got != want {
			t.Errorf("%s summary = %q, want %q", src, got, want)
		}
		if strings.Contains(o.Label()+o.Summary(), "devseed") {
			t.Errorf("%s: an internal tool name leaks: %q", src, o.Label()+o.Summary())
		}
	}
}

// A seeded sample of a probe-class key (icmp-rtt-avg) reads as seeded too: the
// probe branch would otherwise name the seeding tool as the endpoint probed.
func TestSeededProbeKeyReadsAsTheScene(t *testing.T) {
	o := lookup(t).Observed("icmp-rtt-avg", "devseed-breadth", "https", writerclass.OutpostProbe)
	if o.Kind != valueorigin.KindSeeded || strings.Contains(o.Label(), "devseed") {
		t.Fatalf("seeded probe key: %+v %q", o, o.Label())
	}
}

// An endpoint of the owner that shares a seeder's name is that endpoint's.
func TestEndpointNamedLikeASeedIsStillTheEndpoint(t *testing.T) {
	l := lookup(t)
	l.Endpoints["training-scene"] = valueorigin.Endpoint{Name: "training-scene", Transport: "https", Driver: "ucc-rooms", Spec: spec(t, uccRooms)}
	if o := l.Observed("call-state", "training-scene", "", writerclass.Collected); o.Kind != valueorigin.KindPolled {
		t.Fatalf("an owner's endpoint named like a seed: %+v", o)
	}
}

// A value is starred when the driver that produced it stars its key (#3069):
// the star is read off the origin, so an observing component's star lands on the owner the
// observing component fanned the value out to.
const uccRoomsStarred = `{"version":1,"transport":"https","stars":["participant-count","call-state"],"polls":[
 {"name":"rooms","schedule":{"every":"30s"},"request":{"path":"/api/rooms"},"emits":[{"name":"call-state","extract":{"jsonpath":"status"}},{"name":"participant-count","extract":{"jsonpath":"n"}}]},
 {"name":"fast","schedule":{"every":"10s"},"request":{"path":"/api/fast"},"emits":[{"name":"participant-count","extract":{"jsonpath":"n"}}]},
 {"name":"devices","schedule":{"every":"30s"},"request":{"path":"/api/devices"},"emits":[{"name":"firmware","extract":{"jsonpath":"fw"}}]}]}`

func starredLookup(t *testing.T) valueorigin.Lookup {
	return valueorigin.Lookup{
		Endpoints: map[string]valueorigin.Endpoint{
			"https": {Name: "https", Transport: "https", Driver: "ucc-rooms", Spec: spec(t, uccRoomsStarred)},
			"snmp":  {Name: "snmp", Transport: "snmp"},
		},
		Observers: map[string]valueorigin.Observer{
			"Meeting Platform": {ID: "c-1", Name: "Meeting Platform", Endpoints: map[string]valueorigin.Endpoint{
				"https": {Name: "https", Transport: "https", Driver: "ucc-rooms", Spec: spec(t, uccRoomsStarred)},
			}},
		},
	}
}

func TestTheProducingDriversStarRidesTheOrigin(t *testing.T) {
	lk := starredLookup(t)
	for _, c := range []struct {
		key, source string
		star        int
		every       time.Duration
	}{
		{"participant-count", "https", 1, 10 * time.Second},
		{"call-state", "https", 2, 30 * time.Second},
		{"firmware", "https", 0, 30 * time.Second},
		{"call-state", "Meeting Platform/https", 2, 30 * time.Second},
		{"uptime", "snmp", 0, 0},
		{"call-state", "a-sender", 0, 0},
	} {
		o := lk.Observed(c.key, c.source, "", writerclass.Collected)
		if o.Star != c.star || o.Every != c.every {
			t.Errorf("%s from %s: star %d every %v, want %d and %v", c.key, c.source, o.Star, o.Every, c.star, c.every)
		}
	}
	if o := lk.Observed("call-state", "Meeting Platform/https", "", writerclass.Collected).Restrict(); o.Star != 2 || o.Every != 0 {
		t.Errorf("a restricted origin keeps its star, which only selects, and drops its driver's cadence: %+v", o)
	}
}

// A value the service pushed as a record about its owner (no endpoint read
// it) is still a value that came through the service: it names the service by
// name and id, keeps the sender's name when restricted, and says pushed (#3739).
func TestAPushedRecordNamesTheServiceItCameThrough(t *testing.T) {
	o := lookup(t).Observed("call-state", "Meeting Platform/push", "", writerclass.Collected)
	if o.Kind != valueorigin.KindPushed || o.Sender != "Meeting Platform" || o.ObservedBy != "Meeting Platform" || o.ObservedByID != "c-1" {
		t.Fatalf("pushed record: %+v", o)
	}
	r := o.Restrict()
	if r.ObservedByID != "" || r.ObservedBy != "Meeting Platform" || r.Label() != "pushed by Meeting Platform" {
		t.Errorf("restricted pushed record: %+v (label %q)", r, r.Label())
	}
}

// A pushed value names the service by its label in both sentences, so the
// console can find the label in the words and link it (#3739).
func TestAPushedValueNamesTheServiceByLabelInBothSentences(t *testing.T) {
	o := lookup(t).Observed("call-state", "Meeting Platform/push", "", writerclass.Collected)
	o.ObservedByLabel = "UCC Platform"
	if got, want := o.Summary(), "Pushed to the API by UCC Platform."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if got, want := o.Label(), "pushed by UCC Platform"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	if got, want := o.Restrict().Summary(), "Pushed to the API by UCC Platform."; got != want {
		t.Errorf("restricted summary = %q, want %q", got, want)
	}
}

// The sentence and the label name the observing component by its label when it
// has one, and by its name when it has none (#3739).
func TestOriginNamesTheObservingComponentByLabel(t *testing.T) {
	o := valueorigin.Origin{Kind: valueorigin.KindPolled, Driver: "ucc-rooms", Polls: []string{"rooms"}, Endpoint: "https", ObservedBy: "hq-meeting-1"}
	if got := o.Summary(); got != "Read by ucc-rooms' rooms poll, observed by hq-meeting-1." {
		t.Errorf("without a label: %q", got)
	}
	o.ObservedByLabel = "UCC Platform"
	if got := o.Summary(); got != "Read by ucc-rooms' rooms poll, observed by UCC Platform." {
		t.Errorf("with a label: %q", got)
	}
	if got := o.Label(); !strings.HasSuffix(got, "observed by UCC Platform") {
		t.Errorf("label = %q, want it to end with observed by UCC Platform", got)
	}
	if got := o.Restrict().Summary(); got != "Observed by UCC Platform, a component outside your scope." {
		t.Errorf("restricted: %q", got)
	}
}
