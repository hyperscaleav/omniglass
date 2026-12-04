package storage_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// A table read writes its rows only when they change (#3114, ADR-3114): a
// row's last observed time while live is its table's latest complete read,
// so a read that sees the rows the read before saw writes no table_instance
// row, and a landing batch records all its table reads in a constant number
// of statements, however many it holds.

// tupleVersions is each table_instance row of the rig's table with the
// version it is stored at (its ctid and the transactions that wrote and
// locked it): unchanged only when no statement wrote or locked the row.
func (r *tableRig) tupleVersions(t *testing.T) map[string]string {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, `select ti.instance, ti.ctid::text || ' ' || ti.xmin::text || ' ' || ti.xmax::text
		from table_instance ti join endpoint e on e.id = ti.endpoint_id where e.component = $1::uuid`, r.comp)
	if err != nil {
		t.Fatalf("table rows: %v", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var in, v string
		if err := rows.Scan(&in, &v); err != nil {
			t.Fatalf("table rows: %v", err)
		}
		out[in] = v
	}
	return out
}

func TestASteadyTableReadWritesNoRow(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400, "f3": 900}, "f1", "f2", "f3")
	before := r.tupleVersions(t)
	if len(before) != 3 {
		t.Fatalf("a read of three rows: want three table rows, got %v", before)
	}

	r.read(t, map[string]float64{"f1": 1210, "f2": 1410, "f3": 910}, "f1", "f2", "f3")
	second, _ := r.table(t)
	after := r.tupleVersions(t)
	for in, v := range before {
		if after[in] != v {
			t.Errorf("row %s rewritten by a read that saw the same rows: stored at %s, now %s", in, v, after[in])
		}
	}

	// Its last observed time still reads as that second read, on every
	// reader: the row helper, and the owner-level read's instances.
	if x := r.row(t, "f1"); x.missingSince != nil || !x.lastObserved.Equal(second) {
		t.Fatalf("f1 after a steady read: want live, last observed %v, got %+v", second, x)
	}
	m := r.fanSpeed(t)
	if len(m.Instances) != 3 {
		t.Fatalf("the owner read after a steady read: want three instances listed, got %+v", m)
	}
	for _, x := range m.Instances {
		if x.Presence != storage.PresenceLive || x.LastObservedAt == nil || !x.LastObservedAt.Equal(second) {
			t.Errorf("instance %s on the owner read: want live, last observed %v, got %s %v", x.Instance, second, x.Presence, x.LastObservedAt)
		}
	}

	// A change still writes: the row that drops out, and only it.
	r.read(t, map[string]float64{"f1": 1220, "f3": 920}, "f1", "f3")
	changed := r.tupleVersions(t)
	if changed["f2"] == before["f2"] {
		t.Error("f2 dropped out of the read but its row was not written")
	}
	for _, in := range []string{"f1", "f3"} {
		if changed[in] != before[in] {
			t.Errorf("row %s, in every read, rewritten when another row dropped out", in)
		}
	}
	if x := r.row(t, "f2"); x.missingSince == nil || !x.lastObserved.Equal(second) {
		t.Fatalf("f2 dropped out: want missing, last observed at the read before (%v), got %+v", second, x)
	}
}

// tableStatement matches a statement that records a table read: one that
// writes table_read or table_instance, or the hold lines of the alarms on a
// table's rows.
var tableStatement = regexp.MustCompile(`(?i)(insert into table_(read|instance)|update table_(read|instance)|instance_missing_since)`)

func TestABatchRecordsItsTableReadsInAConstantNumberOfStatements(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	all := scope.Set{All: true}
	type table struct{ comp, task, outpost string }
	tables := []table{{r.comp, r.task, r.outpost}}
	for i := range 3 {
		name := fmt.Sprintf("rack-t%d", i)
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		drv, node := "rack-table", "edge-t"
		if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &name, Outpost: &node,
			Inputs: map[string]string{"host": fmt.Sprintf("10.0.1.%d", i)}}, all); err != nil {
			t.Fatal(err)
		}
		tb := table{outpost: r.outpost}
		if err := r.conn.QueryRow(r.ctx, `select c.id::text, t.id from task t join endpoint e on e.id = t.endpoint_id
			join component c on c.id = e.component where c.name = $1 and t.spec->>'function' = 'fans'`, name).Scan(&tb.comp, &tb.task); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, tb)
	}

	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	seq := 0
	land := func(n int, rows ...string) int {
		t.Helper()
		seq++
		var groups []storage.IngestGroup
		for _, tb := range tables[:n] {
			w := storage.OutpostWriter(tb.comp, "http")
			w.Outpost = tb.outpost
			groups = append(groups, storage.IngestGroup{TaskID: tb.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: rows}})
		}
		counter.Reset()
		res, err := gw.LandBatch(context.Background(), storage.IngestBatch{BatchID: fmt.Sprintf("count-%d", seq), Groups: groups})
		if err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land %d table reads: %+v %v", n, res, err)
		}
		count := 0
		for _, s := range counter.Statements() {
			if tableStatement.MatchString(strings.Join(strings.Fields(s), " ")) {
				count++
			}
		}
		return count
	}

	land(4, "f1", "f2")
	one, four := land(1, "f1"), land(4, "f1")
	if one == 0 {
		t.Fatal("no table statement counted: the counter does not see the landing")
	}
	if four != one {
		t.Errorf("table statements: %d for one table read, %d for four; want the same count whatever the batch holds", one, four)
	}
	steady := land(1, "f1")
	if steady == 0 || steady > one {
		t.Errorf("a steady read: %d table statements, want at least one and at most %d", steady, one)
	}
}

// TestTheSettleGateConfirmsOnAReadThatRewritesNoRow: a settle delay is
// judged against the instance's last complete read, which for a live row is
// its table's latest read now that a steady read writes no row (#3114). A
// row first seen before the command was issued is confirmed by a later read
// that saw it unchanged.
func TestTheSettleGateConfirmsOnAReadThatRewritesNoRow(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	ctx := context.Background()
	five := 5
	if _, err := r.gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "outlet-hold",
		ParamsSchema:  []byte(`{"type": "object", "required": ["outlet", "state"], "properties": {"outlet": {"type": "integer"}, "state": {"enum": ["on", "off"]}}}`),
		InstanceParam: "outlet", ValueParam: "state", TargetPropertyType: "outlet-state", SettleWindowSeconds: 60, SettleAfterSeconds: &five}); err != nil {
		t.Fatalf("create a type with a settle delay: %v", err)
	}
	var task, outpost string
	if err := connectDSN(t, r.dsn).QueryRow(ctx, `select t.id, (select user_id::text from outpost where name = $2) from task t
		where t.endpoint_id = $1::uuid and t.spec->>'function' = 'outlets'`, r.endpoint, r.outpost).Scan(&task, &outpost); err != nil {
		t.Fatalf("the outlet walk's task: %v", err)
	}
	seq := 0
	read := func() {
		t.Helper()
		seq++
		w := storage.OutpostWriter(r.comp, "snmp")
		w.Outpost = outpost
		res, err := r.gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("outlets-%d", seq), Groups: []storage.IngestGroup{
			{TaskID: task, Writer: w, TableRead: &storage.TableReadWrite{Instances: []string{"1", "2", "3"}}}}})
		if err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land the outlet walk: %+v %v", res, err)
		}
	}

	// The outlets were first read an hour ago (the read and its rows moved
	// back together, as an hour of steady reads would leave them).
	read()
	r.exec(t, `update table_read set read_at = read_at - interval '1 hour' where endpoint_id = $1::uuid`, r.endpoint)
	r.exec(t, `update table_instance set last_observed_at = last_observed_at - interval '1 hour' where endpoint_id = $1::uuid`, r.endpoint)

	id, issued := r.issue(t, "outlet-hold", `{"outlet": 3, "state": "off"}`, 20*time.Second)
	r.observe(t, "3", "off", issued.Add(time.Second))
	if status, _ := r.status(t, "outlet-hold", "3", id); status != "issued" {
		t.Fatalf("last confirmed an hour before issue: status %s, want still issued", status)
	}

	// A steady read now, past issue plus the delay, confirms outlet 3.
	read()
	if status, reason := r.status(t, "outlet-hold", "3", id); status != "settled" {
		t.Fatalf("a steady read after the delay: status %s (%s), want settled", status, reason)
	}
}

// TestAnEmptyTableReadWaitsOnALandingOfTheSameTable: two landings of one
// table serialize on its component's instance-cap lock, an empty read's
// included, so the one that waits judges the table's rows after the other
// commits (recordTableReads judges them all in one statement, #3114).
func TestAnEmptyTableReadWaitsOnALandingOfTheSameTable(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.read(t, map[string]float64{"f1": 1200}, "f1")

	holder, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(r.ctx) }()
	if _, err := holder.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended('instance-cap/' || $1, 0))`, r.comp); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		w := storage.OutpostWriter(r.comp, "http")
		w.Outpost = r.outpost
		_, err := r.gw.LandBatch(context.Background(), storage.IngestBatch{BatchID: "empty-while-held",
			Groups: []storage.IngestGroup{{TaskID: r.task, Writer: w, TableRead: &storage.TableReadWrite{}}}})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("an empty read landed while another landing held its table's lock (err %v), want it to wait", err)
	case <-time.After(time.Second):
	}
	if err := holder.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the empty read after the lock was released: %v", err)
	}
	if x := r.row(t, "f1"); x.missingSince == nil {
		t.Fatalf("an empty read: want f1 missing, got %+v", x)
	}
}
