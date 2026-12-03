package storage_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// TestLandBatchStampsEachCompleteRead pins the poll stamp (#3091): a group
// the outpost marked a complete read stamps its task's last read in the
// batch's transaction, in one statement however many groups; a faulted run's
// group, a refused group, and a task deleted under the batch stamp nothing;
// and a second run inside the coalescing window writes nothing, while one
// after it advances the stamp.
func TestLandBatchStampsEachCompleteRead(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := context.Background()
	task := func(id, component string) {
		t.Helper()
		var ep string
		if err := f.conn.QueryRow(ctx, `insert into endpoint (name, transport, component, params)
			values ($1, 'tcp', $2::uuid, '{}'::jsonb) returning id`, "ep-"+id, component).Scan(&ep); err != nil {
			t.Fatalf("endpoint of %s: %v", id, err)
		}
		if _, err := f.conn.Exec(ctx, `insert into task (id, mode, endpoint_id, spec) values ($1, 'poll', $2::uuid, '{"function":"status"}'::jsonb)`, id, ep); err != nil {
			t.Fatalf("task %s: %v", id, err)
		}
	}
	task("task-whole", f.disp1)
	task("task-faulted", f.disp1)
	task("task-refused", f.disp2)
	readAt := func(id string) (time.Time, bool) {
		t.Helper()
		var at time.Time
		err := f.conn.QueryRow(ctx, `select read_at from poll_read where task_id = $1`, id).Scan(&at)
		return at, err == nil
	}
	counter := querycount.New()
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)

	ts := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	whole := taskGroup("task-whole", f.disp1, f.outpost, "on", ts)
	whole.ReadComplete = true
	faulted := taskGroup("task-faulted", f.disp1, f.outpost, "on", ts)
	refused := taskGroup("task-refused", f.disp2, f.outpost, "on", ts)
	refused.Metrics[0].OwnerID = f.disp1 // not task-refused's component: refused
	refused.ReadComplete = true
	gone := taskGroup("task-gone", f.disp1, f.outpost, "on", ts) // no task row
	gone.ReadComplete = true
	batch := storage.IngestBatch{BatchID: "tick-read-1", Writer: storage.OutpostWriter("", ""),
		Groups: []storage.IngestGroup{whole, faulted, refused, gone}}

	counter.Reset()
	res, err := gw.LandBatch(ctx, batch)
	if err != nil || !res.Landed || len(res.Refused) != 1 {
		t.Fatalf("land = %+v, %v; want landed with task-refused refused", res, err)
	}
	stamps, commitAt, stampAt := 0, -1, -1
	for i, s := range counter.Statements() {
		s = strings.Join(strings.Fields(s), " ")
		switch {
		case strings.Contains(s, "poll_read"):
			stamps++
			stampAt = i
		case s == "commit":
			commitAt = i
		}
	}
	if stamps != 1 || stampAt > commitAt {
		t.Errorf("%d poll stamp statements (the last at %d, commit at %d), want one inside the batch's transaction", stamps, stampAt, commitAt)
	}
	first, ok := readAt("task-whole")
	if !ok {
		t.Fatal("the complete read is not stamped")
	}
	for _, id := range []string{"task-faulted", "task-refused", "task-gone"} {
		if _, ok := readAt(id); ok {
			t.Errorf("%s is stamped, want no stamp", id)
		}
	}

	// A second run inside the coalescing window writes no row.
	again := taskGroup("task-whole", f.disp1, f.outpost, "on", ts.Add(time.Second))
	again.ReadComplete = true
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "tick-read-2", Writer: storage.OutpostWriter("", ""), Groups: []storage.IngestGroup{again}}); err != nil {
		t.Fatal(err)
	}
	if at, _ := readAt("task-whole"); !at.Equal(first) {
		t.Errorf("a run inside the window moved the stamp from %v to %v", first, at)
	}

	// One after the window advances it.
	if _, err := f.conn.Exec(ctx, `update poll_read set read_at = read_at - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	aged, _ := readAt("task-whole")
	later := taskGroup("task-whole", f.disp1, f.outpost, "on", ts.Add(2*time.Second))
	later.ReadComplete = true
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "tick-read-3", Writer: storage.OutpostWriter("", ""), Groups: []storage.IngestGroup{later}}); err != nil {
		t.Fatal(err)
	}
	if at, _ := readAt("task-whole"); !at.After(aged) {
		t.Errorf("a run after the window left the stamp at %v, want it past %v", at, aged)
	}

	// The read side names the poll by its endpoint and function.
	reads, err := gw.PollReads(ctx, f.disp1)
	if err != nil {
		t.Fatal(err)
	}
	if len(reads) != 1 || reads[0].Endpoint != "ep-task-whole" || reads[0].Poll != "status" {
		t.Errorf("poll reads of disp-1 = %+v, want ep-task-whole's status alone", reads)
	}
}

// The poll_read migration round-trips (#3091): its up is idempotent on a
// migrated database, its down drops the table, and the up again restores it,
// a stamp's task foreign key cascading as before.
func TestPollReadMigrationRoundTrips(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := context.Background()
	raw, err := db.FS.ReadFile("migrations/20261203195919_poll_read.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(raw), "-- migrate:down")
	if !ok {
		t.Fatal("the migration has no -- migrate:down")
	}
	exists := func() bool {
		t.Helper()
		var reg *string
		if err := f.conn.QueryRow(ctx, `select to_regclass('public.poll_read')::text`).Scan(&reg); err != nil {
			t.Fatal(err)
		}
		return reg != nil
	}
	for _, step := range []struct {
		name, sql string
		want      bool
	}{{"up again", up, true}, {"down", down, false}, {"up", up, true}} {
		if _, err := f.conn.Exec(ctx, step.sql); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := exists(); got != step.want {
			t.Fatalf("after %s poll_read exists = %v, want %v", step.name, got, step.want)
		}
	}
	var ep string
	if err := f.conn.QueryRow(ctx, `insert into endpoint (name, transport, component, params)
		values ('ep-rt', 'tcp', $1::uuid, '{}'::jsonb) returning id`, f.disp1).Scan(&ep); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`insert into task (id, mode, endpoint_id, spec) values ('task-rt', 'poll', '` + ep + `'::uuid, '{}'::jsonb)`,
		`insert into poll_read (task_id, read_at) values ('task-rt', now())`,
		`delete from task where id = 'task-rt'`,
	} {
		if _, err := f.conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := f.conn.QueryRow(ctx, `select count(*) from poll_read`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a deleted task left %d stamps (%v), want its stamp cascaded away", n, err)
	}
}
