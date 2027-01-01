package storage_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// The one order every write takes its locks in (Locking, locking.go). The
// first test holds each writer to the order by the statements it sends. The
// rest run two writers against each other at the point where taking two locks
// in opposite orders would leave each waiting on the other.

// lockStep is one step of Locking, and how a statement that takes a lock of
// that step reads. args is the statement's text arguments, which name an
// advisory lock.
type lockStep struct {
	step int
	name string
	sql  *regexp.Regexp // nil: any statement
	arg  *regexp.Regexp // nil: any arguments
}

const advisory = `pg_advisory_xact_lock`

var lockSteps = []lockStep{
	{1, "variable names", regexp.MustCompile(advisory), regexp.MustCompile(`^variable`)},
	{2, "slot positions", regexp.MustCompile(advisory + `(?s).*'slot_fill/'`), nil},
	{2, "slot positions", regexp.MustCompile(advisory), regexp.MustCompile(`^(slot_fill|system/staffing)/`)},
	{3, "the label, member and placement locks", regexp.MustCompile(advisory), regexp.MustCompile(`^(label/recompute|membership/|placement/)`)},
	{4, "a service's records", regexp.MustCompile(advisory), regexp.MustCompile(`^record-service/`)},
	{5, "a component's or a product's row", regexp.MustCompile(`(?s)from (component|product)\s+where.*for (update|no key update|share|key share)\s*$`), nil},
	{6, "a record", regexp.MustCompile(advisory), regexp.MustCompile(`^(record/|relationship:)`)},
	{6, "a record", regexp.MustCompile(`(?s)from (unmatched_record|service_record).*for (update|no key update)`), nil},
	{7, "a relationship's row", regexp.MustCompile(`(?s)from (manages|schedules)_relationship.*for (update|no key update)( of r)?\s*$`), nil},
	{7, "a relationship's row", regexp.MustCompile(`(?s)from manages_relationship r\s.*for key share of r`), nil},
	{7, "what owners lose with a link", regexp.MustCompile(advisory), regexp.MustCompile(`^value_lost`)},
	{8, "a system's evaluating lock", regexp.MustCompile(advisory), regexp.MustCompile(`^(standard-rules|system-event-rule):`)},
	{8, "event rule rows", regexp.MustCompile(`(?s)from component_event_rule\s+where.*for (update|share)`), nil},
	{9, "calc marks", regexp.MustCompile(`insert into component_calc_rule_pending`), nil},
	{10, "property series", regexp.MustCompile(advisory), regexp.MustCompile(`^property/`)},
	{11, "due marks", regexp.MustCompile(`(?s)from component_event_due p.*for update of p|insert into component_event_due`), nil},
	{12, "rule series", regexp.MustCompile(advisory), regexp.MustCompile(`^event_rule/`)},
	{13, "health", regexp.MustCompile(advisory), regexp.MustCompile(`^health/`)},
}

// stepOf is the step of Locking a statement takes a lock of, 0 for none.
func stepOf(c querycount.Call) lockStep {
	var args []string
	for _, a := range c.Args {
		switch v := a.(type) {
		case string:
			args = append(args, v)
		case []string:
			args = append(args, v...)
		}
	}
	for _, s := range lockSteps {
		if s.sql.MatchString(c.SQL) && (s.arg == nil || slices.ContainsFunc(args, s.arg.MatchString)) {
			return s
		}
	}
	return lockStep{}
}

// lockOrder is the steps each transaction among calls took, in order, once
// each, and what it took out of order: a step first taken after a later one.
func lockOrder(calls []querycount.Call) (txs [][]int, wrong []string) {
	var taken []int
	end := func() {
		if len(taken) > 0 {
			txs = append(txs, taken)
		}
		taken = nil
	}
	for _, c := range calls {
		word := strings.ToLower(strings.TrimSpace(c.SQL))
		if strings.HasPrefix(word, "begin") || word == "commit" || word == "rollback" {
			end()
			continue
		}
		s := stepOf(c)
		if s.step == 0 || slices.Contains(taken, s.step) {
			continue
		}
		if len(taken) > 0 && slices.Max(taken) > s.step {
			wrong = append(wrong, fmt.Sprintf("%s (step %d) after step %d: %s", s.name, s.step, slices.Max(taken), strings.Join(strings.Fields(c.SQL), " ")))
		}
		taken = append(taken, s.step)
	}
	end()
	return txs, wrong
}

// Every writer on the list in Locking takes its locks in that order. Each
// here runs alone against a service whose record is linked to a component that
// an event rule and a calc rule read, with a streak held there, so it reaches
// every lock it ever takes. steps is what it must reach: a writer that stops
// taking a lock it is listed for fails too.
func TestEveryWriterTakesItsLocksInOrder(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	r.must(err)
	t.Cleanup(gw.Close)
	r.ruled()
	r.says("codec-3", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1")
	edge, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-x"}, all, all)
	r.must(err)
	r.ids["edge-x"] = *edge.PlatformComponentID
	r.sends("edge-x", sent{"d7", "off", 1, r.hour(0)})
	_, err = r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "edge-x", DownstreamKind: "component", Downstream: "codec-1", Key: "ucc-device-id", Value: "d7"}, allRelScopes())
	r.must(err)
	hour := 3 * time.Hour
	d1 := r.relationship("manages_relationship", "cloud", "d1")
	plain := r.gw
	on := func(write func() error) func() error {
		return func() error { r.gw = gw; defer func() { r.gw = plain }(); return write() }
	}
	writers := []lockWriter{
		{"landing", []int{4, 9, 10, 11}, func() error {
			return landRecords(r.ctx, gw, r.ids["cloud"], "cloud", "lock-1", []sent{{"d1", "on", 7, r.hour(0).Add(time.Second)}, {"d-new", "on", 7, r.hour(0)}})
		}},
		{"rule edit", []int{8}, func() error {
			_, err := gw.UpdateEventRule(r.ctx, "", "off-an-hour", storage.EventRulePatch{FireSustain: &hour}, all)
			return err
		}},
		{"rule bind", []int{5, 8}, func() error {
			return storage.ExportBindRule(r.ctx, gw, "off-an-hour", storage.EventRuleBindingSpec{Component: "codec-3"})
		}},
		{"matching pass", []int{6}, on(func() error { _, err := r.gw.MatchRecords(r.ctx); return err })},
		{"record prune", []int{6}, func() error { _, err := gw.PruneRecords(r.ctx, r.hour(-9000), 100); return err }},
		{"record time to live", []int{6}, func() error { _, err := gw.PruneUnmatchedRecords(r.ctx, r.hour(-9000), 100); return err }},
		{"approval of a first match", []int{4, 6, 7}, on(func() error {
			return r.approve(r.only("codec-3 fits d2").ID, "").Err
		})},
		{"approval of a move", []int{4, 5, 6, 7}, on(func() error {
			return r.approve(r.only("d2 moves to codec-2").ID, "").Err
		})},
		{"outpost delete", []int{3, 4, 5, 7}, func() error { return gw.DeleteOutpost(r.ctx, "", "edge-x", all, all, allEdits, allSecrets) }},
		{"property set by hand", []int{8, 12}, func() error {
			_, err := gw.SetProperty(r.ctx, "", "component", "codec-1", "power-state", "", []byte(`"off"`), all, all)
			return err
		}},
		{"property cleared by hand", []int{7, 8, 12}, func() error { return gw.ClearProperty(r.ctx, "", "component", "codec-1", "power-state", "", all, all) }},
		{"link end", []int{4, 5, 6, 7, 8, 12}, func() error { return gw.EndRelationship(r.ctx, "", d1, allRelScopes()) }},
		{"link purge", []int{4, 5, 6, 7}, func() error { return gw.PurgeRelationship(r.ctx, "", d1, allRelScopes()) }},
		{"link create", []int{4, 6, 7, 9, 11}, func() error {
			_, err := gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component", Downstream: "codec-2", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
			return err
		}},
		{"service delete", []int{3, 4, 5, 7}, func() error {
			return gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all})
		}},
	}
	for _, w := range writers {
		counter.Reset()
		switch w.name {
		case "approval of a move":
			r.says("codec-3", "serial-number", "SN3")
			r.says("codec-2", "serial-number", "SN1")
			r.match()
			counter.Reset()
		case "link end":
			// A streak that has run out, for an end to act on.
			r.day(1)
		}
		w.holdToOrder(t, counter, gw)
	}
}

// lockWriter is a writer Locking lists, and the steps it must reach.
type lockWriter struct {
	name  string
	steps []int
	write func() error
}

// lockCrossings are the ones Locking names, by writer.
var lockCrossings = map[string]string{
	"landing":        "a record (step 6)",
	"slot assign":    "calc marks (step 9)",
	"a new primary":  "calc marks (step 9)",
	"leave":          "calc marks (step 9)",
	"join":           "calc marks (step 9)",
	"component move": "calc marks (step 9)",
	"system delete":  "calc marks (step 9)",

	"system given a parent": "calc marks (step 9)",
}

// holdToOrder runs a writer and holds the locks it took to Locking's order.
func (w lockWriter) holdToOrder(t *testing.T, counter *querycount.Counter, gw *storage.PG) {
	t.Helper()
	if err := w.write(); err != nil {
		t.Fatalf("%s: %v", w.name, err)
	}
	storage.ExportWaitRecordValues(gw)
	txs, wrong := lockOrder(counter.Calls())
	for _, x := range wrong {
		if c, ok := lockCrossings[w.name]; !ok || !strings.HasPrefix(x, c) {
			t.Errorf("%s takes %s", w.name, x)
		}
	}
	reached := map[int]bool{}
	for _, tx := range txs {
		for _, s := range tx {
			reached[s] = true
		}
	}
	for _, s := range w.steps {
		if !reached[s] {
			t.Errorf("%s took steps %v, want step %d among them: it is listed for it in Locking", w.name, txs, s)
		}
	}
	t.Logf("%s: %v", w.name, txs)
}

// The writers that put a service in a system's slot, or take it out (#3756),
// take their locks in the same order. The service is down, so what a rule holds on
// it in the slot is there to end.
func TestEveryWriterOfAServiceInASlotTakesItsLocksInOrder(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	r.must(err)
	t.Cleanup(gw.Close)
	_, err = r.gw.CreateStandard(r.ctx, "", storage.Standard{Name: "briefing-room", Label: "Briefing Room"})
	r.must(err)
	r.slot("standard/briefing-room", "meetings", 0, "ucc-service")
	r.room("listed", "R1")
	r.system("by-hand", "")
	r.system("bare", "")
	for _, s := range []string{"listed", "by-hand"} {
		r.slot(s, "meetings", 0, "ucc-service")
	}
	r.hears("ucc", "ucc-room-id", "R1")
	r.match()
	_, err = r.gw.RaiseAlarm(r.ctx, "", "ucc", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
	r.must(err)
	std := "briefing-room"
	var linked *storage.Relationship
	for _, w := range []lockWriter{
		{"approval of a system", []int{2, 4, 6}, func() error {
			item := r.only("R1 fits listed")
			counter.Reset()
			res, err := gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: item.ID}}, allApprovalScopes())
			if err != nil {
				return err
			}
			return res[0].Err
		}},
		{"link create to a system", []int{2, 4, 6}, func() (err error) {
			linked, err = gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "ucc", DownstreamKind: "system", Downstream: "by-hand", Key: "ucc-room-id", Value: "R2"}, allRelScopes())
			return err
		}},
		{"a service taken out", []int{2, 8, 13}, func() error {
			return gw.UnassignSlot(r.ctx, "", "by-hand", "meetings", "ucc", all, all, all, all)
		}},
		{"a service assigned", []int{2, 4, 13}, func() error {
			return gw.AssignSlot(r.ctx, "", "by-hand", "meetings", "ucc", all, all, all, all)
		}},
		{"link end from a slot", []int{4, 6, 7, 8, 13}, func() error {
			r.settles()
			counter.Reset()
			return gw.EndRelationship(r.ctx, "", linked.ID, allRelScopes())
		}},
		{"a slot that asks for a service", []int{2, 7}, func() error {
			r.manage("ucc", "R3", "bare")
			counter.Reset()
			_, err := gw.SetSystemSlot(r.ctx, "", "system", "bare", storage.SystemSlotSpec{Name: "own", AcceptedTypes: []string{"ucc-service"}})
			return err
		}},
		{"a system that takes a standard", []int{2, 7}, func() error {
			r.must(r.gw.DeleteSystemSlot(r.ctx, "", "system", "bare", "own"))
			counter.Reset()
			_, err := gw.UpdateSystem(r.ctx, "", "bare", storage.SystemPatch{StandardID: &std}, all, all)
			return err
		}},
		{"service delete", []int{3, 4, 5, 7}, func() error {
			return gw.DeleteComponent(r.ctx, "", "ucc", all, all, storage.Edits{Components: all, Systems: all})
		}},
	} {
		counter.Reset()
		w.holdToOrder(t, counter, gw)
	}
}

// What the server itself says of a component takes its locks in the same order
// as a landing: the marks of the calc rules that read the value, then the locks
// that property series share, which a landing about another component can hold
// (#3765).
func TestWhatTheServerSaysOfAComponentTakesItsLocksInOrder(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	r.subject("codec-1", "D-1")
	r.report("D-1")
	for _, key := range []string{"listed-by-service", "server-version"} {
		if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "time-" + key, DataType: "float"}); err != nil {
			t.Fatal(err)
		}
		rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "reads-" + key, OwnerKind: rules.OwnerComponent,
			Inputs: []rules.CalcInput{{Alias: "s", Key: key, Lane: rules.LaneProperty, WindowExpr: "last_1h", Fold: `time_in_state("live")`}},
			Reduce: rules.CalcReduce{Expr: "s"}, OutputKey: "time-" + key}, all)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: "codec-1"}, storage.CalcRuleOverrides{}); err != nil {
			t.Fatal(err)
		}
	}
	r.read("left-out", "other") // D-1 is missing now, for the next read to change back
	for _, w := range []lockWriter{
		{"record presence", []int{9, 10}, func() error {
			_, err := gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "back", Groups: []storage.IngestGroup{{Writer: storage.OutpostWriter(r.svc, "ep"),
				RecordRead: &storage.RecordReadWrite{Key: "ucc-room-id", Values: []string{"D-1"}}}}})
			return err
		}},
		{"server identity", []int{9, 10}, func() error {
			return gw.RecordServerIdentity(r.ctx, r.ids["codec-1"], "v1", time.Now().UTC())
		}},
	} {
		counter.Reset()
		w.holdToOrder(t, counter, gw)
	}
}

// ruled links d1 to codec-1 with what a link's locks turn on: an event rule
// that waits an hour and a calc rule, both on keys d1 reports, and the streak
// its value started.
func (r *startRig) ruled() {
	r.t.Helper()
	r.offRule("off-an-hour", time.Hour)
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "count-twice", DataType: "float"})
	r.must(err)
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "twice", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "n", Key: "participant-count"}}, Reduce: rules.CalcReduce{Expr: "avg(n) * 2"}, OutputKey: "count-twice"}, all)
	r.must(err)
	for _, c := range []string{"codec-1", "codec-2"} {
		_, err = r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: c}, storage.CalcRuleOverrides{})
		r.must(err)
	}
	r.sends("cloud", sent{"d1", "off", 1, r.hour(0)})
	r.hand("d1", "codec-1")
	r.looks()
	if n := r.count(`select count(*) from component_event_rule_state where component_id = $1`, r.ids["codec-1"]); n != 1 {
		r.t.Fatalf("codec-1 holds %d streaks from d1's value, want 1: an end would have nothing to act on", n)
	}
}

// patientGateway is a gateway whose sessions never have Postgres break a
// deadlock for them: two writers that take locks in opposite orders wait
// for good, and the test's deadline fails it, where a retry would hide them.
func patientGateway(t *testing.T, ctx context.Context, dsn string) *storage.PG {
	t.Helper()
	conn := connectDSN(t, dsn)
	var db string
	if err := conn.QueryRow(ctx, `select current_database()`).Scan(&db); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `alter database `+pgx.Identifier{db}.Sanitize()+` set deadlock_timeout = '1h'`)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	return gw
}

// waitersReach waits until n sessions of the database wait on a lock.
func waitersReach(t *testing.T, ctx context.Context, conn *pgx.Conn, n int) {
	t.Helper()
	var got int
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err := conn.QueryRow(ctx, `select count(*) from pg_stat_activity where wait_event_type = 'Lock' and datname = current_database()`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got >= n {
			return
		}
	}
	t.Fatalf("%d sessions wait on a lock, want %d", got, n)
}

// bothFinish runs first, holds it at the lock hold takes, starts second until
// it waits too, then lets go: both must finish, whatever each held.
func bothFinish(t *testing.T, ctx context.Context, dsn, hold string, args []any, first, second func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	blocker, watch := connectDSN(t, dsn), connectDSN(t, dsn)
	tx, err := blocker.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, hold, args...); err != nil {
		t.Fatal(err)
	}
	one, two := make(chan error, 1), make(chan error, 1)
	go func() { one <- first(ctx) }()
	waitersReach(t, ctx, watch, 1)
	go func() { two <- second(ctx) }()
	waitersReach(t, ctx, watch, 2)
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for name, done := range map[string]chan error{"first": one, "second": two} {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("the %s write: %v", name, err)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("the %s write never finished: the two wait on each other", name)
		}
	}
}

// A landing of a service's records writes rows that name the service. A delete of
// the service waits for it before it holds the service's row.
func TestALandingAndAServiceDeleteNeverWaitOnEachOther(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.ruled()
	gw := patientGateway(t, r.ctx, r.dsn)
	// The first report since the link writes that the service lists codec-1, in a
	// transaction of its own, under the lock held below.
	r.must(landRecords(r.ctx, gw, r.ids["cloud"], "cloud", "both-0", []sent{{"d1", "off", 2, r.hour(0).Add(time.Second)}}))
	bothFinish(t, r.ctx, r.dsn, `select pg_advisory_xact_lock(hashtextextended($1, 0))`,
		[]any{storage.PropertyLockName("component", r.ids["codec-1"])},
		func(ctx context.Context) error {
			return landRecords(ctx, gw, r.ids["cloud"], "cloud", "both-1", []sent{{"d1", "on", 2, r.hour(0).Add(2 * time.Second)}})
		},
		func(ctx context.Context) error {
			return gw.DeleteComponent(ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all})
		})
}

// Ending a link writes rows that name the component it linked, and deleting
// that component takes the link with it.
func TestALinkEndAndItsComponentsDeleteNeverWaitOnEachOther(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.ruled()
	id := r.relationship("manages_relationship", "cloud", "d1")
	r.day(1)
	gw := patientGateway(t, r.ctx, r.dsn)
	bothFinish(t, r.ctx, r.dsn, `select 1 from component_event_rule where name = 'off-an-hour' for update`, nil,
		func(ctx context.Context) error { return gw.EndRelationship(ctx, "", id, allRelScopes()) },
		func(ctx context.Context) error {
			return gw.DeleteComponent(ctx, "", "codec-1", all, all, storage.Edits{Components: all, Systems: all})
		})
}

// Once an end has committed, the rules look again at the component: the row that
// asks for it goes and marks that name the component come. Deleting the component
// takes that same row.
func TestALookAgainAndItsComponentsDeleteNeverWaitOnEachOther(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.ruled()
	id := r.relationship("manages_relationship", "cloud", "d1")
	gw := patientGateway(t, r.ctx, r.dsn)
	bothFinish(t, r.ctx, r.dsn, `lock table component_calc_rule_pending in share mode`, nil,
		func(ctx context.Context) error { return gw.EndRelationship(ctx, "", id, allRelScopes()) },
		func(ctx context.Context) error {
			return gw.DeleteComponent(ctx, "", "codec-1", all, all, storage.Edits{Components: all, Systems: all})
		})
}

// Approving a move ends the old link, which is an end like any other.
func TestAnApprovedMoveAndTheOldComponentsDeleteNeverWaitOnEachOther(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.ruled()
	r.says("codec-2", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	item := r.only("d1 moves to codec-2")
	r.day(1)
	gw := patientGateway(t, r.ctx, r.dsn)
	bothFinish(t, r.ctx, r.dsn, `select 1 from component_event_rule where name = 'off-an-hour' for update`, nil,
		func(ctx context.Context) error {
			res, err := gw.ApproveApprovals(ctx, "", []storage.ApprovalDecision{{ID: item.ID}}, allApprovalScopes())
			if err != nil {
				return err
			}
			return res[0].Err
		},
		func(ctx context.Context) error {
			return gw.DeleteComponent(ctx, "", "codec-1", all, all, storage.Edits{Components: all, Systems: all})
		})
}
