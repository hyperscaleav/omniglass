package storage_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The system skip's fingerprint reads the newest value of each key a member
// has. What that read touches must grow with the series a system has, not with
// the history behind them (#3591): the statement is planned and run, and the
// property rows it read are counted from the plan, which is exact where a
// clock would not be.
func TestTheSystemPrintReadsNewestValuesNotHistory(t *testing.T) {
	t.Parallel()
	r := newRuleBenchFull(t, 12, time.Hour, false)
	c, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(r.ctx) }()
	const depth = 100
	var cols string
	if err := c.QueryRow(r.ctx, `select string_agg(column_name, ',' order by ordinal_position)
		from information_schema.columns where table_name = 'property' and column_name not in ('id', 'ts', 'value')`).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(r.ctx, `insert into property (`+cols+`, ts, value)
		select `+cols+`, p.ts - (g || ' minutes')::interval, to_jsonb('old-' || g)
		from property p, generate_series(1, $1::int) g where p.component_id is not null`, depth); err != nil {
		t.Fatal(err)
	}
	var series int
	if err := c.QueryRow(r.ctx, `select count(*) from (select distinct component_id, property_type_id, instance from property where component_id is not null) s`).Scan(&series); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(r.ctx, `analyze property`); err != nil {
		t.Fatal(err)
	}
	var systems []string
	rows, err := c.Query(r.ctx, `select id::text from system`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		systems = append(systems, id)
	}
	rows.Close()
	var plan []byte
	// A date past any due time, so no system is held back as due.
	if err := c.QueryRow(r.ctx, `explain (analyze, format json) `+storage.SystemPrintSQL, systems, time.Now().Add(-24*time.Hour)).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	var out []struct{ Plan planNode }
	if err := json.Unmarshal(plan, &out); err != nil {
		t.Fatal(err)
	}
	read := out[0].Plan.propertyRowsRead()
	if read == 0 {
		t.Fatalf("the plan read no property rows: the statement did not reach the series\n%s", plan)
	}
	t.Logf("the print read %d property rows over %d series of %d rows each", read, series, depth+1)
	// Every series holds depth+1 rows. Reading the newest of each takes a few
	// rows a series; sorting the history takes all of them.
	if limit := 10 * series; read > limit {
		t.Fatalf("the print read %d property rows over %d series of %d rows each, want at most %d: it reads history, not newest values", read, series, depth+1, limit)
	}
}

// planNode is one node of an EXPLAIN (ANALYZE, FORMAT JSON) plan.
type planNode struct {
	Relation string     `json:"Relation Name"`
	Rows     float64    `json:"Actual Rows"`
	Loops    float64    `json:"Actual Loops"`
	Plans    []planNode `json:"Plans"`
}

// propertyRowsRead is the rows the property scans of the plan returned, over
// all their loops.
func (n planNode) propertyRowsRead() int {
	total := 0
	if n.Relation == "property" {
		total += int(n.Rows * n.Loops)
	}
	for _, c := range n.Plans {
		total += c.propertyRowsRead()
	}
	return total
}

// A system whose member's value moved is evaluated, not passed over, even
// though the member's older history is long: the fingerprint reads the newest
// value, so a new one changes it.
func TestASystemWhoseMemberValueMovedIsNotSkipped(t *testing.T) {
	t.Parallel()
	r := newSysTickRig(t, 4, time.Hour)
	r.land(t, "absent")
	r.tick(t)
	r.land(t, "absent")
	evaluatedBefore, skippedBefore := r.acct.counts()
	r.tick(t)
	if _, skipped := r.acct.counts(); skipped-skippedBefore != 4 {
		t.Fatalf("a repeated reading skipped %d systems, want 4 (the skip must still work)", skipped-skippedBefore)
	}
	r.land(t, "present")
	evaluatedBefore, skippedBefore = r.acct.counts()
	r.tick(t)
	evaluated, skipped := r.acct.counts()
	if skipped != skippedBefore {
		t.Fatalf("%d systems whose members' value moved were skipped, want none", skipped-skippedBefore)
	}
	if evaluated == evaluatedBefore {
		t.Fatalf("no system was evaluated after the members' value moved")
	}
}
