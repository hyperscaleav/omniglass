package querycost

import (
	"context"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

func TestMain(m *testing.M) { os.Exit(storagetest.Main(m)) }

// probe is a path over a table of its own: one statement for each item, or one
// for them all, with a lock for each item when locks says so.
func probe(perItem, locks bool) Path {
	return Path{Name: "probe", Setup: func(t testing.TB, db *DB, items int) func() error {
		ctx := context.Background()
		db.Exec(t, `create table probe (id int primary key, done boolean not null default false)`)
		db.Exec(t, `insert into probe (id) select generate_series(1, $1::int)`, items)
		pool := db.Pool(t)
		return func() error {
			tx, err := pool.Begin(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if locks {
				if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(id) from probe`); err != nil {
					return err
				}
			}
			if !perItem {
				if _, err := tx.Exec(ctx, `update probe set done = true`); err != nil {
					return err
				}
			}
			for id := 1; perItem && id <= items; id++ {
				if _, err := tx.Exec(ctx, `update probe set done = true where id = $1`, id); err != nil {
					return err
				}
			}
			if !perItem && !locks {
				time.Sleep(30 * time.Millisecond)
			}
			return tx.Commit(ctx)
		}
	}}
}

func both(t *testing.T, p Path) Report {
	return Report{Path: p, Small: measure(t, p, 20), Large: measure(t, p, 200)}
}

func TestAStatementPerItemIsReportedAndOneForAllIsNot(t *testing.T) {
	t.Parallel()
	r := both(t, probe(true, false))
	if g := r.Growing(); len(g) != 1 || !strings.Contains(g[0], "20 calls for 20 items, 200 for 200") || !strings.Contains(g[0], "where id = $1") {
		t.Errorf("growing = %q, want the update per item alone", g)
	}
	if !strings.Contains(r.Markdown(), "| 20 to 200 |") || !strings.Contains(r.Markdown(), "**yes**") {
		t.Errorf("the table does not show the growth:\n%s", r.Markdown())
	}
	r.Path.PerItem = map[string]string{"update probe": "each has to land alone"}
	if g := r.Growing(); len(g) != 0 {
		t.Errorf("growing = %q with a reason given, want none", g)
	}
	if !strings.Contains(r.Markdown(), "each has to land alone") {
		t.Errorf("the table does not give the reason:\n%s", r.Markdown())
	}

	r = both(t, probe(false, false))
	if g := r.Growing(); len(g) != 0 {
		t.Errorf("growing = %q for one statement over them all, want none", g)
	}
	if r.Large.Held < 30*time.Millisecond {
		t.Errorf("held its rows %s, want at least the 30 ms it waited", r.Large.Held)
	}
	for _, c := range r.Large.Costs {
		if strings.Contains(c.SQL, ours) || strings.Contains(c.SQL, "create table") {
			t.Errorf("the report has a statement the path did not run: %s", c.SQL)
		}
	}
}

// Running once per item can be right. Reading the whole list on each of those
// runs never is, so the reason for the first does not excuse the second.
func TestAReadOfTheWholeListPerItemIsReportedWhateverTheReason(t *testing.T) {
	t.Parallel()
	takeEach := func(sql string) Path {
		return Path{
			Name:    "take each",
			PerItem: map[string]string{"from wide": "each has to land alone"},
			Setup: func(t testing.TB, db *DB, items int) func() error {
				// Wide rows, so that a list this short already fills many pages.
				db.Exec(t, `create table wide (id int primary key, pad char(2000) not null default '')`)
				db.Exec(t, `insert into wide (id) select generate_series(1, $1::int)`, items)
				pool := db.Pool(t)
				return func() error {
					for id := 1; id <= items; id++ {
						if _, err := pool.Exec(context.Background(), sql, id); err != nil {
							return err
						}
					}
					return nil
				}
			},
		}
	}
	r := both(t, takeEach(`select id from wide where id + 0 = $1`))
	if g := r.Growing(); len(g) != 1 || !strings.Contains(g[0], "reads more on every run") {
		t.Errorf("growing = %q, want the read of the whole list alone", g)
	}
	if !strings.Contains(r.Markdown(), "**and reads more each time**") {
		t.Errorf("the table does not show the growing read:\n%s", r.Markdown())
	}
	if g := both(t, takeEach(`select id from wide where id = $1`)).Growing(); len(g) != 0 {
		t.Errorf("growing = %q for a read by key, want none", g)
	}
}

// A path that writes its items so many at a time runs a statement in each
// transaction. One that runs more often than that is still per item.
func TestAStatementInEachTransactionOfAListIsNotPerItem(t *testing.T) {
	t.Parallel()
	report := func(small, large int64) Report {
		cost := func(n int64) map[string]Cost { return map[string]Cost{"insert": {SQL: "insert", Calls: n, Pages: n}} }
		return Report{Path: Path{Each: 100}, Small: Run{Items: 500, Costs: cost(small)}, Large: Run{Items: 5000, Costs: cost(large)}}
	}
	if g := report(10, 100).Growing(); len(g) != 0 {
		t.Errorf("growing = %q for two in each transaction, want none", g)
	}
	if g := report(500, 5000).Growing(); len(g) != 1 || !strings.Contains(g[0], "once per item") {
		t.Errorf("growing = %q for one per item, want it reported", g)
	}
}

func TestALockPerItemIsReported(t *testing.T) {
	t.Parallel()
	r := both(t, probe(false, true))
	if g := r.Growing(); len(g) != 1 || !strings.Contains(g[0], "the locks held grow") {
		t.Errorf("growing = %q, want the locks alone", g)
	}
	r.Path.LocksPerItem = "a fixed batch"
	if g := r.Growing(); len(g) != 0 {
		t.Errorf("growing = %q with a reason given, want none", g)
	}
	r.Path.LocksPerItem, r.Path.LocksUpTo = "", r.Large.MaxLocks
	if g := r.Growing(); len(g) != 0 {
		t.Errorf("growing = %q at the most it may hold, want none", g)
	}
	r.Path.LocksUpTo--
	if g := r.Growing(); len(g) != 1 || !strings.Contains(g[0], "it may ever hold") {
		t.Errorf("growing = %q over the most it may hold, want the locks alone", g)
	}
}

// The plan kept for a statement is its slowest run's, without the statement's
// own text or the lists of columns, and an entry for something else ends it.
func TestSlowestPlans(t *testing.T) {
	t.Parallel()
	entry := func(took, text, plan, id string) string {
		return storagetest.PlanLogPrefix + "LOG:  duration: " + took + " ms  plan:\n\tQuery Text: " + text + "\n\t" + plan + "\n\tQuery Identifier: " + id + "\n"
	}
	scan := func(rows string) string {
		return "Seq Scan on public.a  (cost=0..1 rows=1) (actual rows=" + rows + " loops=1)"
	}
	got := slowestPlans(entry("3.5", "select 1\n\t  from a", scan("5.00"), "42") +
		entry("9.0", "select 1", scan("9.00")+"\n\t  Output: a.x, a.y\n\t  Filter: x", "42") +
		storagetest.PlanLogPrefix + "LOG:  checkpoint starting\n\tnot a plan (cost=1)\n" +
		entry("1.0", "select 1", scan("1.00"), "42") +
		entry("2.0", "select 2", scan("2.00"), "-7"))
	want := map[string]string{"42": scan("9.00") + "\n  Filter: x", "-7": scan("2.00")}
	if !maps.Equal(got, want) {
		t.Errorf("plans = %q, want %q", got, want)
	}
}

// Each statement gets its own plan, though a path's connection goes straight
// from one to the next and Postgres may log the first as the second begins.
func TestEachStatementGetsItsOwnPlan(t *testing.T) {
	t.Parallel()
	r := both(t, Path{Name: "read two tables", Setup: func(t testing.TB, db *DB, items int) func() error {
		db.Exec(t, `create table plan_one (id int)`)
		db.Exec(t, `create table plan_two (id int)`)
		db.Exec(t, `insert into plan_one select generate_series(1, 100000)`)
		db.Exec(t, `insert into plan_two select generate_series(1, 200000)`)
		pool := db.Pool(t)
		return func() error {
			return pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
				for _, sql := range []string{`select count(*) from plan_one where id > $1`, `select count(*) from plan_two where id > $1`} {
					if _, err := tx.Exec(context.Background(), sql, 5); err != nil {
						return err
					}
				}
				return nil
			})
		}
	}})
	want := map[string]int64{"plan_one": 100000, "plan_two": 200000}
	for _, c := range r.Large.Costs {
		for table, rows := range want {
			if strings.Contains(c.SQL, table) {
				if !strings.Contains(c.Plan, table) || c.Read != rows {
					t.Errorf("%s: read %d rows, want %d, by the plan:\n%s", c.SQL, c.Read, rows, c.Plan)
				}
				delete(want, table)
			}
		}
	}
	if len(want) != 0 {
		t.Errorf("not in the report: %v", want)
	}
}

// Rows read are what the scans of tables read, filtered rows included, over
// every loop; a join's own filter reads nothing more.
func TestRowsRead(t *testing.T) {
	t.Parallel()
	plan := `Nested Loop  (cost=0..1 rows=1) (actual rows=3.00 loops=1)
  Rows Removed by Filter: 1000
  ->  Seq Scan on alarm a  (cost=0..1 rows=1) (actual rows=3.00 loops=1)
        Filter: (cleared_at IS NULL)
        Rows Removed by Filter: 97
  ->  Index Scan using component_pkey on component c  (cost=0..1 rows=1) (actual rows=0.50 loops=100)
        Rows Removed by Filter: 1
  ->  CTE Scan on up  (cost=0..1 rows=1) (actual rows=70.00 loops=1)
  ->  Index Scan using x on y  (cost=0..1 rows=1) (never executed)`
	if got := RowsRead(plan); got != 3+97+50+100 {
		t.Errorf("rows read = %d, want 250", got)
	}
	// A table left out takes what its filter removed with it, and leaves the
	// tables whose names it is part of.
	plan = strings.ReplaceAll(plan, "on alarm a", "on public.alarm a")
	if got := RowsRead(plan, "alarm", "comp"); got != 50+100 {
		t.Errorf("rows read beside alarm = %d, want 150", got)
	}
}
