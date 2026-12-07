package storage_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/accesspath"
)

const componentPendingEvalKeyIndex = "component_calc_rule_pending_eval_key_idx"

// evalKeyRig is a system rig with sys-1 holding m1 as a primary member and
// an echo rule bound at m1, so m1's temperature sample marks it pending with
// the key of sys-1.
func evalKeyRig(t *testing.T) *systemRig {
	t.Helper()
	r := newSystemRig(t)
	if err := r.gw.AddMember(r.ctx, "", "sys-1", "m1", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "echo", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "max(t)"}, OutputKey: "avg-temp"},
		storage.CalcRulePoint{Component: "m1"}, storage.CalcRulePoint{Component: "m2"}); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *systemRig) evalKeyOfMark(comp string) string {
	r.t.Helper()
	return scalar(r.t, r.conn, `select coalesce((select eval_key from component_calc_rule_pending where component_id = '`+r.ids[comp]+`'), '')`)
}

// A replica's claim of its own component calc marks reaches them through an
// index on the mark's evaluation key, with 100,000 marks of another key ahead of
// them in the queue, and returns only the marks it holds (#3322). The shape,
// not the timing, is what is asserted: the claim's access path is a search of
// the evaluation-key index, so it does not visit the peer's marks.
func TestAReplicaClaimsItsComponentMarksThroughTheEvalKeyIndex(t *testing.T) {
	t.Parallel()
	r := evalKeyRig(t)
	r.temp("m1", "", 20)
	mine := "system:" + r.ids["sys-1"]
	if got := r.evalKeyOfMark("m1"); got != mine {
		t.Fatalf("m1's mark carries evaluation key %q, want its primary system's %q", got, mine)
	}
	// 100,000 marks of the other system's key, all older than m1's.
	if _, err := r.conn.Exec(r.ctx, `insert into component (name, product_id)
		select 'peer-' || g, (select id from product where name = 'generic-device') from generate_series(1, 100000) g`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `insert into component_calc_rule_pending (rule_id, component_id, eval_key, marked_at)
		select (select id from component_calc_rule where name = 'echo'), c.id, 'system:' || $1::text, now() - interval '2 hours' + (row_number() over ()) * interval '1 millisecond'
		from component c where c.name like 'peer-%'`, r.ids["sys-2"]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `analyze component_calc_rule_pending`); err != nil {
		t.Fatal(err)
	}
	for name, c := range storage.ExportComponentClaims([]string{mine}, 5) {
		plan, err := accesspath.Explain(r.ctx, r.conn, c.SQL, c.Args...)
		if err != nil {
			t.Fatalf("explain the %s claim: %v", name, err)
		}
		if ok, why := plan.MustReach("component_calc_rule_pending", componentPendingEvalKeyIndex); !ok {
			t.Errorf("the %s claim does not search the evaluation-key index: %s", name, why)
		} else if !strings.Contains(plan.Scans("component_calc_rule_pending")[0].Cond, "eval_key") {
			t.Errorf("the %s claim's index condition is not on the evaluation key:\n\t%s", name, plan)
		}
	}
	// The batch and the per-mark claims lock what they read: run them.
	for _, name := range []string{"batch", "mark", "window"} {
		c := storage.ExportComponentClaims([]string{mine}, 5)[name]
		tx, err := r.conn.Begin(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := tx.Query(r.ctx, c.SQL, c.Args...)
		if err != nil {
			t.Fatalf("%s claim: %v", name, err)
		}
		var owners []string
		for rows.Next() {
			var rule, owner string
			if err := rows.Scan(&rule, &owner); err != nil {
				t.Fatal(err)
			}
			owners = append(owners, owner)
		}
		rows.Close()
		_ = tx.Rollback(r.ctx)
		if len(owners) != 1 || owners[0] != r.ids["m1"] {
			t.Errorf("the %s claim returned %v, want m1's one mark and none of the peer's", name, owners)
		}
	}
	// Holding every key, the claim is the statement it was: no owner predicate.
	for name, c := range storage.ExportComponentClaims(nil, 5) {
		if strings.Contains(c.SQL, "eval_key") {
			t.Errorf("the %s claim of a replica holding every key filters on the evaluation key:\n%s", name, c.SQL)
		}
	}
}

// A move of a component's evaluation key re-keys its pending marks in the moving
// write's transaction, so the new holder's claim finds them and the old
// owner's no longer does (#3322).
func TestAMoveRekeysAComponentsPendingMarks(t *testing.T) {
	t.Parallel()
	r := evalKeyRig(t)
	r.temp("m1", "", 20)
	sys1, sys2 := storage.SystemKey(r.ids["sys-1"]), storage.SystemKey(r.ids["sys-2"])
	if got := r.evalKeyOfMark("m1"); got != sys1.String() {
		t.Fatalf("m1's mark carries %q, want %q", got, sys1)
	}
	// A new primary system.
	if err := r.gw.AddMember(r.ctx, "", "sys-2", "m1", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.SetPrimaryMember(r.ctx, "", "sys-2", "m1", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if got := r.evalKeyOfMark("m1"); got != sys2.String() {
		t.Fatalf("after the primary moved to sys-2 the mark carries %q, want %q", got, sys2)
	}
	r.gw.ExportSetEvaluationHolder(holding(sys1))
	if n := r.drain(); n != 0 {
		t.Fatalf("the old holder served %d marks of a component that moved off its system, want none", n)
	}
	// No primary system and no location: the fleet's.
	if err := r.gw.RemoveMember(r.ctx, "", "sys-2", "m1", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.RemoveMember(r.ctx, "", "sys-1", "m1", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if got := r.evalKeyOfMark("m1"); got != "fleet" {
		t.Fatalf("after the last membership went the mark carries %q, want the fleet's", got)
	}
	r.gw.ExportSetEvaluationHolder(holding(sys2))
	if n := r.drain(); n != 0 {
		t.Fatalf("a replica holding another key served %d fleet marks, want none", n)
	}
	r.gw.ExportSetEvaluationHolder(holding(storage.FleetKey()))
	if n := r.drain(); n != 1 {
		t.Fatalf("the new holder served %d marks, want m1's one", n)
	}
}

// A mark written during a move can carry the key from before it. The claim of
// the old key re-keys it to the owner's current key and leaves it, unevaluated,
// for the new holder, who drains it; the check reads the claimed rows only
// (#3322).
func TestAClaimReKeysAMarkWhoseKeyAMoveLeftBehind(t *testing.T) {
	t.Parallel()
	r := evalKeyRig(t)
	sys1, sys2 := storage.SystemKey(r.ids["sys-1"]), storage.SystemKey(r.ids["sys-2"])
	r.temp("m1", "", 20)
	// The race: m1 is sys-1's, the mark says sys-2's.
	if _, err := r.conn.Exec(r.ctx, `update component_calc_rule_pending set eval_key = $1`, sys2.String()); err != nil {
		t.Fatal(err)
	}
	r.gw.ExportSetEvaluationHolder(holding(sys2))
	if n := r.drain(); n != 0 {
		t.Fatalf("the replica of the stale key served %d marks of a component it does not own, want none", n)
	}
	if got := r.evalKeyOfMark("m1"); got != sys1.String() {
		t.Fatalf("the claim left the mark keyed %q, want it re-keyed to %q", got, sys1)
	}
	if n := r.pending(); n != 1 {
		t.Fatalf("%d marks pending after the re-key, want the one left for its owner", n)
	}
	r.gw.ExportSetEvaluationHolder(holding(sys1))
	if n := r.drain(); n != 1 {
		t.Fatalf("the new holder served %d marks, want m1's one", n)
	}

	// The check probes the claimed pairs by the mark's unique key, not the queue.
	plan, err := accesspath.Explain(r.ctx, r.conn, storage.ExportStaleKeySQL(), []string{r.ids["m1"]}, []string{r.ids["m1"]})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range plan.Scans("component_calc_rule_pending") {
		if s.Node != "ModifyTable" && (s.Index == "" || s.Cond == "") {
			t.Errorf("the claim-time key check scans the pending queue, not the claimed rows:\n\t%s", plan)
		}
	}
}
