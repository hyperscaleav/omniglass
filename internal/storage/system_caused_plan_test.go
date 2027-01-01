package storage_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// causedPlanNode is what the test reads of a node of a query's plan.
type causedPlanNode struct {
	Alias string           `json:"Alias"`
	Loops float64          `json:"Actual Loops"`
	Plans []causedPlanNode `json:"Plans"`
}

// While a root is open, looking for the system alarms to stand on their own does
// not read the alarms under it: every tick of an outage asks.
func TestAnOpenRootsGroupIsNotReadOnEveryTick(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.component(t, "switch-1")
	if _, err := storagetest.Connect(f.ctx, f.gw, "", f.projectorN, storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink}, f.all); err != nil {
		t.Fatal(err)
	}
	f.down(t, "switch-1")
	f.down(t, f.projectorN)
	f.sweep(t)
	// A big outage: many more systems and components wait under the same root.
	conn := f.sysConn(t)
	for _, sql := range []string{
		`create temp table waiting as select a.*, gen_random_uuid() as fresh from alarm a, generate_series(1, 400)
			where a.cleared_at is null and a.root_alarm_id is not null`,
		`insert into alarm select (jsonb_populate_record(null::alarm, to_jsonb(w) - 'fresh' || jsonb_build_object('id', fresh, 'dedup_key', fresh))).* from waiting w`,
		`insert into alarm_slot select (jsonb_populate_record(null::alarm_slot, to_jsonb(x) || jsonb_build_object('alarm_id', w.fresh, 'id', uuidv7()))).*
			from waiting w join alarm_slot x on x.alarm_id = w.id`,
		`analyze alarm`, `analyze alarm_slot`} {
		if _, err := conn.Exec(f.ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	var raw []byte
	if err := conn.QueryRow(f.ctx, `explain (analyze, format json) select 1 where $1::timestamptz is null union all select 1 from (`+storage.DueSystemCausedSQL+`) q`,
		time.Now(), time.Now()).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var plan []struct{ Plan causedPlanNode }
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	seen := false
	var walk func(n causedPlanNode)
	walk = func(n causedPlanNode) {
		if n.Alias == "m" {
			seen = true
			if n.Loops != 0 {
				t.Errorf("the alarms under an open root were read %v times, want never:\n%s", n.Loops, raw)
			}
		}
		for _, c := range n.Plans {
			walk(c)
		}
	}
	walk(plan[0].Plan)
	if !seen {
		t.Fatalf("the plan names no member of the group, so this test checks nothing:\n%s", raw)
	}
}
