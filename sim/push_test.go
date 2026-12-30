package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// service builds one component of the shipped family on a fixed clock, in a
// world where it speaks for the named systems.
func service(t *testing.T, family string, at time.Time, systems ...string) *Component {
	t.Helper()
	w := &world.World{Version: world.Version, Services: []world.Service{{Name: "hq-service", Profile: family}}}
	for _, s := range systems {
		w.Services[0].Covers = append(w.Services[0].Covers, world.Cover{System: s})
	}
	e := shippedEngine(t)
	e.SetWorld(w)
	if err := e.LoadComponents([]ComponentSnapshot{{ComponentID: "id-1", Hostname: "hq-service", LoopbackIP: "127.0.0.1", ProfileName: family, Version: 1}}); err != nil {
		t.Fatalf("load the %s: %v", family, err)
	}
	comps := e.Components()
	if len(comps) != 1 {
		t.Fatalf("engine built %d components of %s, want one", len(comps), family)
	}
	comps[0].SetClock(func() time.Time { return at })
	return comps[0]
}

var morning = time.Date(2026, 10, 29, 9, 30, 0, 0, time.UTC)

// The booking service's record names itself by its booking-room-id and carries
// the bookings left and whether one holds the room now (#1743, #3633).
func TestTheBookingServiceRendersOneRecordASystem(t *testing.T) {
	d := service(t, "booking-service", time.Date(2026, 10, 29, 13, 30, 0, 0, time.UTC), "sys-1")
	body, err := d.RenderRecord("sys-1")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	want := `{"record_key":{"key":"booking-room-id","value":"sys-1"},"metrics":[{"name":"booking-count","value":2}],"properties":[{"name":"booking-state","value":"booked"}]}`
	if string(body) != want {
		t.Errorf("rendered\n%s\nwant\n%s", body, want)
	}
	if every := d.PushEvery(); every != 30*time.Second {
		t.Errorf("the booking service pushes every %s, want 30s", every)
	}
}

// A component whose family has no push face renders nothing and never pushes.
func TestAComponentWithNoPushFaceRendersNone(t *testing.T) {
	d := uccPlatform(t)
	if _, err := d.RenderRecord("sys-1"); err == nil {
		t.Error("the ucc platform rendered a record, but its family declares no push face")
	}
	if err := d.PushOnce(context.Background()); err == nil {
		t.Error("the ucc platform pushed, but its family declares no push face")
	}
}

// pushServer is a fake server's push route, recording each push and the auth
// it carried.
type pushServer struct {
	mu       sync.Mutex
	pushes   []pushed
	auths    []string
	rejected bool
	down     bool
}

type pushed struct {
	Owner   pushOwner
	Records []struct {
		RecordKey  pushKey `json:"record_key"`
		Properties []pushVal
	}
}

func (s *pushServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/telemetry:push", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.auths = append(s.auths, r.Header.Get("Authorization"))
		if s.down {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		var b pushed
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.pushes = append(s.pushes, b)
		if s.rejected {
			_ = json.NewEncoder(w).Encode(map[string]any{"rejected": []map[string]string{{"name": "booking-count", "reason": "no such metric"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": 2})
	})
	return mux
}

// sent is each push as "<owner kind> <owner>: <record values>".
func (s *pushServer) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, p := range s.pushes {
		var ids []string
		for _, r := range p.Records {
			ids = append(ids, r.RecordKey.Value)
		}
		out = append(out, fmt.Sprintf("%s %s: %s", p.Owner.Kind, p.Owner.Ref, strings.Join(ids, " ")))
	}
	return out
}

func (s *pushServer) set(f func(*pushServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// A service pushes as itself, one batch with a record for every system the
// world says it speaks for, with its bearer token.
func TestAServicePushesOneBatchOfItsRecords(t *testing.T) {
	srv := &pushServer{}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	d := service(t, "booking-service", morning, "sys-1", "sys-2")
	ctx := context.Background()
	if err := d.PushOnce(ctx); err == nil {
		t.Fatal("pushed with no credential")
	}
	d.SetPushCredential(ts.URL+"/", "bk_tok_secret")
	if err := d.PushOnce(ctx); err != nil {
		t.Fatalf("push: %v", err)
	}
	if got := srv.sent(); len(got) != 1 || got[0] != "component hq-service: sys-1 sys-2" {
		t.Errorf("pushed %q, want one batch as hq-service with both records", got)
	}
	for _, a := range srv.auths {
		if a != "Bearer bk_tok_secret" {
			t.Errorf("a call carried %q, want the bearer token", a)
		}
	}
}

// A service that speaks for a whole fleet splits its records over batches the
// route takes.
func TestAWideServiceSplitsItsRecords(t *testing.T) {
	srv := &pushServer{}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	systems := make([]string, 2*pushSystems+1)
	for i := range systems {
		systems[i] = fmt.Sprintf("sys-%d", i)
	}
	d := service(t, "booking-service", morning, systems...)
	d.SetPushCredential(ts.URL, "tok")
	if err := d.PushOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, p := range srv.pushes {
		if len(p.Records) > pushSystems {
			t.Errorf("a batch carries %d records, want at most %d", len(p.Records), pushSystems)
		}
		total += len(p.Records)
	}
	if len(srv.pushes) != 3 || total != len(systems) {
		t.Errorf("%d batches carry %d records, want 3 and %d", len(srv.pushes), total, len(systems))
	}
}

// A refused push is an error with the server's reason, and the next one is
// tried all the same.
func TestAFailedPushIsTriedAgain(t *testing.T) {
	srv := &pushServer{down: true}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	d := service(t, "booking-service", morning, "sys-1")
	d.SetPushCredential(ts.URL, "tok")
	ctx := context.Background()
	if err := d.PushOnce(ctx); err == nil {
		t.Fatal("pushed while the server was down")
	}
	srv.set(func(s *pushServer) { s.down, s.rejected = false, true })
	if err := d.PushOnce(ctx); err == nil || !strings.Contains(err.Error(), "no such metric") {
		t.Fatalf("a rejected item read %v, want the server's reason", err)
	}
	srv.set(func(s *pushServer) { s.rejected = false })
	if err := d.PushOnce(ctx); err != nil {
		t.Fatalf("push: %v", err)
	}
}

// The support desk pushes a record only when it changes (#3633): all of them
// at first, then nothing for as long as nothing changes. A push that failed
// does not count as sent.
func TestAServiceThatPushesOnChangeIsQuietUntilSomethingDoes(t *testing.T) {
	srv := &pushServer{down: true}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	d := service(t, "support-desk", morning, "sys-1", "sys-2")
	open := ""
	d.push.Record = func(_ spec.Component, system string) (spec.Record, error) {
		state := "none"
		if system == open {
			state = "open"
		}
		return spec.Record{Properties: map[string]string{"support-ticket-state": state}}, nil
	}
	d.SetPushCredential(ts.URL, "tok")
	ctx := context.Background()
	if err := d.PushOnce(ctx); err == nil {
		t.Fatal("pushed while the server was down")
	}
	srv.set(func(s *pushServer) { s.down = false })
	for i := range 720 { // an hour of looks, five seconds apart
		if err := d.PushOnce(ctx); err != nil {
			t.Fatalf("look %d: %v", i, err)
		}
	}
	if got := srv.sent(); len(got) != 1 || got[0] != "component hq-service: sys-1 sys-2" {
		t.Fatalf("pushed %q over an hour with no change, want its first records once", got)
	}
	open = "sys-2"
	if err := d.PushOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := srv.sent(); len(got) != 2 || got[1] != "component hq-service: sys-2" {
		t.Errorf("after one change pushed %q, want sys-2 alone", got)
	}
}

// A service told to stop pushing, or whose link is cut, sends nothing, which
// is no error, and starts again when that is lifted.
func TestAStoppedServiceSendsNothing(t *testing.T) {
	srv := &pushServer{}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	d := service(t, "booking-service", morning, "sys-1")
	d.SetPushCredential(ts.URL, "tok")
	push := func(want int, when string) {
		t.Helper()
		if err := d.PushOnce(context.Background()); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if got := len(srv.sent()); got != want {
			t.Errorf("%s: %d pushes so far, want %d", when, got, want)
		}
	}
	push(1, "healthy")
	pins, err := d.FaultPins([]impair.ComponentFault{{Name: "stops-pushing"}})
	if err != nil || len(pins) != 1 {
		t.Fatalf("pins = %v (%v)", pins, err)
	}
	a := NewArbiter(nil)
	a.Set("operator", map[string]Want{d.ComponentID: {Pins: pins}})
	a.Settle([]*Component{d})
	push(1, "under the fault")
	a.Release("operator")
	a.Settle([]*Component{d})
	push(2, "with the fault lifted")
	d.CutPush(true)
	push(2, "with its link cut")
	d.CutPush(false)
	push(3, "with its link back")
}

// The push loop pushes as soon as it holds a credential and never writes the
// token to the log, whatever the server answers.
func TestPushLoopPushesOnItsCredentialAndLogsNoToken(t *testing.T) {
	srv := &pushServer{rejected: true}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	var logged bytes.Buffer
	var logMu sync.Mutex
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&logMu, &logged}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	d := service(t, "booking-service", morning, "sys-1")
	d.StartPush()
	defer d.StopPush()
	d.SetPushCredential(ts.URL, "bk_00000000_never-in-a-log")
	deadline := time.Now().Add(5 * time.Second)
	for len(srv.sent()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the loop did not push once it held a credential")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The server holds the push before the loop has read the answer, and a
	// push cancelled by the stop is not logged. So wait for the line first.
	log := func() string {
		logMu.Lock()
		defer logMu.Unlock()
		return logged.String()
	}
	deadline = time.Now().Add(5 * time.Second)
	for !strings.Contains(log(), "sim: push failed") {
		if time.Now().After(deadline) {
			t.Fatalf("a rejected push logged nothing:\n%s", log())
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.StopPush()
	if strings.Contains(log(), "never-in-a-log") {
		t.Errorf("the log carries the token:\n%s", log())
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// A credential that arrives before the loop starts (the simulator loads its
// pushers, then hands each its token) is pushed on once, not twice, and one
// handed over again (every pull does) pushes nothing more.
func TestPushLoopPushesOnceForACredentialHeldAtStart(t *testing.T) {
	srv := &pushServer{}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	d := service(t, "booking-service", morning, "sys-1")
	d.SetPushCredential(ts.URL, "tok")
	d.StartPush()
	defer d.StopPush()
	deadline := time.Now().Add(5 * time.Second)
	for len(srv.sent()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the loop did not push the credential it held at start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.SetPushCredential(ts.URL, "tok")
	time.Sleep(300 * time.Millisecond)
	if n := len(srv.sent()); n != 1 {
		t.Errorf("pushed %d times at start, want once (the cadence is 30s)", n)
	}
}
