package valueorigin_test

import (
	"slices"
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
		Managers: map[string]valueorigin.Manager{
			"Meeting Platform": {ID: "c-1", Name: "Meeting Platform", Through: "manages", Endpoints: map[string]valueorigin.Endpoint{
				"https": {Name: "https", Transport: "https", Driver: "ucc-rooms", Spec: spec(t, uccRooms)},
			}},
		},
	}
}

func TestPolledNamesDriverPollAndEndpoint(t *testing.T) {
	o := lookup(t).Observed("participant-count", "https", "", writerclass.Collected)
	if o.Kind != valueorigin.KindPolled || o.Driver != "ucc-rooms" || len(o.Polls) != 1 || o.Polls[0] != "rooms" || o.Endpoint != "https" || o.Upstream != "" {
		t.Fatalf("polled own value: %+v", o)
	}
	if got, want := o.Summary(), "Read by ucc-rooms' rooms poll over https."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if got, want := o.Label(), "ucc-rooms, poll rooms"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
}

func TestFannedNamesTheManager(t *testing.T) {
	o := lookup(t).Observed("participant-count", "Meeting Platform/https", "", writerclass.Collected)
	if o.Kind != valueorigin.KindPolled || o.Upstream != "Meeting Platform" || o.UpstreamID != "c-1" || o.Through != "manages" || o.Driver != "ucc-rooms" || o.Polls[0] != "rooms" || o.Endpoint != "https" {
		t.Fatalf("fanned value: %+v", o)
	}
	if got, want := o.Label(), "ucc-rooms, poll rooms, managed by Meeting Platform"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	if s := o.Summary(); !strings.Contains(s, "Managed by Meeting Platform") || !strings.Contains(s, "rooms poll") {
		t.Errorf("summary = %q", s)
	}
}

// A value names the component it came through by its label, the way the
// Relationships card does, and by its name when it has no label (#3633).
func TestTheUpstreamIsNamedByItsLabel(t *testing.T) {
	l := lookup(t)
	l.Managers["ucc-cloud"] = valueorigin.Manager{ID: "c-2", Name: "ucc-cloud", Label: "UCC Platform", Through: "manages", Endpoints: l.Managers["Meeting Platform"].Endpoints}
	o := l.Observed("participant-count", "ucc-cloud/https", "", writerclass.Collected)
	if got, want := o.Label(), "ucc-rooms, poll rooms, managed by UCC Platform"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	if got, want := o.Summary(), "Read by ucc-rooms' rooms poll. Managed by UCC Platform, which reports on this as one of its records."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

// The word follows the relationship the value came through (#3633): a value
// a booking service's poll read for a room it schedules says scheduled by,
// on the line, in the sentence, and once restricted.
func TestAScheduledValueSaysScheduledBy(t *testing.T) {
	l := lookup(t)
	l.Managers["sched-1"] = valueorigin.Manager{ID: "s-1", Name: "sched-1", Label: "Booking Calendar", Through: "schedules", Endpoints: l.Managers["Meeting Platform"].Endpoints}
	o := l.Observed("participant-count", "sched-1/https", "", writerclass.Collected)
	if o.Through != "schedules" || o.Upstream != "Booking Calendar" || o.UpstreamID != "s-1" {
		t.Fatalf("scheduled value: %+v", o)
	}
	if got, want := o.Label(), "ucc-rooms, poll rooms, scheduled by Booking Calendar"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	if got, want := o.Summary(), "Read by ucc-rooms' rooms poll. Scheduled by Booking Calendar, which reports on this as one of its records."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	r := o.Restrict()
	if got, want := r.Label(), "scheduled by Booking Calendar"; got != want {
		t.Errorf("restricted label = %q, want %q", got, want)
	}
	if got, want := r.Summary(), "Scheduled by Booking Calendar, a component outside your scope."; got != want {
		t.Errorf("restricted summary = %q, want %q", got, want)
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

func TestRestrictKeepsOnlyTheUpstreamsName(t *testing.T) {
	o := lookup(t).Observed("participant-count", "Meeting Platform/https", "", writerclass.Collected).Restrict()
	if !o.Restricted || o.Driver != "" || o.Endpoint != "" || len(o.Polls) != 0 || o.Upstream != "Meeting Platform" || o.Through != "manages" || o.UpstreamID != "" {
		t.Fatalf("restricted: %+v", o)
	}
	if got, want := o.Label(), "managed by Meeting Platform"; got != want {
		t.Errorf("label = %q", got)
	}
	if s := o.Summary(); strings.Contains(s, "ucc-rooms") || s != "Managed by Meeting Platform, a component outside your scope." {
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
	o := valueorigin.Origin{Kind: valueorigin.KindListened, Driver: "ucc-webhook", Endpoint: "webhook", Upstream: "Meeting Platform", Through: "manages",
		Listeners: []string{"a", "b", "c", "d", "e"}}
	if got, want := o.Label(), "ucc-webhook, 5 listeners, managed by Meeting Platform"; got != want {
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
	l.Managers["bookings"] = valueorigin.Manager{ID: "b", Name: "bookings"}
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
// the star is read off the origin, so a managing component's star lands on the owner the
// managing component fanned the value out to.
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
		Managers: map[string]valueorigin.Manager{
			"Meeting Platform": {ID: "c-1", Name: "Meeting Platform", Through: "manages", Endpoints: map[string]valueorigin.Endpoint{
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

// A value the managing component pushed as a record about its owner (no
// endpoint read it) is still a value that came through it: it names the
// component by name and id, keeps the sender's name when restricted, and says
// pushed (#3739).
func TestAPushedRecordNamesTheComponentItCameThrough(t *testing.T) {
	o := lookup(t).Observed("call-state", "Meeting Platform/push", "", writerclass.Collected)
	if o.Kind != valueorigin.KindPushed || o.Sender != "Meeting Platform" || o.Upstream != "Meeting Platform" || o.UpstreamName != "Meeting Platform" || o.UpstreamID != "c-1" || o.Through != "manages" {
		t.Fatalf("pushed record: %+v", o)
	}
	r := o.Restrict()
	if r.UpstreamID != "" || r.Upstream != "Meeting Platform" || r.Label() != "pushed by Meeting Platform" {
		t.Errorf("restricted pushed record: %+v (label %q)", r, r.Label())
	}
}

// labelled is the lookup with the managing component given a label.
func labelled(t *testing.T, label string) valueorigin.Lookup {
	lk := lookup(t)
	m := lk.Managers["Meeting Platform"]
	m.Label = label
	lk.Managers["Meeting Platform"] = m
	return lk
}

// A pushed value names the managing component by its label in both
// sentences, so the console can find the label in the words and link it
// (#3739).
func TestAPushedValueNamesTheComponentByLabelInBothSentences(t *testing.T) {
	o := labelled(t, "UCC Platform").Observed("call-state", "Meeting Platform/push", "", writerclass.Collected)
	if got, want := o.Summary(), "Pushed to the API by UCC Platform."; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if got, want := o.Label(), "pushed by UCC Platform"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	if got, want := o.Restrict().Summary(), "Pushed to the API by UCC Platform."; got != want {
		t.Errorf("restricted summary = %q, want %q", got, want)
	}
	if o.UpstreamName != "Meeting Platform" || o.UpstreamLabel != "UCC Platform" {
		t.Errorf("name and label apart = %q, %q", o.UpstreamName, o.UpstreamLabel)
	}
}

// The sentence and the label name the managing component by its label when
// it has one, and by its name when it has none (#3739).
func TestOriginNamesTheManagingComponentByLabel(t *testing.T) {
	o := lookup(t).Observed("participant-count", "Meeting Platform/https", "", writerclass.Collected)
	if got := o.Summary(); got != "Read by ucc-rooms' rooms poll. Managed by Meeting Platform, which reports on this as one of its records." {
		t.Errorf("without a label: %q", got)
	}
	o = labelled(t, "UCC Platform").Observed("participant-count", "Meeting Platform/https", "", writerclass.Collected)
	if got := o.Summary(); got != "Read by ucc-rooms' rooms poll. Managed by UCC Platform, which reports on this as one of its records." {
		t.Errorf("with a label: %q", got)
	}
	if got := o.Label(); !strings.HasSuffix(got, "managed by UCC Platform") {
		t.Errorf("label = %q, want it to end with managed by UCC Platform", got)
	}
	if got := o.Restrict().Summary(); got != "Managed by UCC Platform, a component outside your scope." {
		t.Errorf("restricted: %q", got)
	}
}

// A key identifies a component when a driver that reads it lists the key
// (#4039): the component's own drivers first, in the order each lists them,
// then the drivers of the components that report on it.
func TestIdentityPlaceIsTheOwnDriversFirst(t *testing.T) {
	lists := func(name, identity string) valueorigin.Endpoint {
		return valueorigin.Endpoint{Name: "https", Transport: "https", Driver: name, Spec: spec(t, `{"version":1,"transport":"https","identity":[`+identity+`],"polls":[]}`)}
	}
	lk := valueorigin.Lookup{
		Endpoints: map[string]valueorigin.Endpoint{
			"https": lists("codec-web", `"hostname","serial-number"`),
			"snmp":  lists("codec-snmp", `"serial-number"`),
			"ssh":   {Name: "ssh", Transport: "ssh"},
		},
		Managers: map[string]valueorigin.Manager{
			"b-platform": {Name: "b-platform", Endpoints: map[string]valueorigin.Endpoint{"https": lists("a-driver", `"account-id","mac-address","serial-number"`)}},
			"a-platform": {Name: "a-platform", Endpoints: map[string]valueorigin.Endpoint{"https": lists("z-driver", `"mac-address"`)}},
		},
	}
	keys := []string{"account-id", "mac-address", "hostname", "uptime", "serial-number"}
	listed := slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return !lk.IdentityPlace(k).Listed() })
	slices.SortFunc(listed, func(a, b string) int { return lk.IdentityPlace(a).Compare(lk.IdentityPlace(b)) })
	if want := []string{"serial-number", "hostname", "mac-address", "account-id"}; !slices.Equal(listed, want) {
		t.Fatalf("order %v, want %v", listed, want)
	}
}

// The default is the owner's when none of its own drivers lists anything, and
// when it has none (#4039). One list of its own replaces it whole, and what a
// platform lists comes after either.
func TestIdentityPlaceDefault(t *testing.T) {
	ep := func(name, identity string) valueorigin.Endpoint {
		return valueorigin.Endpoint{Name: name, Transport: "https", Driver: name, Spec: spec(t, `{"version":1,"transport":"https",`+identity+`"polls":[]}`)}
	}
	platform := func(identity string) map[string]valueorigin.Manager {
		return map[string]valueorigin.Manager{"ucc": {Name: "ucc", Endpoints: map[string]valueorigin.Endpoint{"https": ep("ucc-rooms", identity)}}}
	}
	eps := func(e ...valueorigin.Endpoint) map[string]valueorigin.Endpoint {
		out := map[string]valueorigin.Endpoint{}
		for _, x := range e {
			out[x.Name] = x
		}
		return out
	}
	keys := []string{"account-id", "asset-tag", "hostname", "ip-address", "mac-address", "serial-number"}
	for _, tc := range []struct {
		name string
		lk   valueorigin.Lookup
		want []string
	}{
		{"no driver", valueorigin.Lookup{}, []string{"serial-number", "hostname", "ip-address?hostname"}},
		{"a driver with no list", valueorigin.Lookup{Endpoints: eps(ep("web", ""), valueorigin.Endpoint{Name: "icmp"})}, []string{"serial-number", "hostname", "ip-address?hostname"}},
		{"a list replaces it", valueorigin.Lookup{Endpoints: eps(ep("web", `"identity":["asset-tag"],`))}, []string{"asset-tag"}},
		{"one of two drivers lists", valueorigin.Lookup{Endpoints: eps(ep("web", `"identity":["asset-tag"],`), ep("ws", ""))}, []string{"asset-tag"}},
		{"then a platform's list", valueorigin.Lookup{Managers: platform(`"identity":["account-id","serial-number"],`)}, []string{"serial-number", "hostname", "ip-address?hostname", "account-id"}},
		{"a platform with no list adds nothing", valueorigin.Lookup{Endpoints: eps(ep("web", `"identity":["asset-tag"],`)), Managers: platform("")}, []string{"asset-tag"}},
		{"a platform lists the stand-in", valueorigin.Lookup{Managers: platform(`"identity":["ip-address"],`)}, []string{"serial-number", "hostname", "ip-address"}},
	} {
		var got []string
		listed := slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return !tc.lk.IdentityPlace(k).Listed() })
		slices.SortFunc(listed, func(a, b string) int { return tc.lk.IdentityPlace(a).Compare(tc.lk.IdentityPlace(b)) })
		for _, k := range listed {
			if of := tc.lk.IdentityPlace(k).InsteadOf; of != "" {
				k += "?" + of
			}
			got = append(got, k)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
