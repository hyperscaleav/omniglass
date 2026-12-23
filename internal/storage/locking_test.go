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
	"github.com/hyperscaleav/omniglass/internal/scope"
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
	{2, "slot positions", regexp.MustCompile(advisory), regexp.MustCompile(`^slot_fill/`)},
	{3, "the label, member and placement locks", regexp.MustCompile(advisory), regexp.MustCompile(`^(label/recompute|membership/)`)},
	{4, "the rules' keys", regexp.MustCompile(advisory), regexp.MustCompile(`^event-rule/keys$`)},
	{5, "a component's or a product's row", regexp.MustCompile(`(?s)from (component|product)\s+where.*for (update|no key update|share|key share)\s*$`), nil},
	{6, "a record", regexp.MustCompile(advisory), regexp.MustCompile(`^(record/|relationship:)`)},
	{6, "a record", regexp.MustCompile(`(?s)from (unmatched_record|service_record).*for update`), nil},
	{7, "a relationship's row", regexp.MustCompile(`(?s)from (manages|schedules)_relationship.*for (update|no key update)( of r)?\s*$`), nil},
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
	r := newRecordRig(t)
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	rel := r.ruledRecord(t)
	// proj-2 is a second projector, of proj-1's product.
	r.exec(t, `insert into component (name, product_id) select 'proj-2', product_id from component where id = $1::uuid`, r.projector)
	edge, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-x"}, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := r.gw.CreateRelationship(r.ctx, "", manage("edge-x", "zr-7", r.projectorN), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	r.keepPropertyFor(t, *edge.PlatformComponentID, kept.ID, "zr-7", "power-state", "on")
	r.exec(t, `insert into product_property (product_id, property_type_id)
		select c.product_id, pt.id from component c, property_type pt where c.name = any($1) and c.product_id is not null and pt.name = 'power-state'
		on conflict do nothing`, []string{r.projectorN, "proj-2"})
	hour := 3 * time.Hour
	writers := []struct {
		name  string
		steps []int
		write func() error
	}{
		{"landing", []int{5, 9, 10, 11}, func() error {
			_, err := gw.LandBatch(r.ctx, r.keptBatch(t, rel, "off"))
			return err
		}},
		{"rule edit", []int{4, 8}, func() error {
			_, err := gw.UpdateEventRule(r.ctx, "", "left-on", storage.EventRulePatch{FireSustain: &hour}, r.all)
			return err
		}},
		{"rule create, bound to a component", []int{4, 5}, func() error {
			_, err := gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "own-lamp", SampleKey: "power-state", Fire: exprCriteria(`value == "on"`),
				Severity: "warning", FireEventType: "rule-fired", Bind: &storage.EventRuleBindingSpec{Component: r.projectorN}, BindRead: r.all, BindAction: r.all}, r.all)
			return err
		}},
		{"rule bind", []int{5, 8}, func() error {
			_, err := gw.CreateEventRuleBinding(r.ctx, "", "own-lamp", storage.EventRuleBindingSpec{Component: "proj-2"}, r.all, r.all)
			return err
		}},
		{"outpost delete", []int{3, 4, 5, 7, 8, 9, 12}, func() error {
			return gw.DeleteOutpost(r.ctx, "", "edge-x", r.all, r.all, allSecrets)
		}},
		{"link end", []int{4, 5, 7, 8, 9, 12}, func() error { return gw.EndRelationship(r.ctx, "", rel, allRelScopes()) }},
		{"link purge", []int{5, 7}, func() error { return gw.PurgeRelationship(r.ctx, "", rel, allRelScopes()) }},
		{"link create", []int{5, 6, 9, 11}, func() error {
			made, err := gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "zr-1", r.projectorN), allRelScopes())
			if err == nil {
				rel = made.ID
			}
			return err
		}},
		{"service delete", []int{4, 5, 7, 8, 9, 12}, func() error { return gw.DeleteComponent(r.ctx, "", "meetings-cloud", r.all, r.all) }},
		{"delete of a component that fills a slot", []int{2, 3, 4, 5}, func() error {
			return gw.DeleteComponent(r.ctx, "", "proj-1", r.all, r.all)
		}},
	}
	for _, w := range writers {
		counter.Reset()
		if err := w.write(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		txs, wrong := lockOrder(counter.Calls())
		for _, x := range wrong {
			t.Errorf("%s takes %s", w.name, x)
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
}

// The matching pass and an approval take theirs in order too, but for the one
// crossing Locking names: an approved move ends the old link, through its
// series locks, before it makes the new one and marks its component.
func TestTheMatchingPassAndAnApprovalTakeTheirLocksInOrder(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	plain := r.gw
	r.gw = gw
	counter.Reset()
	r.match()
	txs, wrong := lockOrder(counter.Calls())
	t.Logf("matching pass: %v", txs)
	if len(wrong) > 0 {
		t.Errorf("the matching pass takes %v", wrong)
	}
	if !slices.ContainsFunc(txs, func(tx []int) bool { return slices.Contains(tx, 5) && slices.Contains(tx, 6) }) {
		t.Errorf("the matching pass took steps %v, want the service's row and its records'", txs)
	}
	r.says("codec-1", "serial-number", "SN9")
	r.says("codec-2", "serial-number", "SN1")
	r.match()
	move := r.only("the serial number moved")
	counter.Reset()
	if res := r.approve(move.ID, ""); res.Err != nil {
		t.Fatal(res.Err)
	}
	r.gw = plain
	txs, wrong = lockOrder(counter.Calls())
	t.Logf("approval: %v", txs)
	for _, x := range wrong {
		if !strings.HasPrefix(x, "calc marks") && !strings.HasPrefix(x, "due marks") {
			t.Errorf("an approval takes %s", x)
		}
	}
	if len(txs) == 0 || !slices.Equal(txs[0][:min(len(txs[0]), 4)], []int{4, 5, 6, 7}) {
		t.Errorf("an approval took steps %v, want the rules' keys, the service, its record and its link first", txs)
	}
}

// ruledRecord gives the rig what a link's locks turn on: left-on, an event rule
// with an hour's sustain, and twice, a calc rule, both on proj-1 and both
// reading a key zr-1 reports, with the streak zr-1's value started there. It
// returns zr-1's relationship.
func (r *recordRig) ruledRecord(t *testing.T) string {
	t.Helper()
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "left-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), FireSustain: time.Hour, Severity: "warning", FireEventType: "rule-fired"}, r.all))
	bindComponents(t, r.gw, "left-on", r.projectorN)
	must(r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "lamp-lit", DataType: "float"}))
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "lit", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "p", Key: "power-state"}}, Reduce: rules.CalcReduce{Expr: `any(p, # == "on") ? 1 : 0`}, OutputKey: "lamp-lit"}, r.all)
	must(rule, err)
	must(r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: r.projectorN}, storage.CalcRuleOverrides{}))
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	r.tick(t)
	if n := r.rows(t, `select 1 from component_event_rule_state where component_id = $1::uuid`, r.projector); len(n) == 0 {
		t.Fatal("proj-1 holds no streak from zr-1's value, so an end has nothing to settle")
	}
	return r.rel
}

// keptBatch is a landing of one power state the service reports about zr-1.
func (r *recordRig) keptBatch(t *testing.T, rel, value string) storage.IngestBatch {
	t.Helper()
	return storage.IngestBatch{Writer: storage.PushWriter(), Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "power-state", Instance: r.rec(t, "zr-1"), Value: value, Source: "feed", TS: time.Now().UTC(), Record: &storage.KeptRecord{Relationship: rel}}}}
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

// A rule edit holds the rules' keys, then evaluates the rule on every
// component it is bound to, writing rows that name each. A delete of one of
// those components waits for the keys before it holds the component's row,
// whether it has links to end or not.
func TestARuleEditAndAServiceDeleteNeverWaitOnEachOther(t *testing.T) {
	t.Parallel()
	for _, linked := range []bool{true, false} {
		t.Run(fmt.Sprintf("linked=%v", linked), func(t *testing.T) {
			t.Parallel()
			r := newRecordRig(t)
			r.ruledRecord(t)
			// The rule holds on the service's own value too, so the edit
			// starts a streak there.
			bindComponents(t, r.gw, "left-on", "meetings-cloud")
			if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
				Key: "power-state", Value: "on", Source: "own", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
			if !linked {
				if err := r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
					t.Fatal(err)
				}
			}
			gw := patientGateway(t, r.ctx, r.dsn)
			sustain := 2 * time.Hour
			bothFinish(t, r.ctx, r.dsn, `select 1 from component_event_rule where name = 'left-on' for share`, nil,
				func(ctx context.Context) error {
					_, err := gw.UpdateEventRule(ctx, "", "left-on", storage.EventRulePatch{FireSustain: &sustain}, r.all)
					return err
				},
				func(ctx context.Context) error { return gw.DeleteComponent(ctx, "", "meetings-cloud", r.all, r.all) })
		})
	}
}

// A landing of a service's records marks the linked components' calc rules,
// then writes rows that name the service. A delete of the service marks the
// same rules as it ends the links, and holds the service's row only once
// nothing is linked.
func TestALandingAndAServiceDeleteNeverWaitOnEachOther(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	rel := r.ruledRecord(t)
	batch := r.keptBatch(t, rel, "off")
	gw := patientGateway(t, r.ctx, r.dsn)
	series := "property/component/" + r.service + "/power-state/" + r.rec(t, "zr-1") + "/feed"
	bothFinish(t, r.ctx, r.dsn, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, []any{series},
		func(ctx context.Context) error {
			_, err := gw.LandBatch(ctx, batch)
			return err
		},
		func(ctx context.Context) error { return gw.DeleteComponent(ctx, "", "meetings-cloud", r.all, r.all) })
}

// Ending a link writes rows that name the component it linked, and deleting
// that component takes the link with it.
func TestALinkEndAndItsComponentsDeleteNeverWaitOnEachOther(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	r.ruledRecord(t)
	gw := patientGateway(t, r.ctx, r.dsn)
	bothFinish(t, r.ctx, r.dsn, `select 1 from component_event_rule where name = 'left-on' for update`, nil,
		func(ctx context.Context) error { return gw.EndRelationship(ctx, "", r.rel, allRelScopes()) },
		func(ctx context.Context) error { return gw.DeleteComponent(ctx, "", r.projectorN, r.all, r.all) })
}
