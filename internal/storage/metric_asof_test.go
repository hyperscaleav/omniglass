package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// TestMetricAsOfReadsTheDaysBeforeTheInstantNewestFirst: a series' newest
// sample before an instant is an index probe of each day before it, newest
// day first: an ordered Append, never a Merge Append or a Sort across every
// day, and the first day probed is the instant's own.
func TestMetricAsOfReadsTheDaysBeforeTheInstantNewestFirst(t *testing.T) {
	t.Parallel()
	f := newPruneFixture(t)
	mustExec(t, f.conn, "set enable_seqscan = off")
	at := time.Now().UTC()
	rows, err := f.conn.Query(f.ctx, "explain (costs off) "+storage.ExportMetricAsOfRawSQL(), int64(1), at)
	if err != nil {
		t.Fatal(err)
	}
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	rows.Close()
	text := strings.Join(plan, "\n")
	if strings.Contains(text, "Merge Append") || strings.Contains(text, "Sort") || !strings.Contains(text, "Append") {
		t.Fatalf("the as-of read is not an ordered Append:\n%s", text)
	}
	// Days after the instant are pruned from the plan; the first probed is
	// the instant's own.
	newest := "metric_p" + at.Format("20060102")
	if strings.Contains(text, "metric_p"+at.AddDate(0, 0, 1).Format("20060102")) {
		t.Fatalf("a day after the instant is probed:\n%s", text)
	}
	for _, line := range plan {
		if strings.Contains(line, "Index Scan") {
			if !strings.Contains(line, newest) {
				t.Fatalf("the first day probed is not the newest before the instant (%s):\n%s", newest, text)
			}
			break
		}
	}
}

// TestMetricAsOfEqualsTheSeriesReadsNewestBefore: over a series folded into
// hour, day and week blocks, the as-of read answers the sample the series
// read (blocks and raw rows alike) would put newest before each instant,
// and none before the first sample.
func TestMetricAsOfEqualsTheSeriesReadsNewestBefore(t *testing.T) {
	t.Parallel()
	r := newBlockRig(t)
	a := r.series("", "observed")
	for d, n := range map[int]int{0: 4080, 1: 170, 4: 169, 6: 1} {
		r.spaced(a, r.day(d), n)
	}
	r.fold(storage.BlockFold{MaxDays: blockLaneDays})
	if len(r.blocksOf(a)) == 0 {
		t.Fatal("nothing folded: the test would read raw rows only")
	}
	type pt struct {
		ts time.Time
		v  float64
	}
	read := func(sql string, at time.Time) *pt {
		var p pt
		err := r.conn.QueryRow(r.ctx, sql, a, at).Scan(&p.ts, &p.v)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			t.Fatalf("read at %v: %v", at, err)
		}
		return &p
	}
	asOf := "select ts, value from (" + storage.ExportMetricAsOfSQL("30") + ") x"
	before := storage.ExportMetricReadBeforeSQL("30")
	for _, at := range []time.Time{
		r.day(0), r.day(0).Add(time.Millisecond), r.day(0).Add(5*time.Hour + 30*time.Minute), r.day(1), r.day(1).Add(12 * time.Hour),
		r.day(2).Add(3 * time.Hour), r.day(4).Add(time.Second), r.day(5), r.day(6).Add(time.Hour), r.day(7), r.day(9),
	} {
		got, want := read(asOf, at), read(before, at)
		switch {
		case (got == nil) != (want == nil):
			t.Errorf("before %v: as-of %+v, series read %+v", at, got, want)
		case got != nil && (!got.ts.Equal(want.ts) || got.v != want.v):
			t.Errorf("before %v: as-of %+v, series read %+v", at, *got, *want)
		}
	}
}
