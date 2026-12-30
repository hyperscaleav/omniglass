package bus

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// A table read through the real consumer (#2886, ADR-2877 points 3 and 4):
// the simulated meeting platform's room list read by a records poll with no
// identity is a table on the managing component itself, each room one instance of
// participant-count named by its id, observed by the endpoint. A row is live
// while the latest complete read saw it, and the identified fan-out of the
// same list (#1386) is unchanged beside it (TestOnePollFansEveryPageOut).

// tableRoomsFunction is the shipped ucc-rooms dashboard poll read as a table: its
// records and paging, no identity, each room named by its id.
func tableRoomsFunction(t *testing.T) (*driver.BakedFunction, *driver.SessionSpec) {
	t.Helper()
	sp, err := labcatalog.DriverSpec("ucc-rooms")
	if err != nil {
		t.Fatal(err)
	}
	poll := sp.Polls[1]
	req := poll.Request
	pg := *req.Paginate
	pg.Size = 2
	req.Paginate = &pg
	fn := &driver.BakedFunction{Driver: "ucc-table", Function: "rooms", Request: &req, Records: poll.Records,
		Instance: &driver.Extract{JSONPath: "id"},
		Emits:    []driver.BakedEmit{{Name: "participant-count", Lane: driver.LaneMetric, Extract: driver.Extract{JSONPath: "live_meeting.participants"}}}}
	return fn, sp.Session
}

// tableGroup maps a table poll's samples to its task's group as the outpost
// does (groupFor): metrics at their instance, the read's rows beside them.
func tableGroup(samples []collection.Sample, at time.Time) *ogv1.TaskGroup {
	g := &ogv1.TaskGroup{TaskId: "t-rooms", Ts: timestamppb.New(at)}
	for _, s := range samples {
		switch {
		case s.Lane == driver.LaneTable:
			g.TableRead = &ogv1.TableRead{Instances: s.Rows}
		case s.Name == "participant-count":
			g.Metrics = append(g.Metrics, &ogv1.MetricSample{Name: s.Name, Instance: s.Instance, Value: s.Value})
		}
	}
	return g
}

func (f *fanIngest) tick(t *testing.T, g *ogv1.TaskGroup) {
	t.Helper()
	f.deliver(t, collection.TelemetrySubject("outpost-a"), &ogv1.TelemetryBatch{OutpostId: "outpost-a", Groups: []*ogv1.TaskGroup{g}}, "")
}

func TestATableReadLandsOneInstancePerRowThroughTheConsumer(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	fn, session := tableRoomsFunction(t)
	// The managing component's endpoint runs a driver reading the room list as a
	// table, and t-rooms is that poll's task.
	spec, _ := json.Marshal(map[string]any{"version": 1, "transport": "http",
		"polls": []any{map[string]any{"name": "rooms", "schedule": map[string]string{"every": "30s"}, "request": map[string]string{"path": "/api/metrics/rooms"},
			"records": "rooms", "row": "room", "instance": map[string]string{"jsonpath": "id"},
			"emits": []any{map[string]any{"name": "participant-count", "extract": map[string]string{"jsonpath": "live_meeting.participants"}}}}}})
	drv, err := f.gw.CreateDriver(f.ctx, "", storage.Driver{Name: "ucc-table", Label: "UCC table", Version: "1.0.0", Spec: spec})
	if err != nil {
		t.Fatalf("a driver reading the room list as a table: %v", err)
	}
	baked, _ := json.Marshal(fn)
	if _, err := f.conn.Exec(f.ctx, `update endpoint set driver_id = $1::uuid where name = 'http'`, drv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Exec(f.ctx, `update task set spec = $1::jsonb where id = 't-rooms'`, string(baked)); err != nil {
		t.Fatal(err)
	}

	c := newPagedObserver(t)
	task := collection.DriverPollTask{Fn: fn, Transport: "http", Target: strings.TrimPrefix(c.srv.URL, "http://"), Timeout: 5 * time.Second,
		Auth: session, Secrets: map[string]map[string]string{"token": {"key": "ucc-lab-token"}}}
	samples, faults := (&collection.Runner{HTTPFetch: collection.NewHTTPFetcher()}).CollectDriverPoll(context.Background(), task)
	if len(faults) != 0 {
		t.Fatalf("faults %v", faults)
	}
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	g := tableGroup(samples, at)
	rooms := g.GetTableRead().GetInstances()
	if len(rooms) != 5 || !slices.Contains(rooms, "zr-huddle-north") {
		t.Fatalf("the read saw rows %v, want the platform's five rooms", rooms)
	}
	f.tick(t, g)

	// Each row keeps the outpost's time of the read beside its arrival, what a
	// settled command shows for a value the read found unchanged (#4242).
	var rowsAt int
	if err := f.conn.QueryRow(f.ctx, `select count(*) from table_instance where function_name = 'rooms' and last_outpost_read_at = $1`, at).Scan(&rowsAt); err != nil {
		t.Fatal(err)
	}
	if rowsAt != len(rooms) {
		t.Fatalf("rows holding the outpost's read time %s: %d, want %d", at, rowsAt, len(rooms))
	}

	// One series per room on the managing component itself, each at its room's
	// instance, observed by the endpoint; nothing fans out.
	var got []string
	rows, err := f.conn.Query(f.ctx, `select s.instance || '@' || s.source from metric_series s
		join metric_type t on t.id = s.metric_type_id where s.owner_id = $1::uuid and t.name = 'participant-count'`, f.managedBy)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	slices.Sort(got)
	want := make([]string, 0, len(rooms))
	for _, r := range rooms {
		want = append(want, r+"@http")
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("the managing component's participant-count series %v, want one per room %v", got, want)
	}
	if rows := f.landed(t); len(rows) != 0 {
		t.Errorf("a table read fanned out %v", rows)
	}
	live := func() int {
		t.Helper()
		ms, err := f.gw.EffectiveMetrics(f.ctx, "component", "meetings-cloud", scope.Set{All: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if m.MetricTypeName == "participant-count" {
				return m.InstanceCount
			}
		}
		return 0
	}
	if n := live(); n != 5 {
		t.Fatalf("live rooms %d, want 5", n)
	}

	// The next complete read lacks two rooms: they are no longer live.
	next := tableGroup(samples, at.Add(30*time.Second))
	next.TableRead.Instances = rooms[:3]
	next.Metrics = next.Metrics[:0]
	f.tick(t, next)
	if n := live(); n != 3 {
		t.Fatalf("after a read of three rooms, live rooms %d, want 3", n)
	}

	// An empty room list is a complete read of no rows, carried by a group
	// with no sample: no room is live.
	f.tick(t, &ogv1.TaskGroup{TaskId: "t-rooms", Ts: timestamppb.New(at.Add(time.Minute)), TableRead: &ogv1.TableRead{}})
	if n := live(); n != 0 {
		t.Fatalf("after an empty read, live rooms %d, want none", n)
	}
}
