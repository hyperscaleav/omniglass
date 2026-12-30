// Package querycost measures what a storage path costs Postgres as the fleet
// grows. It runs the path at two sizes, ten times apart, and reports every
// statement the path ran: its calls at each size, its time, the part of that
// spent compiling (JIT), the rows it read against the rows it returned, and the
// plan of the slowest. It also reports the most locks the path held and how
// long one transaction held its rows.
//
// The author names a path, never its queries, so a query nobody thought of is
// in the report too.
//
// What fails a test is growth, never time. A statement that runs once per item
// shows as ten times the calls at ten times the size, on any machine, and a
// time does not repeat from one machine to the next. A path that has to run a
// statement per item says so, with its reason, in Path.PerItem. The reason
// covers the runs, not what each reads: a statement that runs once per item
// and reads more on every run as the list grows fails whatever the reason
// (#3729).
package querycost

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// ItemsEnv sets the larger size. Unset, it is defaultItems, small enough for
// every test run; make query-cost sets it to thousands.
const (
	ItemsEnv     = "QUERY_COST_ITEMS"
	defaultItems = 200
	// step is how many times larger the second size is.
	step = 10
)

// Path is one storage path to measure.
type Path struct {
	Name string
	// Setup fills the database for items items and returns the path to run.
	// What Setup runs is not measured.
	Setup func(t testing.TB, db *DB, items int) func() error
	// PerItem names the statements allowed to run once per item, as a part of
	// their SQL, each with the reason it has to. None may read the whole list
	// each time.
	PerItem map[string]string
	// LogEveryPlan logs the plan of every statement, not only those that took a
	// millisecond, for a path whose test reads rows read from a plan and must
	// not pass for want of one.
	LogEveryPlan bool
	// Each is how many items the path writes in one transaction, for one that
	// writes a long list in many short ones; 0 for none. Its statements may then
	// run up to twice in each transaction, and still may not read more on every run.
	Each int
	// Verify fails t when the path did not do its work, so that a path with
	// nothing to do does not pass as a cheap one. It is not measured.
	Verify func(t testing.TB, db *DB, items int)
	// LocksPerItem is the reason the locks held may grow with the items, ""
	// when they may not.
	LocksPerItem string
	// LocksUpTo is the most locks the path may ever hold, for one whose locks
	// grow with the items only up to a fixed number; 0 when it has none. A path
	// that holds more fails, whatever its size.
	LocksUpTo int
	// Items is the larger size for a path that has to be measured at one of its
	// own, 0 for the size every path is measured at.
	Items int
}

// DB is the measured database a Path's Setup fills.
type DB struct {
	DSN  string
	Conn *pgx.Conn // Setup's own connection; its statements are not measured
	lock *lockTracer
}

// Gateway opens a gateway on the measured database. The path runs on it.
func (d *DB) Gateway(t testing.TB, opts ...storage.Option) *storage.PG {
	t.Helper()
	gw, err := storage.NewPG(context.Background(), d.DSN, append(opts, storage.WithQueryTracer(d.lock))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	return gw
}

// Pool opens a plain pool on the measured database, for a path that takes one
// instead of a gateway.
func (d *DB) Pool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(d.DSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Tracer = d.lock
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Exec runs one statement of a Setup.
func (d *DB) Exec(t testing.TB, sql string, args ...any) {
	t.Helper()
	if _, err := d.Conn.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// Cost is what one statement cost over a run.
type Cost struct {
	SQL       string
	Calls     int64
	Time, JIT time.Duration
	Returned  int64
	Pages     int64  // table and index pages it read, over all its calls
	Read      int64  // rows its slowest run read from tables; -1 when no plan was logged
	Plan      string // the plan of its slowest run, "" when none took a millisecond
	id        string
}

// Run is a path measured at one size.
type Run struct {
	Items    int
	Elapsed  time.Duration
	Costs    map[string]Cost // by the SQL as Postgres records it
	MaxLocks int
	Held     time.Duration
}

// Report is a path measured at both sizes.
type Report struct {
	Path         Path
	Small, Large Run
}

// Check measures p, logs its report, and fails t for each statement whose
// calls, and for the locks, that grow with the items without a reason.
func Check(t *testing.T, p Path) Report {
	t.Helper()
	items := defaultItems
	if v := os.Getenv(ItemsEnv); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < step {
			t.Fatalf("%s = %q: want a number, %d or more", ItemsEnv, v, step)
		}
		items = n
	}
	if p.Items > 0 {
		items = p.Items
	}
	r := Report{Path: p, Small: measure(t, p, items/step), Large: measure(t, p, items)}
	t.Logf("\n%s", r.Markdown())
	for _, g := range r.Growing() {
		t.Error(g)
	}
	return r
}

func measure(t *testing.T, p Path, items int) Run {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewMeasuredDSN(t)
	connect := func() *pgx.Conn {
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(ctx) })
		return c
	}
	db := &DB{DSN: dsn, Conn: connect(), lock: newLockTracer(connect())}
	db.Exec(t, `create extension if not exists pg_stat_statements`)
	if p.LogEveryPlan {
		db.Exec(t, `do $$ begin execute format('alter database %I set auto_explain.log_min_duration = 0', current_database()); end $$`)
	}
	run := p.Setup(t, db, items)
	db.Exec(t, `analyze`)
	db.Exec(t, `set auto_explain.log_min_duration = -1`) // reading the log must not add to it
	logged := len(logUpTo(t, db.Conn, 0, "setup done"))  // what Setup logged, which the report skips
	db.Exec(t, `select pg_stat_statements_reset()`)
	db.lock.reset()

	out := Run{Items: items, Costs: map[string]Cost{}}
	at := time.Now()
	err := run()
	out.Elapsed = time.Since(at)
	if err != nil {
		t.Fatalf("%s with %d items: %v", p.Name, items, err)
	}
	var spent time.Duration
	if out.MaxLocks, out.Held, spent, err = db.lock.totals(); err != nil {
		t.Fatalf("count the locks: %v", err)
	}
	out.Elapsed -= min(spent, out.Elapsed)

	rows, err := db.Conn.Query(ctx, `select queryid::text, query, calls, total_exec_time, rows,
			jit_generation_time + jit_inlining_time + jit_optimization_time + jit_emission_time,
			shared_blks_hit + shared_blks_read
		from pg_stat_statements where dbid = (select oid from pg_database where datname = current_database())
		  and query not like '%`+ours+`%' and query not like '%pg_stat_statements%'`)
	if err != nil {
		t.Fatal(err)
	}
	costs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Cost, error) {
		c := Cost{Read: -1}
		var ms, jit float64
		err := r.Scan(&c.id, &c.SQL, &c.Calls, &ms, &c.Returned, &jit, &c.Pages)
		c.Time, c.JIT = millis(ms), millis(jit)
		return c, err
	})
	if err != nil {
		t.Fatal(err)
	}
	plans := slowestPlans(logUpTo(t, db.Conn, logged, "path done"))
	for _, c := range costs {
		if pl, ok := plans[c.id]; ok {
			c.Plan, c.Read = pl, RowsRead(pl)
		}
		// Two ids can share one text (a temp table's, a search path's).
		if had, ok := out.Costs[c.SQL]; ok {
			c.Calls, c.Time, c.JIT = c.Calls+had.Calls, c.Time+had.Time, c.JIT+had.JIT
			c.Returned, c.Pages = c.Returned+had.Returned, c.Pages+had.Pages
		}
		out.Costs[c.SQL] = c
	}
	if p.Verify != nil {
		p.Verify(t, db, items)
	}
	return out
}

func millis(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

// grows reports whether a count follows the items: at ten times the items it
// more than doubled, by more than a handful.
func grows(small, large int64) bool { return large > 2*small && large-small >= step }

// perCall is the pages one call read, on average.
func (c Cost) perCall() int64 { return c.Pages / max(c.Calls, 1) }

// readsMore reports whether a statement that runs once per item also reads
// more on every run as the items grow, which is every item for every item.
func readsMore(small, large Cost) bool {
	return grows(small.Calls, large.Calls) && grows(small.perCall(), large.perCall())
}

// transactionSQL is what opens and closes a transaction. A path with one
// transaction per item is named by the statements inside it.
var transactionSQL = regexp.MustCompile(`(?i)^\s*(begin|commit|rollback|savepoint|release|set local)\b`)

// Growing names each cost that grows with the items and has no reason to.
func (r Report) Growing() []string {
	var out []string
	for _, c := range r.sorted() {
		small := r.Small.Costs[c.SQL]
		if !grows(small.Calls, c.Calls) || transactionSQL.MatchString(c.SQL) {
			continue
		}
		if r.reason(c) == "" {
			out = append(out, fmt.Sprintf("%s: a statement runs once per item: %d calls for %d items, %d for %d: %s",
				r.Path.Name, small.Calls, r.Small.Items, c.Calls, r.Large.Items, oneLine(c.SQL, 300)))
		}
		if readsMore(small, c) {
			out = append(out, fmt.Sprintf("%s: a statement runs once per item and reads more on every run: %d pages a call for %d items, %d for %d, and no reason covers that: %s",
				r.Path.Name, small.perCall(), r.Small.Items, c.perCall(), r.Large.Items, oneLine(c.SQL, 300)))
		}
	}
	if most := r.Path.LocksUpTo; most > 0 {
		if r.Large.MaxLocks > most {
			out = append(out, fmt.Sprintf("%s: %d locks held for %d items, more than the %d it may ever hold",
				r.Path.Name, r.Large.MaxLocks, r.Large.Items, most))
		}
	} else if r.Path.LocksPerItem == "" && grows(int64(r.Small.MaxLocks), int64(r.Large.MaxLocks)) {
		out = append(out, fmt.Sprintf("%s: the locks held grow with the items: %d for %d items, %d for %d",
			r.Path.Name, r.Small.MaxLocks, r.Small.Items, r.Large.MaxLocks, r.Large.Items))
	}
	return out
}

// reason is why a statement whose calls grow with the items may, "" for none.
func (r Report) reason(c Cost) string {
	flat := oneLine(c.SQL, 0)
	for part, why := range r.Path.PerItem {
		if strings.Contains(flat, oneLine(part, 0)) {
			return why
		}
	}
	if each := r.Path.Each; each > 0 && c.Calls <= int64(2*(r.Large.Items/each+1)) {
		return fmt.Sprintf("the path writes %d items in each transaction", each)
	}
	return ""
}

// sorted is the large run's statements, the most time first.
func (r Report) sorted() []Cost {
	out := make([]Cost, 0, len(r.Large.Costs))
	for _, c := range r.Large.Costs {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Cost) int {
		if c := cmp.Compare(b.Time, a.Time); c != 0 {
			return c
		}
		return strings.Compare(a.SQL, b.SQL)
	})
	return out
}

// shown is how many statements a report's table lists, besides those that grow.
const shown = 10

// Markdown is the report as a PR body shows it.
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**\n\n", r.Path.Name)
	fmt.Fprintf(&b, "| | %d items | %d items |\n|---|---|---|\n", r.Small.Items, r.Large.Items)
	fmt.Fprintf(&b, "| whole path | %s | %s |\n", ms(r.Small.Elapsed), ms(r.Large.Elapsed))
	fmt.Fprintf(&b, "| most locks held | %d | %d |\n", r.Small.MaxLocks, r.Large.MaxLocks)
	fmt.Fprintf(&b, "| longest one transaction held its rows | %s | %s |\n\n", ms(r.Small.Held), ms(r.Large.Held))
	b.WriteString("| Statement | Calls | Time | Compile time | Rows read (slowest run) | Pages per call | Rows returned | Per item |\n|---|---|---|---|---|---|---|---|\n")
	left := 0
	all := r.sorted()
	for i, c := range all {
		small := r.Small.Costs[c.SQL]
		per := ""
		if grows(small.Calls, c.Calls) {
			if per = r.reason(c); per == "" {
				per = "**yes**"
			}
			if readsMore(small, c) {
				per += " **and reads more each time**"
			}
		}
		if transactionSQL.MatchString(c.SQL) || (i >= shown && per == "") {
			left++
			continue
		}
		read := "under 1 ms"
		if c.Read >= 0 {
			read = strconv.FormatInt(c.Read, 10)
		}
		fmt.Fprintf(&b, "| `%s` | %d to %d | %s | %s | %s | %d to %d | %d | %s |\n",
			strings.ReplaceAll(strings.ReplaceAll(oneLine(c.SQL, 90), "|", `\|`), "`", "'"), small.Calls, c.Calls, ms(c.Time), ms(c.JIT), read, small.perCall(), c.perCall(), c.Returned, per)
	}
	if left > 0 {
		fmt.Fprintf(&b, "\n%d more statements, all cheaper or only opening and closing transactions.\n", left)
	}
	for _, c := range all {
		if c.Plan != "" {
			fmt.Fprintf(&b, "\n<details><summary>Plan of the costliest statement, its slowest run</summary>\n\n```\n%s\n```\n\n</details>\n", c.Plan)
			break
		}
	}
	return b.String()
}

func ms(d time.Duration) string {
	if d >= 10*time.Second {
		return fmt.Sprintf("%.1f s", d.Seconds())
	}
	return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond))
}

// oneLine is sql on one line, cut to max characters when max is not 0.
func oneLine(sql string, max int) string { return cut(strings.Join(strings.Fields(sql), " "), max) }

// cut is s, cut to max characters when max is not 0.
func cut(s string, max int) string {
	if r := []rune(s); max > 0 && len(r) > max {
		return string(r[:max]) + "..."
	}
	return s
}
