package labfootprint

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// lines runs q and returns its one-column rows.
func lines(t *testing.T, ctx context.Context, conn *pgx.Conn, q string) []string {
	t.Helper()
	rows, err := conn.Query(ctx, q)
	if err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// The server's own collection is no outpost row (#3513). It is not one of the
// lab's outposts, so none of the lab's per-outpost reads name it: not the list
// of outposts, not the per-outpost schedule, not the fleet's schedule hop, not
// the poll targets, and the ingest drain does not wait on it. What the server
// collects carries a null collector, as what it receives always has.
func TestIntegrationLabReadsNeverNameTheServerAsAnOutpost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if _, err := gw.EnsureMetricPartitions(ctx); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	edge, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-a"}, all, all)
	if err != nil {
		t.Fatal(err)
	}
	donor, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-donor"}, all, all)
	if err != nil {
		t.Fatal(err)
	}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`update outpost set platform_component_id = null where name = 'edge-donor'`)
	exec(`update outpost set last_heartbeat_at = now() where name = 'edge-a'`)

	var now time.Time
	if err := conn.QueryRow(ctx, `select now()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	at := now.Add(-time.Minute)
	plant := func(key, instance string, component string, collector string, value float64, ts time.Time) {
		t.Helper()
		exec(storagetest.WideMetricInsert("ts, owner_kind, component_id, metric_type_id, instance, value",
			`select $1::timestamptz, 'component', $2::uuid, id, $3::text, $5::float8 from metric_type where name = $4`),
			ts, component, instance, key, value)
		if collector != "" {
			exec(`update metric_series set collector_outpost_id = $1::uuid
				where instance = $2 and component_id = $3::uuid and collector_outpost_id is null`, collector, instance, component)
		}
	}
	// The server's collection counts a poll due and one skipped with a null
	// collector, and edge-a counts the same under its own id.
	plant(probekeys.PollDueCount, "p-server", comp.ID, "", 10, now.Add(-2*time.Minute))
	plant(probekeys.PollSkippedCount, "p-server", comp.ID, "", 1, now.Add(-2*time.Minute))
	plant(probekeys.PollDueCount, "p-edge", comp.ID, edge.UserID, 10, now.Add(-2*time.Minute))
	plant(probekeys.PollSkippedCount, "p-edge", comp.ID, edge.UserID, 1, now.Add(-2*time.Minute))
	// The server's platform component reports a schedule hop too, with no
	// collector.
	plant(writerclass.DeliveryInCount, "schedule/metric", *donor.PlatformComponentID, "", 7, now.Add(-2*time.Minute))
	plant(writerclass.DeliveryOutCount, "schedule/metric", *donor.PlatformComponentID, "", 7, now.Add(-2*time.Minute))

	from, to := now.Add(-5*time.Minute), now.Add(time.Minute)

	for _, n := range lines(t, ctx, conn, OutpostNamesQuery()) {
		if n == storage.ServerToken {
			t.Errorf("the lab's outpost names include the server: %v", lines(t, ctx, conn, OutpostNamesQuery()))
		}
	}
	for _, l := range lines(t, ctx, conn, ScheduleByOutpostQuery(from, to)) {
		if strings.HasPrefix(l, storage.ServerToken+"|") {
			t.Errorf("the per-outpost schedule names the server: %q", l)
		}
	}
	if got := lines(t, ctx, conn, ScheduleQuery(from, to)); len(got) != 0 {
		t.Errorf("the schedule hop counts the server's component: %v", got)
	}

	// The drain waits on live outposts that collect: edge-a has landed a sample
	// after the time. The server is no outpost, so it is not waited for.
	writer := storage.OutpostWriter(comp.ID, "ssh")
	writer.Outpost = edge.UserID
	if err := gw.InsertMetricSamples(ctx, writer, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp.ID,
		Key: "tcp-connect-time", Instance: "ssh", Value: 1, TS: at.Add(time.Second)}}); err != nil {
		t.Fatal(err)
	}
	var flag, epoch string
	if err := conn.QueryRow(ctx, drainedQuery(at, liveWindow)).Scan(&flag, &epoch); err != nil {
		t.Fatal(err)
	}
	if flag != "t" {
		t.Errorf("the drain waits on the server: %q, want t", flag)
	}

	// An endpoint pinned to the server has a poll task; it is no outpost's target.
	exec(`insert into endpoint (name, transport, component, pinned_to_server, params)
		values ('pinned', 'tcp', $1::uuid, true, '{"target":"10.0.0.1"}'::jsonb)`, comp.ID)
	exec(`insert into task (id, mode, endpoint_id, spec, enabled)
		values ('t-pinned', 'poll', (select id from endpoint where name = 'pinned'), '{}'::jsonb, true)`)
	for _, l := range lines(t, ctx, conn, `select n from (`+pollTargetsQuery+`) q(n, c, t, e)`) {
		if l == storage.ServerToken {
			t.Errorf("the poll targets name the server")
		}
	}
}
