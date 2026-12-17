package storage_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// A service that only pushes has no endpoint to probe, so the server says how
// long it has been quiet, and the shipped not-heard rule raises its one
// outage alarm (#3633). Each test stops the database's clock and moves it: none
// waits.

// pushedSpec is a driver that only receives pushes, one every two minutes.
const pushedSpec = `{"version": 1, "provides": [{"type": "observation", "serves": "booking", "instances": "records", "for": "system",
	"values": ["booking-count"], "record_key": {"key": "ucc-room-id", "unique": true}, "expect_every": "2m"}]}`

// quietSpec is one that pushes only on change and promises nothing.
var quietSpec = strings.Replace(pushedSpec, `, "expect_every": "2m"`, "", 1)

type heardRig struct {
	t    *testing.T
	ctx  context.Context
	dsn  string
	gw   *storage.PG
	conn *pgx.Conn
	ids  map[string]string
	// last is when the pass last ran.
	last time.Time
}

func newHeardRig(t *testing.T) *heardRig {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	_, ctx, dsn := platformGatewayDSN(t)
	// A session reads the stopped clock only if it starts after the first stop.
	storagetest.StopClock(t, dsn, time.Now())
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	r := &heardRig{t: t, ctx: ctx, dsn: dsn, gw: gw, conn: conn, ids: map[string]string{}}
	r.product("lab-bookings", pushedSpec)
	return r
}

// product makes a local service product with its own driver.
func (r *heardRig) product(name, spec string) {
	r.t.Helper()
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(spec)}); err != nil {
		r.t.Fatalf("driver %s: %v", name, err)
	}
	if _, err := r.gw.CreateProduct(r.ctx, "", storage.Product{Name: name, Label: name, Kind: string(storage.ProductService), DriverID: &name, ComponentType: "display"}); err != nil {
		r.t.Fatalf("product %s: %v", name, err)
	}
}

// official binds the shipped rules to the named products, as the lab's seed
// does for its own.
func (r *heardRig) official(products ...string) {
	r.t.Helper()
	if err := r.gw.BindOfficialEventRules(r.ctx, storage.NamespaceLocal, products); err != nil {
		r.t.Fatal(err)
	}
}

func (r *heardRig) service(name, product string) {
	r.t.Helper()
	c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name, ProductName: &product}, all, all, all, all, all)
	if err != nil {
		r.t.Fatalf("component %s: %v", name, err)
	}
	r.ids[name] = c.ID
}

// heard records that the service pushed at a chosen time. The stamp a push
// itself writes is proven through the bus (TestAPushStampsItsServiceHeard).
func (r *heardRig) heard(name string, at time.Time) {
	r.t.Helper()
	if _, err := r.conn.Exec(r.ctx, `insert into component_push_live (component_id, last_pushed_at) values ($1, $2)
		on conflict (component_id) do update set last_pushed_at = excluded.last_pushed_at`, r.ids[name], at.Truncate(time.Microsecond)); err != nil {
		r.t.Fatal(err)
	}
}

// pass moves the database's clock to a time, writes the heard ages, and
// evaluates the rules on them.
func (r *heardRig) pass(at time.Time) {
	r.t.Helper()
	at = at.Truncate(time.Microsecond) // as Postgres keeps a time
	storagetest.StopClock(r.t, r.dsn, at)
	if _, err := r.gw.RecordHeardAges(r.ctx); err != nil {
		r.t.Fatalf("heard ages at %s: %v", at, err)
	}
	r.last = at
	if err := r.gw.SweepEventRules(r.ctx, at); err != nil {
		r.t.Fatal(err)
	}
}

// every runs the pass on its interval over (from, to].
func (r *heardRig) every(from, to time.Time) {
	r.t.Helper()
	for at := from.Add(storage.HeardAgeEvery); !at.After(to); at = at.Add(storage.HeardAgeEvery) {
		r.pass(at)
	}
}

// raised is the not-heard alarms ever raised on the service, and those open.
func (r *heardRig) raised(name string) (ever, open int) {
	r.t.Helper()
	alarms, err := r.gw.ListAlarms(r.ctx, name, storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, a := range alarms {
		if a.RaisedByRule == nil || *a.RaisedByRule != "not-heard" {
			r.t.Errorf("%s raised %v, want only not-heard", name, a.RaisedByRule)
			continue
		}
		ever++
		if a.ClearedAt == nil {
			open++
		}
	}
	return ever, open
}

func (r *heardRig) want(when, name string, ever, open int) {
	r.t.Helper()
	if e, o := r.raised(name); e != ever || o != open {
		r.t.Errorf("%s: %s has %d not-heard alarms, %d open; want %d and %d", when, name, e, o, ever, open)
	}
}

// ratio is the service's newest heard age.
func (r *heardRig) ratio(name string) float64 {
	r.t.Helper()
	var v float64
	if err := r.conn.QueryRow(r.ctx, `select m.value from `+storagetest.MetricRows+` m join metric_type t on t.id = m.metric_type_id
		where t.name = $1 and m.component_id = $2 order by m.ts desc limit 1`, writerclass.HeardAgeRatio, r.ids[name]).Scan(&v); err != nil {
		r.t.Fatalf("heard age of %s: %v", name, err)
	}
	return v
}

// A service that pushes and then stops raises one alarm on the service, once
// expect_every has passed with nothing, and it clears when it is heard.
func TestAServiceThatStopsPushingRaisesOneNotHeardAlarm(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.official("lab-bookings")
	r.service("bookings", "lab-bookings")
	start := time.Now().UTC().Add(-30 * time.Minute)
	r.pass(start)
	for at := start; at.Before(start.Add(3 * time.Minute)); at = at.Add(30 * time.Second) {
		r.heard("bookings", at)
		r.every(at, at.Add(30*time.Second))
	}
	r.want("while it pushes", "bookings", 0, 0)
	last := start.Add(150 * time.Second) // its last push

	r.every(r.last, last.Add(2*time.Minute))
	if got := r.ratio("bookings"); math.Abs(got-1) > 0.01 {
		t.Errorf("heard age at exactly expect_every = %v, want 1", got)
	}
	r.want("at exactly expect_every", "bookings", 0, 0)
	r.every(r.last, last.Add(2*time.Minute+15*time.Second))
	r.want("just past expect_every", "bookings", 1, 1)
	r.every(r.last, last.Add(10*time.Minute))
	r.want("after more quiet", "bookings", 1, 1)

	r.heard("bookings", r.last.Add(5*time.Second))
	r.every(r.last, r.last.Add(15*time.Second))
	r.want("once heard", "bookings", 1, 0)
	if alarms, _ := r.gw.ListAlarms(r.ctx, "bookings", storage.AlarmFilter{IncludeCleared: true}); len(alarms) != 1 || alarms[0].Severity != "high" {
		t.Errorf("alarms = %+v, want one, high", alarms)
	}
}

// A service just made has never pushed. It gets one whole expect_every to
// push for the first time, then raises like any quiet one.
func TestANewServiceGetsOneExpectEveryToPushFirst(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.official("lab-bookings")
	start := time.Now().UTC().Add(-30 * time.Minute)
	r.pass(start) // the server has long been running
	r.service("bookings", "lab-bookings")
	r.every(start, start.Add(15*time.Second+2*time.Minute))
	r.want("one expect_every after it was made", "bookings", 0, 0)
	r.every(r.last, r.last.Add(15*time.Second))
	r.want("past that, never heard", "bookings", 1, 1)
	r.heard("bookings", r.last)
	r.every(r.last, r.last.Add(15*time.Second))
	r.want("after its first push", "bookings", 1, 0)
}

// Time when no server was listening is not counted as quiet: the wait goes on
// from where it was. So a service that leaves room for one lost push raises no
// false alarm, and one already late keeps its alarm, since a restart never
// clears a true one.
func TestAServerAwayRaisesNoFalseNotHeardAlarm(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.official("lab-bookings")
	r.service("well", "lab-bookings")
	r.service("late", "lab-bookings")
	start := time.Now().UTC().Add(-3 * time.Hour)
	r.pass(start)
	for i := range 5 { // one push a minute, where its driver allows two
		at := start.Add(time.Duration(i) * time.Minute)
		r.heard("well", at)
		r.every(at, at.Add(time.Minute))
	}
	r.want("before the gap", "well", 0, 0)
	r.want("before the gap", "late", 1, 1)
	age := r.ratio("late")

	back := r.last.Add(time.Hour)
	r.pass(back)
	if got := r.ratio("well"); math.Abs(got-0.5) > 0.01 {
		t.Errorf("after the gap the heard age = %v, want 0.5, as before it", got)
	}
	if got := r.ratio("late"); math.Abs(got-age) > 0.01 {
		t.Errorf("after the gap the late one's heard age = %v, want %v, as before it", got, age)
	}
	// The push it made during the gap was lost. Its next comes a whole minute
	// after the server is back.
	r.every(back, back.Add(time.Minute))
	r.heard("well", back.Add(time.Minute))
	r.every(r.last, back.Add(2*time.Minute))
	r.want("heard again in time", "well", 0, 0)
	r.want("still quiet", "late", 1, 1)

	// One that stopped while the server was away has the rest of its wait to
	// be heard in, and no more.
	gone := r.last.Add(time.Hour)
	r.pass(gone)
	r.every(gone, gone.Add(time.Minute))
	r.want("the rest of the wait after the second gap", "well", 0, 0)
	r.every(r.last, gone.Add(time.Minute+15*time.Second))
	r.want("past it, still quiet", "well", 1, 1)
}

// A push that landed while the pass was away was heard, so quiet counts from
// the pass that finds it, not from before it.
func TestAPushDuringTheGapStartsTheWaitAgain(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.service("bookings", "lab-bookings")
	start := time.Now().UTC().Add(-3 * time.Hour)
	r.pass(start)
	r.every(start, start.Add(time.Minute))
	r.heard("bookings", r.last.Add(10*time.Minute))
	r.pass(r.last.Add(time.Hour))
	if got := r.ratio("bookings"); got != 0 {
		t.Errorf("heard age = %v, want 0", got)
	}
}

// Servers that restart often do not hide a quiet service: each restart only
// leaves out the time it took, so the wait still runs out.
func TestFrequentRestartsDoNotHideAQuietService(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.official("lab-bookings")
	r.service("bookings", "lab-bookings")
	r.pass(time.Now().UTC().Add(-3 * time.Hour))
	for range 4 { // four half minutes up, a minute down between each
		r.every(r.last, r.last.Add(30*time.Second))
		r.want("within expect_every of time up", "bookings", 0, 0)
		r.pass(r.last.Add(time.Minute))
	}
	r.every(r.last, r.last.Add(15*time.Second))
	r.want("past expect_every of time up", "bookings", 1, 1)
}

// What a server remembers of a pass that failed must not outlive its turn at
// the job. One whose pass was cut short, and that takes the job back days
// after another server had it, leaves a late service's alarm open.
func TestAServerBackAfterAFailedPassKeepsALateAlarm(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.official("lab-bookings")
	r.service("bookings", "lab-bookings")
	start := time.Now().UTC().Add(-80 * time.Hour)
	r.pass(start)
	cut, cancel := context.WithCancel(r.ctx)
	cancel()
	if _, err := r.gw.RecordHeardAges(cut); err == nil {
		t.Fatal("a pass cut short answered nil")
	}

	first := r.gw
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	r.gw = other
	r.every(start, start.Add(3*time.Minute))
	r.want("under the other server", "bookings", 1, 1)
	// Three days on, the other server is still passing every 15 seconds.
	if _, err := r.conn.Exec(r.ctx, `update pushed_component_watch set checked_at = $1`, start.Add(72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	r.gw, r.last = first, start.Add(72*time.Hour)
	r.every(r.last, r.last.Add(15*time.Second))
	r.want("the first server back", "bookings", 1, 1)
	if got := r.ratio("bookings"); got < 1000 {
		t.Errorf("heard age = %v, want the whole three days", got)
	}
}

// A heard age is the database's account alone: it stamps the pushes, so it
// says how long ago they were. A server whose own clock is off writes the same.
func TestAHeardAgeIsByTheDatabasesClock(t *testing.T) {
	t.Parallel()
	for name, off := range map[string]time.Duration{"the database ahead": 10 * time.Minute, "the database behind": -10 * time.Minute} {
		r := newHeardRig(t)
		r.service("bookings", "lab-bookings")
		at := time.Now().UTC().Add(off)
		r.pass(at.Add(-15 * time.Second))
		if _, err := r.conn.Exec(r.ctx, `update pushed_component_watch set waiting_since = $1`, at.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		r.heard("bookings", at.Add(-time.Minute))
		r.pass(at)
		if got := r.ratio("bookings"); math.Abs(got-0.5) > 0.01 {
			t.Errorf("%s: heard age = %v, want 0.5", name, got)
		}
	}
}

// A service that is no longer expected to push, since its driver dropped
// expect_every, reads zero once, so its open alarm clears.
func TestAServiceNoLongerExpectedClearsItsAlarm(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.official("lab-bookings")
	r.service("bookings", "lab-bookings")
	start := time.Now().UTC().Add(-30 * time.Minute)
	r.pass(start)
	r.every(start, start.Add(3*time.Minute))
	r.want("quiet", "bookings", 1, 1)
	d, err := r.gw.GetDriver(r.ctx, "lab-bookings")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.UpdateDriver(r.ctx, "", d.ID, storage.DriverPatch{Spec: []byte(quietSpec)}); err != nil {
		t.Fatal(err)
	}
	r.every(r.last, r.last.Add(15*time.Second))
	r.want("no longer expected", "bookings", 1, 0)
	if n, err := r.gw.RecordHeardAges(r.ctx); err != nil || n != 0 {
		t.Errorf("a later pass wrote %d (%v), want none", n, err)
	}
}

// The shipped rule binds to a lab product whose driver only receives pushes
// and says how often, and to no other product: not one that promises
// nothing, and not an operator's own, which the operator binds by hand.
func TestNotHeardBindsToTheProductsThatPromiseAPush(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.product("lab-quiet", quietSpec)
	r.product("their-bookings", pushedSpec)
	r.official("lab-bookings", "lab-quiet")
	bound := func() []string {
		rows, err := r.conn.Query(r.ctx, `select p.name from component_event_rule_binding b join component_event_rule e on e.id = b.rule_id
			join product p on p.id = b.product_id where e.name = 'not-heard' order by 1`)
		if err != nil {
			t.Fatal(err)
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return names
	}
	if got := bound(); fmt.Sprint(got) != "[lab-bookings]" {
		t.Fatalf("not-heard is bound to %v, want lab-bookings alone", got)
	}

	r.service("theirs", "their-bookings")
	start := time.Now().UTC().Add(-30 * time.Minute)
	r.pass(start)
	r.every(start, start.Add(3*time.Minute))
	r.want("unbound", "theirs", 0, 0)
	if got := r.ratio("theirs"); got <= 1 {
		t.Errorf("an unbound service's heard age = %v, want it written all the same", got)
	}
	if _, err := r.gw.CreateEventRuleBinding(r.ctx, "", "not-heard", storage.EventRuleBindingSpec{Product: "their-bookings"}, all, all); err != nil {
		t.Fatalf("bind by hand: %v", err)
	}
	r.every(r.last, r.last.Add(15*time.Second))
	r.want("bound by hand", "theirs", 1, 1)
}

// One pass costs the same statements for one service as for fifty.
func TestHeardAgesCostNothingPerService(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	cost := func(n int) int {
		t.Helper()
		for len(r.ids) < n {
			r.service(fmt.Sprintf("bookings-%d", len(r.ids)), "lab-bookings")
		}
		if _, err := gw.RecordHeardAges(r.ctx); err != nil {
			t.Fatal(err)
		}
		counter.Reset()
		if got, err := gw.RecordHeardAges(r.ctx); err != nil || got != n {
			t.Fatalf("wrote %d ages (%v), want %d", got, err, n)
		}
		return counter.N()
	}
	if one, many := cost(1), cost(50); one != many || one == 0 {
		t.Errorf("1 service costs %d statements and 50 cost %d, want the same", one, many)
	}
}

// A driver that only receives pushes has no endpoint to attach, and the
// refusal says where its values go instead.
func TestAPushedOnlyDriverTakesNoEndpoint(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.service("bookings", "lab-bookings")
	comp, drv := "bookings", "lab-bookings"
	_, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp}, all)
	if err == nil || !errors.Is(err, storage.ErrAttachInvalid) || !strings.Contains(err.Error(), "telemetry:push") {
		t.Errorf("attach = %v, want a refusal naming POST /telemetry:push", err)
	}
}

// A service that pushes only when something changes is quiet on a good day
// (#3633). Its health check is what shows it is up: while that answers, an
// hour of silence raises nothing, and when it stops answering the one alarm
// is the shipped reachability one, a root of its own.
func TestAQuietServiceWithAHealthCheckAlarmsOnlyWhenTheCheckStops(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	storagetest.SeedLabCatalog(t, r.gw)
	r.service("support", "support-desk")
	r.service("bookings", "booking-service") // the same hour, with no health check
	support := "support"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Transport: "https", Component: &support, Params: []byte(`{"target": "127.0.0.1:443"}`)}, all); err != nil {
		t.Fatal(err)
	}
	check := func(at time.Time, answer string) {
		t.Helper()
		if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["support"],
			Key: "endpoint-reachable", Instance: "https", Value: answer, TS: at}}); err != nil {
			t.Fatal(err)
		}
	}
	open := func() []storage.Alarm {
		t.Helper()
		alarms, err := r.gw.ListAlarms(r.ctx, "support", storage.AlarmFilter{IncludeCleared: true})
		if err != nil {
			t.Fatal(err)
		}
		return alarms
	}

	start := time.Now().UTC().Add(-90 * time.Minute)
	r.heard("support", start) // its last push: nothing has changed since
	r.pass(start)
	for at := start; !at.After(start.Add(time.Hour)); at = at.Add(30 * time.Second) {
		check(at, "up")
		r.every(at, at.Add(30*time.Second))
	}
	if got := open(); len(got) != 0 {
		t.Fatalf("a quiet hour with the health check answering raised %+v, want nothing", got)
	}
	r.want("the same hour with nothing to say it is up", "bookings", 1, 1)

	check(r.last, "down")
	// The rule waits out its sustain from when the sample arrived, which is now.
	if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got := open()
	if len(got) != 1 || got[0].RaisedByRule == nil || *got[0].RaisedByRule != "reachability-lost" || got[0].ClearedAt != nil || got[0].Caused() {
		t.Fatalf("the health check stopped: alarms = %+v, want one open root, reachability-lost", got)
	}
}

// A service that only pushes is heard from when it pushes, so its health is
// known from its first push on. Until then nothing has been heard and it
// reads unknown.
func TestAPushedServiceReadsHealthyOnceItHasPushed(t *testing.T) {
	t.Parallel()
	r := newHeardRig(t)
	r.service("bookings-1", "lab-bookings")
	want := func(health string) {
		t.Helper()
		if got, err := r.gw.ComponentHealth(r.ctx, r.ids["bookings-1"]); err != nil || got != health {
			t.Errorf("health is %q (%v), want %q", got, err, health)
		}
	}
	want("unknown")
	r.heard("bookings-1", time.Now())
	want("healthy")
}
