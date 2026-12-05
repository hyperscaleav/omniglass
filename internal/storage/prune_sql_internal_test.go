package storage

import (
	"strings"
	"testing"
)

// TestPruneStatementsKeepTheirShape pins two properties of every retention
// prune statement that a plan test run with sequential scans priced out cannot
// see, since it reaches the index either way (#417):
//   - the outer delete finds its rows by primary key through an array of the
//     chosen ids, not an IN subquery a small table's planner turns into a hash
//     join over a sequential scan;
//   - a log prune's candidates are ordered as their index is, so the LIMIT stops
//     inside the index rather than the planner preferring to read the table once
//     retention has made severity and time correlate.
func TestPruneStatementsKeepTheirShape(t *testing.T) {
	t.Parallel()
	var all []string
	for lane := range sampleLanes {
		for _, arc := range sampleArcs {
			all = append(all, pruneSamplesSQL(lane, arc, false), pruneSamplesSQL(lane, arc, true))
		}
	}
	for table := range logTables {
		rated, unrated := pruneLogsSQL(table, "rated"), pruneLogsSQL(table, "unrated")
		all = append(all, rated, unrated)
		if !strings.Contains(rated, "order by c.severity, c.ts limit $2") {
			t.Errorf("the %s rated prune is not ordered as (severity, ts):\n%s", table, rated)
		}
		if !strings.Contains(unrated, "order by c.ts limit $2") {
			t.Errorf("the %s unrated prune is not ordered as (ts):\n%s", table, unrated)
		}
	}
	for _, sql := range all {
		if !strings.Contains(strings.Join(strings.Fields(sql), " "), "where id = any(array(") {
			t.Errorf("a prune's outer delete does not find its rows by primary key:\n%s", sql)
		}
	}
}

// TestTheStateRollupPruneKeepsItsShape pins the time-in-state rollup prune's
// shape (#3169 review): its candidates are taken oldest first, its newer-hour
// probe is an ordered, limited scalar subquery (never an EXISTS a planner may
// flatten into a hash join), and its delete finds the chosen rows by ctid.
func TestTheStateRollupPruneKeepsItsShape(t *testing.T) {
	t.Parallel()
	sql := strings.Join(strings.Fields(pruneStateTrendsSQL), " ")
	for _, want := range []string{
		"delete from property_state_trend where ctid = any(array(",
		"order by n.hour limit 1) is not null",
		"order by r.hour limit $1",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("the rollup prune lacks %q:\n%s", want, sql)
		}
	}
	if strings.Contains(sql, "exists") {
		t.Errorf("the rollup prune probes with an EXISTS:\n%s", sql)
	}
}
