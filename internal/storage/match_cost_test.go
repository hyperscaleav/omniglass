package storage_test

import (
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

// What one matching pass costs over 3,000 records of one service (#3761):
// most match one component each, some match a few, and some match many more
// than the pass counts. It times the first pass, which makes the links, then
// passes that look at every record again and find the same. Run it by hand
// with OG_MATCH_COST=1 to compare two builds; it checks no time limit.
func TestMatchPassCost(t *testing.T) {
	// Serial: it times the pass, so no other test should run beside it.
	if os.Getenv("OG_MATCH_COST") == "" {
		t.Skip("set OG_MATCH_COST=1 to time the matching pass")
	}
	r := newMatchRig(t)
	r.location("north", "")
	r.at("cloud", "platform", "north")
	const one, groups, perGroup, groupSize, many, manySize = 2600, 10, 10, 5, 300, 30
	r.fleet("u-", one, "north", "SN-u%")
	for g := 1; g <= groups; g++ {
		r.fleet(fmt.Sprintf("g%d-", g), groupSize, "north", fmt.Sprintf("SN-g%d", g))
	}
	r.fleet("m-", manySize, "north", "SN-MANY")
	r.matchAndApprove()

	var values []string
	serials := map[string]string{}
	for _, v := range numbered("u", 1, one) {
		values, serials[v] = append(values, v), "SN-"+v
	}
	for g := 1; g <= groups; g++ {
		for _, v := range numbered(fmt.Sprintf("g%d-", g), 1, perGroup) {
			values, serials[v] = append(values, v), fmt.Sprintf("SN-g%d", g)
		}
	}
	for _, v := range numbered("m", 1, many) {
		values, serials[v] = append(values, v), "SN-MANY"
	}
	for c := range slices.Chunk(values, 500) {
		r.must(r.hearsMany("cloud", c, func(v string) string { return serials[v] }))
	}

	start := time.Now()
	res := r.matchAndApprove()
	t.Logf("first pass over %d records: %v (%+v)", len(values), time.Since(start).Round(time.Millisecond), res)
	if n := r.count(`select count(*) from manages_relationship where upstream_component_id = $1 and ended_at is null`, r.ids["cloud"]); n != one {
		t.Fatalf("%d links, want %d", n, one)
	}

	var runs []time.Duration
	for range 7 {
		_, err := r.conn.Exec(r.ctx, `insert into match_due (service_id, key_id, value) select service_id, key_id, value from service_record where service_id = $1`, r.ids["cloud"])
		r.must(err)
		start := time.Now()
		r.matchAndApprove()
		runs = append(runs, time.Since(start))
	}
	slices.Sort(runs)
	t.Logf("passes that find the same, sorted: %v; median %v", runs, runs[len(runs)/2].Round(time.Millisecond))
}
