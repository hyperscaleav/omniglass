package bus

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/scope"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// pagedObserver serves the simulated UCC platform's room list over http and
// counts the requests (and, when failOn is set, answers that request 503).
type pagedObserver struct {
	srv    *httptest.Server
	hits   atomic.Int64
	failOn atomic.Int64
}

func newPagedObserver(t *testing.T) *pagedObserver {
	t.Helper()
	e := shipped.Engine(t)
	if err := e.LoadComponents([]sim.ComponentSnapshot{{ComponentID: "p", Hostname: "p", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	dev := e.Components()[0]
	c := &pagedObserver{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := c.hits.Add(1)
		if c.failOn.Load() == n {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		dev.ServeHTTP(w, r)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

// poll runs the shipped ucc-rooms driver once against the platform, two rooms
// to a page, and returns the batch an outpost would publish for it.
func (c *pagedObserver) poll(t *testing.T) (*ogv1.TelemetryBatch, []error) {
	t.Helper()
	sp, err := labcatalog.DriverSpec("ucc-rooms")
	if err != nil {
		t.Fatal(err)
	}
	poll := sp.Polls[0]
	req := poll.Request
	pg := *req.Paginate
	pg.Size = 2
	req.Paginate = &pg
	fn := &driver.BakedFunction{Driver: "ucc-rooms", Function: poll.Name, Request: &req, Records: poll.Records, RecordKey: poll.RecordKey}
	lanes := map[string]string{"call-state": driver.LaneProperty, "room-status": driver.LaneProperty}
	for _, e := range poll.Emits {
		fn.Emits = append(fn.Emits, driver.BakedEmit{Name: e.Name, Lane: lanes[e.Name], Extract: e.Extract, Transform: e.Transform})
	}
	task := collection.DriverPollTask{Fn: fn, Transport: "http", Target: strings.TrimPrefix(c.srv.URL, "http://"), Timeout: 5 * time.Second,
		Auth: sp.Session, Secrets: map[string]map[string]string{"token": {"key": "ucc-lab-token"}}}
	samples, faults := (&collection.Runner{HTTPFetch: collection.NewHTTPFetcher()}).CollectDriverPoll(context.Background(), task)
	ev := &ogv1.TelemetryBatch{}
	for _, s := range samples {
		switch {
		case s.Name == "call-state" || s.Name == "room-status":
			v, _ := json.Marshal(s.Text)
			ev.Properties = append(ev.Properties, &ogv1.PropertySample{Name: s.Name, ValueJson: string(v), Identity: collection.WireIdentity(s.Identity)})
		}
	}
	return ev, faults
}

// TestOnePollFansEveryPageOut is #2789's integration acceptance: one poll of
// the shipped ucc-rooms driver walks every page of the platform's room list
// (five rooms, two to a page) and fans each page's records out to the system
// its relationship names; the room on the third page with no relationship waits
// in the observing component's unmatched records; and a poll whose middle page fails lands nothing.
func TestOnePollFansEveryPageOut(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	f.observeRoom(t, "zr-auditorium-av", "room-a") // page 1
	f.observeRoom(t, "zr-boardroom-a", "room-c")   // page 1
	f.observeRoom(t, "zr-boardroom-b", "room-b")   // page 2
	f.observeRoom(t, "zr-briefing-av", "room-c")   // page 2
	// zr-huddle-north is the only room on page 3, and nothing observes it.
	c := newPagedObserver(t)

	c.failOn.Store(2)
	ev, faults := c.poll(t)
	if len(faults) == 0 || !strings.Contains(faults[0].Error(), "page 2 failed") || !strings.Contains(faults[0].Error(), "/api/rooms") {
		t.Fatalf("a failed middle page faulted %v, want it named", faults)
	}
	subject, tick := f.outpostLane(ev)
	f.deliver(t, subject, tick, "")
	if rows := f.landed(t); len(rows) != 0 {
		t.Errorf("a poll with a failed page landed %v", rows)
	}
	if unmatched, _ := f.gw.ListUnmatchedRecords(f.ctx, "meetings-cloud", scope.Set{All: true}, scope.Set{All: true}); len(unmatched) != 0 {
		t.Errorf("a poll with a failed page left unmatched records %+v", unmatched)
	}

	c.failOn.Store(0)
	c.hits.Store(0)
	ev, faults = c.poll(t)
	if len(faults) != 0 {
		t.Fatalf("faults %v", faults)
	}
	if n := c.hits.Load(); n != 3 {
		t.Errorf("the walk sent %d requests, want 3 pages", n)
	}
	subject, tick = f.outpostLane(ev)
	f.deliver(t, subject, tick, "")
	rows := strings.Join(f.landed(t), "\n")
	for _, want := range []string{
		"room-a call-state idle [] meetings-cloud/http observed",
		"room-b call-state active [] meetings-cloud/http observed",
		"room-b room-status in-meeting [] meetings-cloud/http observed",
		"room-c call-state idle [] meetings-cloud/http observed",
	} {
		if !strings.Contains(rows, want) {
			t.Errorf("landed rows lack %q:\n%s", want, rows)
		}
	}
	unmatched, err := f.gw.ListUnmatchedRecords(f.ctx, "meetings-cloud", scope.Set{All: true}, scope.Set{All: true})
	if err != nil || len(unmatched) != 1 || unmatched[0].Value != "zr-huddle-north" {
		t.Errorf("unmatched = %+v (%v), want the page-3 room zr-huddle-north", unmatched, err)
	}
}
