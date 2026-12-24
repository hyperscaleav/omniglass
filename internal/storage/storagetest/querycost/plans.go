package querycost

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// logUpTo logs mark and returns a measured Postgres's log from the byte given
// through it. Postgres writes the file a moment after a statement ends, in the
// order things were logged, so once the mark is in the file all before it is.
func logUpTo(t testing.TB, conn *pgx.Conn, from int, mark string) string {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	mark = "querycost: " + mark
	if _, err := conn.Exec(ctx, `do $$ begin raise log '`+mark+`'; end $$`); err != nil {
		t.Fatal(err)
	}
	var log []byte
	for !bytes.Contains(log, []byte(mark)) {
		var more []byte
		if err := conn.QueryRow(ctx, `select pg_read_binary_file($1, $2, $3)`,
			storagetest.PlanLogFile, from+len(log), 16<<20).Scan(&more); err != nil {
			t.Fatalf("read the log of the measured postgres: %v", err)
		}
		log = append(log, more...)
		if len(more) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	return string(log)
}

var (
	planStart = regexp.MustCompile(`^` + storagetest.PlanLogPrefix + `LOG:\s+duration: ([0-9.]+) ms\s+plan:`)
	planID    = regexp.MustCompile(`^\s*Query Identifier: (-?\d+)$`)
	planList  = regexp.MustCompile(`^\s*Output: `) // the columns a node passes on, which say nothing of cost
)

// slowestPlans reads a measured Postgres's log and returns, for each query id,
// the plan of its slowest run. An entry's plan is the lines after its first,
// up to the next entry. Its id is the one the plan gives: Postgres can log a
// plan when the next statement has begun, and the line's own id is then that
// statement's.
func slowestPlans(log string) map[string]string {
	plans, slowest := map[string]string{}, map[string]float64{}
	var id string
	var took float64
	var plan []string
	reading := false // in a plan's entry; its statement's own text comes first
	flush := func() {
		if id != "" && took >= slowest[id] {
			plans[id], slowest[id] = strings.Join(plan, "\n"), took
		}
		id, plan = "", nil
	}
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, storagetest.PlanLogPrefix) {
			flush()
			m := planStart.FindStringSubmatch(line)
			if reading = m != nil; reading {
				took, _ = strconv.ParseFloat(m[1], 64)
			}
			continue
		}
		if !reading || planList.MatchString(line) {
			continue
		}
		if m := planID.FindStringSubmatch(line); m != nil {
			id = m[1]
		} else if line = cut(strings.TrimPrefix(line, "\t"), 200); line != "" && (plan != nil || strings.Contains(line, "(cost=")) {
			plan = append(plan, line) // cut, for a condition that holds a list of every id
		}
	}
	flush()
	return plans
}

var (
	tableScan = regexp.MustCompile(`(?:Seq Scan|Index Scan|Index Only Scan|Bitmap Heap Scan|Tid Scan).*? on (?:\w+\.)?(\w+).*\(actual .*?rows=([0-9.]+) loops=(\d+)\)`)
	planNode  = regexp.MustCompile(`\(actual .*?\)|\(never executed\)`)
	removed   = regexp.MustCompile(`Rows Removed by (?:Filter|Index Recheck): (\d+)`)
)

// RowsRead is how many table rows a plan's scans read: the rows each returned
// and the rows its filter threw away, over all its loops. Scans of the tables
// named in except are left out: a small table of a fixed size is read whole or by
// its index as its pages happen to fall, and says nothing of what grows.
func RowsRead(plan string, except ...string) int64 {
	total, loops := 0.0, 0.0
	for _, line := range strings.Split(plan, "\n") {
		if m := tableScan.FindStringSubmatch(line); m != nil {
			rows, _ := strconv.ParseFloat(m[2], 64)
			loops, _ = strconv.ParseFloat(m[3], 64)
			if slices.Contains(except, m[1]) {
				loops = 0
			}
			total += rows * loops
			continue
		}
		if planNode.MatchString(line) {
			loops = 0 // a join or a sort: what it removes was already counted
			continue
		}
		if m := removed.FindStringSubmatch(line); m != nil && loops > 0 {
			n, _ := strconv.ParseFloat(m[1], 64)
			total += n * loops
		}
	}
	return int64(total + 0.5)
}
