package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// viewsFixture is a real server over a real bus: what lands through
// /telemetry:push is what the views tail carries, as in production. Two
// locations each hold one component; group A is location loc-a.
type viewsFixture struct {
	ctx      context.Context
	dsn      string
	base     string
	ownerTok string
	c        *apiClient
	gw       *storage.PG
}

func newViewsFixture(t *testing.T, opts ...api.Option) *viewsFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	all := scope.Set{All: true}
	for _, g := range []string{"a", "b"} {
		loc := "loc-" + g
		if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: loc, LocationType: "building"}, all, all); err != nil {
			t.Fatalf("create location: %v", err)
		}
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-" + g, LocationName: &loc}, all, all, all, all, all); err != nil {
			t.Fatalf("create component: %v", err)
		}
	}
	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	t.Cleanup(busSrv.Shutdown)
	srv := httptest.NewServer(api.NewHandler(gw, append([]api.Option{api.WithTelemetryPublisher(busSrv)}, opts...)...))
	t.Cleanup(srv.Close)
	return &viewsFixture{ctx: ctx, dsn: dsn, base: srv.URL, ownerTok: ownerTok, c: &apiClient{t: t, ctx: ctx, base: srv.URL}, gw: gw}
}

// push lands telemetry on a component through the real push route.
func (f *viewsFixture) push(component string, body map[string]any) {
	body["owner"] = map[string]any{"kind": "component", "ref": component}
	body["source"] = "views-test"
	f.c.do(f.ownerTok, http.MethodPost, "/telemetry:push", body, http.StatusAccepted)
}

func (f *viewsFixture) pushMetric(component string, v float64) {
	f.push(component, map[string]any{"metrics": []map[string]any{{"name": "room-temperature", "value": v}}})
}

type viewRunWire struct {
	Cursor  string `json:"cursor"`
	Results []struct {
		Cursor   string `json:"cursor"`
		Entities []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"entities"`
		Metric []struct {
			Entity string `json:"entity"`
			Points []struct {
				Value float64 `json:"value"`
			} `json:"points"`
		} `json:"metric"`
		Property []struct {
			Entity string `json:"entity"`
			Points []struct {
				Value string `json:"value"`
			} `json:"points"`
		} `json:"property"`
		Events []struct {
			Entity  string `json:"entity"`
			Message string `json:"message"`
		} `json:"events"`
		Logs []struct {
			Entity  string `json:"entity"`
			Message string `json:"message"`
		} `json:"logs"`
	} `json:"results"`
}

func (f *viewsFixture) run(t *testing.T, tok string, bindings ...map[string]any) viewRunWire {
	t.Helper()
	var out viewRunWire
	if err := json.Unmarshal(f.c.do(tok, http.MethodPost, "/views:run", map[string]any{"bindings": bindings}, http.StatusOK), &out); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	return out
}

func metricBinding(extra map[string]any) map[string]any {
	b := map[string]any{"primitive": "metric", "kind": "component", "keys": []string{"room-temperature"}, "window_seconds": 3600}
	for k, v := range extra {
		b[k] = v
	}
	return b
}

// sseEvent is one Server-Sent Event as the wire framed it.
type sseEvent struct {
	ID    string
	Event string
	Data  string
}

type viewTailWire struct {
	Cursor   string `json:"cursor"`
	Bindings []struct {
		Binding int `json:"binding"`
		Metric  []struct {
			Entity string  `json:"entity"`
			Value  float64 `json:"value"`
		} `json:"metric"`
		Events []struct {
			Entity  string `json:"entity"`
			Message string `json:"message"`
		} `json:"events"`
		Logs []struct {
			Entity  string `json:"entity"`
			Message string `json:"message"`
		} `json:"logs"`
	} `json:"bindings"`
}

// watch is one open /views:watch connection, its events on a channel.
type watch struct {
	events chan sseEvent
	status int
	header http.Header
	cancel context.CancelFunc
}

// openWatch opens one stream; the test reads its events until it has what it
// waits for, then closes it.
func (f *viewsFixture) openWatch(t *testing.T, tok string, bindings []map[string]any, lastEventID string) *watch {
	t.Helper()
	raw, _ := json.Marshal(bindings)
	return f.openWatchQuery(t, tok, "bindings="+url.QueryEscape(string(raw)), lastEventID)
}

// openWatchQuery opens one stream with the query given.
func (f *viewsFixture) openWatchQuery(t *testing.T, tok, query, lastEventID string) *watch {
	t.Helper()
	ctx, cancel := context.WithCancel(f.ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.base+"/api/v1/views:watch?"+query, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("open watch: %v", err)
	}
	w := &watch{events: make(chan sseEvent, 256), status: resp.StatusCode, header: resp.Header, cancel: cancel}
	t.Cleanup(cancel)
	go func() {
		defer resp.Body.Close()
		defer close(w.events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.Event != "" || ev.Data != "" {
					w.events <- ev
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, "id: "):
				ev.ID = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				ev.Event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.Data += strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return w
}

// awaitUnfollowed blocks until no stream follows the change lane, the server
// having seen every closed watch go.
func (f *viewsFixture) awaitUnfollowed(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.gw.ViewTail().Following() {
		if time.Now().After(deadline) {
			t.Fatal("a closed watch still follows changes after 10s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// until reads events until done says it has what it waits for, failing on a
// reset or the stream ending first.
func (w *watch) until(t *testing.T, what string, done func(sseEvent) bool) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case ev, ok := <-w.events:
			if !ok {
				t.Fatalf("the stream ended before %s", what)
			}
			if ev.Event == "reset" {
				t.Fatalf("the stream reset (%s) before %s", ev.Data, what)
			}
			if done(ev) {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func tailOf(t *testing.T, ev sseEvent) viewTailWire {
	t.Helper()
	var out viewTailWire
	if ev.Event == "rows" {
		if err := json.Unmarshal([]byte(ev.Data), &out); err != nil {
			t.Fatalf("decode rows %q: %v", ev.Data, err)
		}
	}
	return out
}

// customRoleTok mints a user holding one custom role, all-scoped, so a
// test can withhold exactly one permission.
func (f *viewsFixture) customRoleTok(t *testing.T, role string, perms []string) string {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits) values ($1, false, $2, '{}')`, role, perms); err != nil {
		t.Fatalf("insert role: %v", err)
	}
	return userWithGrants(t, f.ctx, f.dsn, role+"-svc", []grant{{role: role, scopeKind: "all"}})
}

// A viewer scoped to group A (location loc-a) reads through a binding only
// what that scope reaches: a kind selector resolves to group A's component
// alone, a literal ref to group B's is the same 404 as one that does not
// exist, and the live tail carries none of group B's samples.
func TestViewsBindingIsScoped(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	var locA string
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := conn.QueryRow(f.ctx, `select id::text from location where name = 'loc-a'`).Scan(&locA); err != nil {
		t.Fatalf("loc-a: %v", err)
	}
	conn.Close(f.ctx)
	viewer := setupScopedViewer(t, f.ctx, f.dsn, "group-a-viewer", "viewer", "location", locA)

	f.pushMetric("codec-a", 21)
	f.pushMetric("codec-b", 99)
	waitFor(t, "both samples landed", func() bool {
		r := f.run(t, f.ownerTok, metricBinding(nil))
		return len(r.Results[0].Metric) == 2
	})

	got := f.run(t, viewer, metricBinding(nil)).Results[0]
	if len(got.Entities) != 1 || got.Entities[0].Name != "codec-a" {
		t.Fatalf("the kind selector resolved %+v for a group A viewer, want codec-a alone", got.Entities)
	}
	if len(got.Metric) != 1 || got.Metric[0].Entity != got.Entities[0].ID || got.Metric[0].Points[0].Value != 21 {
		t.Fatalf("the group A viewer's series: %+v", got.Metric)
	}
	codecA := got.Entities[0].ID

	for _, ref := range []string{"codec-b", "no-such-codec"} {
		status, body := f.c.send(viewer, http.MethodPost, "/views:run", map[string]any{"bindings": []map[string]any{metricBinding(map[string]any{"refs": []string{ref}})}})
		if status != http.StatusNotFound {
			t.Fatalf("a literal ref to %s: %d %s, want the non-disclosing 404", ref, status, body)
		}
	}
	if status, _ := f.c.send(viewer, http.MethodGet, "/views:watch?bindings="+url.QueryEscape(`[{"primitive":"metric","kind":"component","refs":["codec-b"],"keys":["room-temperature"],"window_seconds":3600}]`), nil); status != http.StatusNotFound {
		t.Fatalf("a watch on an out-of-scope ref: %d, want 404 before the stream opens", status)
	}

	w := f.openWatch(t, viewer, []map[string]any{metricBinding(map[string]any{"cursor": got.Cursor})}, "")
	if w.status != http.StatusOK {
		t.Fatalf("watch status %d", w.status)
	}
	// Group B's sample lands first, so the stream has passed it by the time
	// group A's arrives.
	f.pushMetric("codec-b", 98)
	waitFor(t, "group B's second sample landed", func() bool {
		r := f.run(t, f.ownerTok, metricBinding(map[string]any{"refs": []string{"codec-b"}}))
		return len(r.Results[0].Metric) == 1 && len(r.Results[0].Metric[0].Points) == 2
	})
	f.pushMetric("codec-a", 22)
	w.until(t, "group A's live sample", func(ev sseEvent) bool {
		for _, b := range tailOf(t, ev).Bindings {
			for _, m := range b.Metric {
				if m.Entity != codecA {
					t.Fatalf("the group A viewer's tail carried another entity's sample: %+v", m)
				}
				if m.Value == 22 {
					return true
				}
			}
		}
		return false
	})
}

// The route is refused without view:read, and a binding is refused without
// its primitive's read permission (the kind it reads) even with view:read.
func TestViewsBindingNeedsViewReadAndTheKindsRead(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	noView := f.customRoleTok(t, "component-reader", []string{"component:read"})
	noKind := f.customRoleTok(t, "view-only", []string{"view:read"})
	body := map[string]any{"bindings": []map[string]any{metricBinding(nil)}}
	watchPath := "/views:watch?bindings=" + url.QueryEscape(`[{"primitive":"metric","kind":"component","keys":["room-temperature"],"window_seconds":3600}]`)

	if status, _ := f.c.send(noView, http.MethodPost, "/views:run", body); status != http.StatusForbidden {
		t.Fatalf("run without view:read: %d, want 403", status)
	}
	if status, _ := f.c.send(noView, http.MethodGet, watchPath, nil); status != http.StatusForbidden {
		t.Fatalf("watch without view:read: %d, want 403", status)
	}
	status, out := f.c.send(noKind, http.MethodPost, "/views:run", body)
	if status != http.StatusForbidden || !strings.Contains(string(out), "component:read") {
		t.Fatalf("run without component:read: %d %s, want a 403 naming component:read", status, out)
	}
	if status, _ := f.c.send(noKind, http.MethodGet, watchPath, nil); status != http.StatusForbidden {
		t.Fatalf("watch without component:read: %d, want 403", status)
	}
}

// With samples landing while the history is read, the history and the live
// stream from its cursor meet with no gap and no duplicate: every sample
// arrives exactly once.
func TestViewsHistoryAndLiveMeetWithNoGapOrDuplicate(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	const n = 30
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= n; i++ {
			f.pushMetric("codec-a", float64(i))
		}
	}()
	// Read the history mid-stream of pushes.
	waitFor(t, "some samples landed", func() bool {
		r := f.run(t, f.ownerTok, metricBinding(map[string]any{"refs": []string{"codec-a"}}))
		return len(r.Results[0].Metric) == 1 && len(r.Results[0].Metric[0].Points) >= 3
	})
	hist := f.run(t, f.ownerTok, metricBinding(map[string]any{"refs": []string{"codec-a"}}))
	seen := map[float64]int{}
	for _, p := range hist.Results[0].Metric[0].Points {
		seen[p.Value]++
	}
	w := f.openWatch(t, f.ownerTok, []map[string]any{metricBinding(map[string]any{"refs": []string{"codec-a"}, "cursor": hist.Results[0].Cursor})}, "")
	w.until(t, "every sample", func(ev sseEvent) bool {
		for _, b := range tailOf(t, ev).Bindings {
			for _, m := range b.Metric {
				seen[m.Value]++
			}
		}
		return len(seen) == n
	})
	wg.Wait()
	for i := 1; i <= n; i++ {
		if seen[float64(i)] != 1 {
			t.Fatalf("sample %d arrived %d times across the history and the stream, want exactly once", i, seen[float64(i)])
		}
	}
}

// A dropped stream resumes from the last event id it delivered: the
// reconnect carries what landed while it was down, and nothing it already
// delivered, even though the binding's own cursor is older.
func TestViewsWatchResumesFromItsLastEventWithNoDuplicates(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	hist := f.run(t, f.ownerTok, metricBinding(map[string]any{"refs": []string{"codec-a"}}))
	bindings := []map[string]any{metricBinding(map[string]any{"refs": []string{"codec-a"}, "cursor": hist.Results[0].Cursor})}

	w := f.openWatch(t, f.ownerTok, bindings, "")
	f.pushMetric("codec-a", 1)
	var last string
	w.until(t, "the first sample", func(ev sseEvent) bool {
		if ev.ID != "" {
			last = ev.ID
		}
		rows := tailOf(t, ev)
		return len(rows.Bindings) == 1 && len(rows.Bindings[0].Metric) == 1 && rows.Bindings[0].Metric[0].Value == 1
	})
	w.cancel()

	f.pushMetric("codec-a", 2)
	waitFor(t, "the sample sent while the stream was down", func() bool {
		r := f.run(t, f.ownerTok, metricBinding(map[string]any{"refs": []string{"codec-a"}}))
		return len(r.Results[0].Metric) == 1 && len(r.Results[0].Metric[0].Points) == 2
	})
	again := f.openWatch(t, f.ownerTok, bindings, last)
	f.pushMetric("codec-a", 3)
	var got []float64
	again.until(t, "the samples after the last event", func(ev sseEvent) bool {
		for _, b := range tailOf(t, ev).Bindings {
			for _, m := range b.Metric {
				got = append(got, m.Value)
			}
		}
		return len(got) >= 2
	})
	if fmt.Sprint(got) != "[2 3]" {
		t.Fatalf("the resumed stream carried %v, want [2 3]: the one it had delivered again, or a gap", got)
	}
}

// One stream serves every binding of a page: a metric, an event and a log
// binding over one connection each get their own rows, tagged by index.
func TestViewsWatchServesEveryBindingOnOneConnection(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	bindings := []map[string]any{
		metricBinding(map[string]any{"refs": []string{"codec-a"}}),
		{"primitive": "event", "kind": "component", "refs": []string{"codec-a"}, "keys": []string{"call-started"}, "window_seconds": 3600},
		{"primitive": "log", "kind": "component", "refs": []string{"codec-a"}, "severity": "error", "window_seconds": 3600},
	}
	w := f.openWatch(t, f.ownerTok, bindings, "")
	w.until(t, "the stream's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	f.push("codec-a", map[string]any{
		"metrics": []map[string]any{{"name": "room-temperature", "value": 20}},
		"events":  []map[string]any{{"name": "call-started", "message": "call up"}},
		"logs":    []map[string]any{{"message": "quiet", "severity": "info"}, {"message": "loud", "severity": "error"}},
	})
	got := map[int]string{}
	w.until(t, "every binding's row", func(ev sseEvent) bool {
		for _, b := range tailOf(t, ev).Bindings {
			switch {
			case len(b.Metric) > 0:
				got[b.Binding] = fmt.Sprint(b.Metric[0].Value)
			case len(b.Events) > 0:
				got[b.Binding] = b.Events[0].Message
			case len(b.Logs) > 0:
				if len(b.Logs) != 1 {
					t.Fatalf("the log binding carried %+v, want only the error line", b.Logs)
				}
				got[b.Binding] = b.Logs[0].Message
			}
		}
		return len(got) == 3
	})
	if got[0] != "20" || got[1] != "call up" || got[2] != "loud" {
		t.Fatalf("rows per binding: %v", got)
	}
}

// ends reads the stream until the server ends it, failing on a reset or on it
// running past within.
func (w *watch) ends(t *testing.T, what string, within time.Duration) {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev, ok := <-w.events:
			if !ok {
				return
			}
			if ev.Event == "reset" {
				t.Fatalf("the stream reset (%s), want it to end because %s", ev.Data, what)
			}
		case <-deadline:
			t.Fatalf("the stream ran past %s, want it ended because %s", within, what)
		}
	}
}

// A watch is not forever on the scope it resolved at connect: the server ends
// it once it has run its lifetime, so the client reconnects and resolves again,
// and it carries a last mark first so the reconnect resumes with no gap.
func TestViewsWatchEndsAtItsLifetime(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t, api.WithViewWatchLimits(0, time.Second, 0))
	// The server's lifetime timer starts after it accepts the request, so the
	// earliest it can fire is one lifetime after this instant. Taking the
	// baseline once the headers are back instead lets a stalled client
	// goroutine start its clock late and read the server's on-time end as early.
	start := time.Now()
	w := f.openWatch(t, f.ownerTok, []map[string]any{metricBinding(nil)}, "")
	// A loaded runner can hold this goroutine for most of the lifetime after
	// the headers arrive; the stall is forced here. It is the guard on the
	// baseline above: moving `start` below this sleep (the old order) reads
	// the end as ~200ms and fails the test every run.
	time.Sleep(800 * time.Millisecond)
	w.ends(t, "it ran its lifetime", 10*time.Second)
	if took := time.Since(start); took < time.Second {
		t.Fatalf("the stream ended after %s, before its lifetime", took)
	}
}

// The heartbeat rechecks the caller the stream opened for: a session revoked,
// or grants changed, ends the stream, and the reconnect answers honestly.
func TestViewsWatchEndsWhenItsCallerNoLongerStands(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t, api.WithViewWatchLimits(0, 0, 200*time.Millisecond))
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(f.ctx)
	bindings := []map[string]any{metricBinding(nil)}

	revoked := userWithGrants(t, f.ctx, f.dsn, "revoked-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	w := f.openWatch(t, revoked, bindings, "")
	w.until(t, "the opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	if _, err := conn.Exec(f.ctx, `delete from credential where secret_hash = $1`, auth.HashToken(revoked)); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	w.ends(t, "its session was revoked", 5*time.Second)
	if again := f.openWatch(t, revoked, bindings, ""); again.status != http.StatusUnauthorized {
		t.Fatalf("a reconnect on the revoked session: %d, want 401", again.status)
	}

	regranted := userWithGrants(t, f.ctx, f.dsn, "regranted-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	w = f.openWatch(t, regranted, bindings, "")
	w.until(t, "the opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	if _, err := conn.Exec(f.ctx, `delete from user_grant where user_id = (select user_id from credential where secret_hash = $1)`, auth.HashToken(regranted)); err != nil {
		t.Fatalf("drop the grants: %v", err)
	}
	w.ends(t, "its grants changed", 5*time.Second)
	if again := f.openWatch(t, regranted, bindings, ""); again.status != http.StatusForbidden {
		t.Fatalf("a reconnect with no grants: %d, want 403", again.status)
	}

	steady := f.openWatch(t, f.ownerTok, bindings, "")
	beats := 0
	steady.until(t, "three heartbeats on a caller that still stands", func(ev sseEvent) bool {
		if ev.Event == "mark" {
			beats++
		}
		return beats >= 4
	})
}

// One user holds a bounded number of watches open: past it the open is a
// 429, and a watch the client closes frees its place.
func TestViewsWatchRefusesPastThePerUserLimit(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t, api.WithViewWatchLimits(2, 0, 0))
	bindings := []map[string]any{metricBinding(nil)}
	first := f.openWatch(t, f.ownerTok, bindings, "")
	second := f.openWatch(t, f.ownerTok, bindings, "")
	if first.status != http.StatusOK || second.status != http.StatusOK {
		t.Fatalf("the first two watches: %d and %d, want 200", first.status, second.status)
	}
	if third := f.openWatch(t, f.ownerTok, bindings, ""); third.status != http.StatusTooManyRequests {
		t.Fatalf("a third watch: %d, want 429", third.status)
	}
	other := userWithGrants(t, f.ctx, f.dsn, "other-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	if w := f.openWatch(t, other, bindings, ""); w.status != http.StatusOK {
		t.Fatalf("another user's watch: %d, want 200: the limit is per user", w.status)
	}
	first.cancel()
	waitFor(t, "the closed watch's place freed", func() bool {
		w := f.openWatch(t, f.ownerTok, bindings, "")
		w.cancel()
		return w.status == http.StatusOK
	})
}

// changedOf decodes a changed event.
func changedOf(t *testing.T, ev sseEvent) (out struct {
	Topic, Kind, ID, Op string
	V                   uint64
}) {
	t.Helper()
	if err := json.Unmarshal([]byte(ev.Data), &out); err != nil {
		t.Fatalf("decode changed %q: %v", ev.Data, err)
	}
	return out
}

// topicsQuery is a watch query following topics alone.
func topicsQuery(topics, cursor string) string {
	q := "topics=" + url.QueryEscape(topics)
	if cursor != "" {
		q += "&topics_cursor=" + url.QueryEscape(cursor)
	}
	return q
}

// A watch's topics name each entity a write moved (#2731): a slot declared
// on a system is a change to the system, and an alarm on a component a
// change to it, each on the stream within a second of the write committing.
// The stream says not to buffer it and when to reconnect.
func TestViewsWatchTopicsNameAChange(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	all := scope.Set{All: true}
	loc := "loc-a"
	sys, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "sys-a", LocationName: &loc}, all, all, all)
	if err != nil {
		t.Fatalf("create system: %v", err)
	}
	w := f.openWatchQuery(t, f.ownerTok, topicsQuery("system:sys-a,component:codec-a", ""), "")
	if w.status != http.StatusOK || w.header.Get("X-Accel-Buffering") != "no" || w.header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("the watch answered %d %v", w.status, w.header)
	}
	w.until(t, "the stream's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })

	at := time.Now()
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", "sys-a", storage.SystemSlotSpec{Name: "display", Quorum: new(1)}); err != nil {
		t.Fatalf("declare a slot: %v", err)
	}
	w.until(t, "the system's change", func(ev sseEvent) bool {
		if ev.Event != "changed" {
			return false
		}
		c := changedOf(t, ev)
		return c.Topic == "system:sys-a" && c.Kind == "system" && c.ID == sys.ID && c.Op == "update"
	})
	if took := time.Since(at); took > time.Second {
		t.Fatalf("the system's change reached the stream %s after the write, want within a second", took)
	}
	if _, err := f.gw.RaiseAlarm(f.ctx, "", "codec-a", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	w.until(t, "the component's change", func(ev sseEvent) bool {
		return ev.Event == "changed" && changedOf(t, ev).Topic == "component:codec-a"
	})
}

// A viewer scoped to one location follows topics only inside it: a topic
// outside it is told apart from one that does not exist by nothing on the
// stream (each is named in a gone event and dropped), the topics beside it
// stay live (#2734), and a change to an entity outside it never appears on
// their stream.
func TestViewsWatchTopicsAreScoped(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	var locA, codecB string
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := conn.QueryRow(f.ctx, `select (select id::text from location where name = 'loc-a'), (select id::text from component where name = 'codec-b')`).Scan(&locA, &codecB); err != nil {
		t.Fatalf("ids: %v", err)
	}
	conn.Close(f.ctx)
	viewer := setupScopedViewer(t, f.ctx, f.dsn, "group-a-topics", "viewer", "location", locA)

	for _, topic := range []string{"component:codec-b", "component:" + codecB, "component:no-such-codec", "system:no-such-system"} {
		w := f.openWatchQuery(t, viewer, topicsQuery("component:codec-a,"+topic, ""), "")
		if w.status != http.StatusOK {
			t.Fatalf("a watch naming %s beside a topic in scope answered %d, want the stream open", topic, w.status)
		}
		var gone string
		w.until(t, "the gone event for "+topic, func(ev sseEvent) bool {
			if ev.Event != "gone" {
				return false
			}
			gone = ev.Data
			return true
		})
		if want := `{"topics":["` + topic + `"]}`; gone != want {
			t.Fatalf("topic %s outside the viewer's scope or absent: gone event %s, want %s", topic, gone, want)
		}
		w.cancel()
	}
	for _, bad := range []string{"", "location:loc-a", "codec-a"} {
		if status, _ := f.c.send(viewer, http.MethodGet, "/views:watch?"+topicsQuery(bad, ""), nil); status != http.StatusUnprocessableEntity {
			t.Fatalf("topics %q: %d, want 422", bad, status)
		}
	}

	w := f.openWatchQuery(t, viewer, topicsQuery("component:codec-a,component:codec-b", ""), "")
	w.until(t, "the stream's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	if _, err := f.gw.RaiseAlarm(f.ctx, "", "codec-b", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	if _, err := f.gw.RaiseAlarm(f.ctx, "", "codec-a", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"}); err != nil {
		t.Fatalf("raise alarm: %v", err)
	}
	w.until(t, "codec-a's change", func(ev sseEvent) bool {
		if ev.Event == "gone" {
			return false
		}
		if strings.Contains(ev.Data, codecB) || strings.Contains(ev.Data, "codec-b") {
			t.Fatalf("the group A viewer's stream named codec-b: %s", ev.Data)
		}
		return ev.Event == "changed" && changedOf(t, ev).Topic == "component:codec-a"
	})
}

// A reconnect from the last event id the stream sent carries the change made
// while it was down and repeats none it delivered; a position the tail cannot
// order (another boot's) is a reset naming the topics, so the page refetches.
func TestViewsWatchTopicsResumeWithNoRepeat(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	raise := func(key string) {
		t.Helper()
		if _, err := f.gw.RaiseAlarm(f.ctx, "", "codec-a", storage.AlarmSpec{Severity: "high", Message: key, DedupKey: key}); err != nil {
			t.Fatalf("raise alarm: %v", err)
		}
	}
	w := f.openWatchQuery(t, f.ownerTok, topicsQuery("component:codec-a", ""), "")
	w.until(t, "the stream's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	raise("one")
	var last string
	var first uint64
	w.until(t, "the first change", func(ev sseEvent) bool {
		if ev.ID != "" {
			last = ev.ID
		}
		if ev.Event == "changed" {
			first = changedOf(t, ev).V
		}
		return ev.Event == "changed" && ev.ID != ""
	})
	// A second stream keeps the topics followed through the reconnect (a
	// page open elsewhere), so no notice goes unpublished in the gap.
	keep := f.openWatchQuery(t, f.ownerTok, topicsQuery("component:codec-a", ""), "")
	keep.until(t, "the second stream's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	w.cancel()

	raise("two")
	again := f.openWatchQuery(t, f.ownerTok, topicsQuery("component:codec-a", last), "")
	var vs []uint64
	again.until(t, "the change made while the stream was down", func(ev sseEvent) bool {
		if ev.Event == "changed" {
			vs = append(vs, changedOf(t, ev).V)
		}
		return len(vs) == 1
	})
	raise("three")
	again.until(t, "the next change", func(ev sseEvent) bool {
		if ev.Event == "changed" {
			vs = append(vs, changedOf(t, ev).V)
		}
		return len(vs) == 2
	})
	if vs[0] <= first || vs[1] <= vs[0] {
		t.Fatalf("the resumed stream carried %v after %d: a change repeated", vs, first)
	}

	keep.cancel()
	again.cancel()
	// Closing a client's end does not free the server's place: the handler
	// gives it back only once it notices the disconnect, so a change raised
	// at once is still published to a stream that is on its way out, the
	// resume finds no gap, and opens with a mark (#2992). Wait for the place
	// to be given back, the state the assertion below is about.
	f.awaitUnfollowed(t)
	// With nobody following, a change goes unpublished: a resume across it
	// cannot vouch for what it missed, and resets rather than stay silent.
	raise("four")
	missed := f.openWatchQuery(t, f.ownerTok, topicsQuery("component:codec-a", last), "")
	select {
	case ev := <-missed.events:
		if ev.Event != "reset" || !strings.Contains(ev.Data, `"topics":true`) {
			t.Fatalf("a resume across an unfollowed change opened with %+v, want a reset naming the topics", ev)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no reset for a resume across an unfollowed change")
	}

	gone := f.openWatchQuery(t, f.ownerTok, topicsQuery("component:codec-a", "0123456789ab.1"), "")
	select {
	case ev := <-gone.events:
		if ev.Event != "reset" || !strings.Contains(ev.Data, `"topics":true`) {
			t.Fatalf("a position from another boot opened with %+v, want a reset naming the topics", ev)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no reset for a position from another boot")
	}
}

// The ordering #2992 flaked on, held still: whether a resume across a change
// resets depends on whether a stream still followed the topics when the change
// landed. A stream held open stands in for one whose client has gone but whose
// handler has not yet noticed; the change is published to it, so the resume has
// no gap and opens with a mark. Once the place is given back, the same change
// goes unpublished and the resume resets.
func TestViewsWatchTopicsResumeOrderingAgainstTheFollowPlace(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	raise := func(key string) {
		t.Helper()
		if _, err := f.gw.RaiseAlarm(f.ctx, "", "codec-a", storage.AlarmSpec{Severity: "high", Message: key, DedupKey: key}); err != nil {
			t.Fatalf("raise alarm: %v", err)
		}
	}
	first := f.openWatchQuery(t, f.ownerTok, topicsQuery("component:codec-a", ""), "")
	first.until(t, "the opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	raise("one")
	var last string
	first.until(t, "the first change", func(ev sseEvent) bool {
		if ev.ID != "" {
			last = ev.ID
		}
		return ev.Event == "changed" && ev.ID != ""
	})
	// A still-open stream is the window: its place is held, as a closing
	// stream's is until its handler returns.
	holder := f.openWatchQuery(t, f.ownerTok, topicsQuery("component:codec-a", ""), "")
	holder.until(t, "the holder's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	first.cancel()

	raise("two")
	published := f.openWatchQuery(t, f.ownerTok, topicsQuery("component:codec-a", last), "")
	published.until(t, "the change published to the held place", func(ev sseEvent) bool { return ev.Event == "changed" })

	published.cancel()
	holder.cancel()
	f.awaitUnfollowed(t)
	raise("three")
	missed := f.openWatchQuery(t, f.ownerTok, topicsQuery("component:codec-a", last), "")
	select {
	case ev := <-missed.events:
		if ev.Event != "reset" || !strings.Contains(ev.Data, `"topics":true`) {
			t.Fatalf("a resume across a change nobody followed opened with %+v, want a reset naming the topics", ev)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no reset for a resume across a change nobody followed")
	}
}

// TestViewsEventRowsNameTheRuleAsTheEventsListDoes: a history row carries the
// deriving rule's id (#1832) exactly as the events list does, to a reader who
// cannot open the rule too, and a deleted rule keeps its name with no id.
func TestViewsEventRowsNameTheRuleAsTheEventsListDoes(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	// Before the first request: the server reads roles once.
	reader := f.customRoleTok(t, "vr-reader", []string{"view:read", "component:read", "event:read"})
	rule := map[string]any{"name": "vr-watch", "sample_key": "endpoint-reachable",
		"fire_criteria": map[string]any{"op": "eq", "value": "down"}, "severity": "high", "fire_event_type": "rule-fired"}
	f.c.do(f.ownerTok, http.MethodPost, "/event-rules", rule, http.StatusCreated)
	f.c.do(f.ownerTok, http.MethodPost, "/event-rules/local/vr-watch/bindings", map[string]any{"component": "codec-a"}, http.StatusCreated)
	if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "codec-a",
		Key: "endpoint-reachable", Instance: "tcp", Value: "down", TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	f.c.do(reader, http.MethodGet, "/event-rules/local/vr-watch", nil, http.StatusForbidden)

	type row struct {
		Key             string `json:"key"`
		DerivedByRule   string `json:"derived_by_rule"`
		DerivedByRuleID string `json:"derived_by_rule_id"`
	}
	fired := func(rows []row) row {
		t.Helper()
		for _, r := range rows {
			if r.Key == "rule-fired" {
				return r
			}
		}
		t.Fatalf("rows = %+v, want a rule-fired one", rows)
		return row{}
	}
	both := func(tok string) (view, list row) {
		t.Helper()
		var v struct {
			Results []struct {
				Events []row `json:"events"`
			} `json:"results"`
		}
		b := map[string]any{"primitive": "event", "kind": "component", "refs": []string{"codec-a"}, "window_seconds": 3600}
		if err := json.Unmarshal(f.c.do(tok, http.MethodPost, "/views:run", map[string]any{"bindings": []any{b}}, http.StatusOK), &v); err != nil {
			t.Fatal(err)
		}
		var l struct {
			Events []row `json:"events"`
		}
		if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/components/codec-a/events", nil, http.StatusOK), &l); err != nil {
			t.Fatal(err)
		}
		return fired(v.Results[0].Events), fired(l.Events)
	}

	// The rule's evaluation may land after the write returns.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		var l struct {
			Events []row `json:"events"`
		}
		if err := json.Unmarshal(f.c.do(f.ownerTok, http.MethodGet, "/components/codec-a/events", nil, http.StatusOK), &l); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(l.Events, func(r row) bool { return r.Key == "rule-fired" }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the rule never fired: %+v", l.Events)
		}
	}
	for _, tok := range []string{f.ownerTok, reader} {
		view, list := both(tok)
		if view.DerivedByRuleID == "" || view != list || view.DerivedByRule != "vr-watch" {
			t.Fatalf("view row %+v, events list row %+v, want the same, with the live rule's id", view, list)
		}
	}
	f.c.do(f.ownerTok, http.MethodDelete, "/event-rules/local/vr-watch", nil, http.StatusNoContent)
	view, list := both(reader)
	if view.DerivedByRuleID != "" || view.DerivedByRule != "vr-watch" || view != list {
		t.Fatalf("after the delete view row %+v, events list row %+v, want the name and no id", view, list)
	}
}
