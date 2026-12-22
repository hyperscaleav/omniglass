package simoutpost

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// An outpost's pushers (#1743) reach its emulator as one env value, name, profile
// and token each, and read back as they went; a malformed list is refused, so
// a typo never leaves a pusher silently out.
func TestPushersRoundTrip(t *testing.T) {
	in := []Pusher{
		{Name: "hq-booking-1", Profile: "booking-service", Token: "bk_0a0b0c0d_c2VjcmV0LXRva2Vu-_"},
		{Name: "sim-booking-service", Profile: "booking-service", Token: "bk_01020304_b3RoZXI"},
	}
	got, err := ParsePushers(FormatPushers(in))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, in) {
		t.Fatalf("round trip = %+v, want %+v", got, in)
	}
	if got, err := ParsePushers(""); err != nil || len(got) != 0 {
		t.Fatalf("empty = %v, %v; want none", got, err)
	}
	for _, bad := range []string{"a", "a=p", "a=p:", "=p:t", "a=:t", "a=p:t,a=p:u", "a=p:t,"} {
		if _, err := ParsePushers(bad); err == nil {
			t.Errorf("ParsePushers(%q) took it, want refused", bad)
		}
	}
}

// A malformed pusher's error never carries its token (#1743): a part missing
// its "=" is all name, profile and token at once, so naming it would print the
// secret into the emulator's log.
func TestParsePushersKeepsTheTokenOutOfItsError(t *testing.T) {
	for _, bad := range []string{"booking-service:ogp_0a0b0c0d_c2VjcmV0", "ok=booking-service:t,booking-service:ogp_0a0b0c0d_c2VjcmV0"} {
		_, err := ParsePushers(bad)
		if err == nil {
			t.Fatalf("ParsePushers(%q) took it, want refused", bad)
		}
		if strings.Contains(err.Error(), "c2VjcmV0") {
			t.Errorf("ParsePushers(%q) = %v, echoes the token", bad, err)
		}
	}
}

// pushRoute is a server's push route, recording which component each token
// pushed as and the records it named last.
type pushRoute struct {
	mu     sync.Mutex
	pushed map[string]string
	pushes int
}

func (s *pushRoute) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Owner   struct{ Kind, Ref string } `json:"owner"`
		Records []struct {
			RecordKey struct{ Key, Value string } `json:"record_key"`
		} `json:"records"`
	}
	_ = json.NewDecoder(r.Body).Decode(&b)
	got := b.Owner.Kind + " " + b.Owner.Ref + ":"
	for _, rec := range b.Records {
		got += " " + rec.RecordKey.Key + "=" + rec.RecordKey.Value
	}
	s.mu.Lock()
	s.pushed[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] = got
	s.pushes++
	s.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"accepted": len(b.Records)})
}

func (s *pushRoute) read() (map[string]string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.pushed), s.pushes
}

// bookingWorld is a world whose booking services each speak for one system.
func bookingWorld(systemOf map[string]string) *world.World {
	w := &world.World{Version: world.Version}
	for name, sys := range systemOf {
		w.Services = append(w.Services, world.Service{Name: name, Profile: "booking-service", Covers: []world.Cover{{System: sys}}})
	}
	return w
}

// The emulator runs each service that only pushes as a component of its
// profile holding its own token (#1743, #3633), so each pushes as itself, a
// record for each system the world says it speaks for, as soon as it starts.
func TestStartPushersRunsEachPusherWithItsToken(t *testing.T) {
	srv := &pushRoute{pushed: map[string]string{}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	p, err := startPushers(shipped.Catalog(t), ts.URL, []Pusher{
		{Name: "a-booking-1", Profile: "booking-service", Token: "tok-a"},
		{Name: "b-booking-1", Profile: "booking-service", Token: "tok-b"},
	}, bookingWorld(map[string]string{"a-booking-1": "sys-a", "b-booking-1": "sys-b"}), sim.Clock{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.stop()
	if got := p.names(); !slices.Equal(got, []string{"a-booking-1", "b-booking-1"}) {
		t.Errorf("runs %v, want both booking services", got)
	}
	want := map[string]string{
		"tok-a": "component a-booking-1: booking-room-id=sys-a",
		"tok-b": "component b-booking-1: booking-room-id=sys-b",
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, _ := srv.read()
		if maps.Equal(got, want) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pushed %v, want %v", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// What an operator breaks on a service that only pushes reaches it by name
// (#3633): its stops-pushing fault, or a cut link, silences it, and putting it
// right starts it again. A fault it does not have is reported.
func TestAnOperatorSilencesAPusher(t *testing.T) {
	srv := &pushRoute{pushed: map[string]string{}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	// Its own loop is stopped before it is told of the server, so this test's
	// pushes are the only ones the server sees.
	p, err := startPushers(shipped.Catalog(t), "http://127.0.0.1:1", []Pusher{{Name: "a-booking-1", Profile: "booking-service", Token: "tok-a"}},
		bookingWorld(map[string]string{"a-booking-1": "sys-a"}), sim.Clock{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.stop()
	booking := p.own.Components()[0]
	booking.StopPush()
	booking.SetPushCredential(ts.URL, "tok-a")
	pushes := func() bool {
		t.Helper()
		_, before := srv.read()
		_ = booking.PushOnce(t.Context())
		_, after := srv.read()
		return after > before
	}
	if !pushes() {
		t.Fatal("a healthy booking service sent nothing")
	}
	for name, broken := range map[string]impair.Impairment{
		"stops-pushing": {Faults: []impair.ComponentFault{{Name: "stops-pushing"}}},
		"unplugged":     {Unplugged: true},
	} {
		if errs := p.impair(map[string]impair.Impairment{"a-booking-1": broken}); len(errs) != 0 {
			t.Errorf("%s did not hold: %v", name, errs)
		}
		if pushes() {
			t.Errorf("%s: the service still pushed", name)
		}
		if errs := p.impair(nil); len(errs) != 0 {
			t.Errorf("%s did not lift: %v", name, errs)
		}
		if !pushes() {
			t.Errorf("%s lifted: the service sent nothing", name)
		}
	}
	if errs := p.impair(map[string]impair.Impairment{"a-booking-1": {Faults: []impair.ComponentFault{{Name: "no-such-fault"}}}}); len(errs) == 0 {
		t.Error("a fault the service does not have was not reported")
	}
}

// A pusher whose profile the catalog lacks, or whose profile has no push
// face, could never push, so the emulator refuses it rather than run it
// silently.
func TestStartPushersRefusesAProfileThatCannotPush(t *testing.T) {
	for _, p := range []string{"no-such-profile", "generic-device"} {
		if _, err := startPushers(shipped.Catalog(t), "http://127.0.0.1:1", []Pusher{{Name: "x", Profile: p, Token: "t"}}, nil, sim.Clock{}); err == nil || !strings.Contains(err.Error(), p) {
			t.Errorf("profile %s: %v, want refused naming it", p, err)
		}
	}
}
