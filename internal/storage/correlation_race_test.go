package storage_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What else happens while a person writes a correlation rule (#4197, ADR-4197).

// include makes change to rule with the open alarms taken in, after a preview.
func (r *causeRig) include(t *testing.T, rule string, on bool) *storage.CorrelationRulePreview {
	t.Helper()
	p := r.preview(t, switched(rule, on), r.all)
	if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", rule, storage.CorrelationRulePatch{Enabled: &on},
		storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: r.all}, r.all); err != nil {
		t.Fatalf("switched to %t with the open alarms taken in: %v", on, err)
	}
	return p
}

// An alarm people were told of once it came apart is a root for good. The preview
// does not list it, and the change goes through.
func TestAnAlarmToldOnItsOwnIsLeftOutOfAChange(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1, "c2": -1})
	r.own(t, powerRule(""))
	r.down(t, "strip-1")
	r.bound(t, "c1")
	c1 := r.fails(t, "c1")
	const name = "camera-lost-power"
	r.include(t, name, false)
	r.sweep(t)
	var promoted bool
	if err := r.conn.QueryRow(r.ctx, `select promoted_at is not null and root_alarm_id is null from alarm where id = $1::uuid`, c1.ID).Scan(&promoted); err != nil || !promoted {
		t.Fatalf("c1 is told of on its own: %t, %v, want it so", promoted, err)
	}
	c2 := r.down(t, "c2")
	if p := r.include(t, name, true); p.Open.Total != 1 || p.Open.Moves[0].AlarmID != c2.ID {
		t.Errorf("the preview lists %+v, want c2 alone", p.Open.Moves)
	}
	if a, b := r.root(t, c1), r.root(t, c2); a != "" || b != "strip-1" {
		t.Errorf("c1 is under %q and c2 under %q, want c2 alone moved to strip-1", a, b)
	}
	var kept string
	if err := r.conn.QueryRow(r.ctx, `select new::text from audit_log where resource = 'correlation_rule' order by id desc limit 1`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(kept, `"open_alarms_included": {"moved": 1}`) || !strings.Contains(kept, name) {
		t.Errorf("the audit keeps %s, want the rule and the one alarm moved", kept)
	}
}

// A round reads the rules, a rule is switched off for the open alarms too, and only
// then does the round's alarm commit, under a root by that rule. The sweep finds it.
func TestAnAlarmGroupedAsItsRuleWasSwitchedOffComesApart(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	r.own(t, powerRule(""))
	strip := r.down(t, "strip-1")
	r.sweep(t)
	tx, late := r.lateBelow(t, "c1", strip)
	if _, err := tx.Exec(r.ctx, `update alarm set correlation_version = (select version from correlation_rule_version),
		correlation_rule_id = (select id from correlation_rule where name = 'camera-lost-power') where id = $1::uuid`, late.ID); err != nil {
		t.Fatal(err)
	}
	r.include(t, "camera-lost-power", false)
	r.sweep(t)
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update past_correlation_rule set replaced_at = replaced_at - interval '15 seconds'`); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	r.sweep(t)
	if got := r.root(t, late); got != "" {
		t.Errorf("it is under %q, want it alone", got)
	}
	// The trace the sweep went by does not stay.
	if _, err := r.conn.Exec(r.ctx, `update past_correlation_rule set replaced_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	r.gw.ExportLookAtPastRulesAgain()
	r.sweep(t)
	var kept int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from past_correlation_rule`).Scan(&kept); err != nil || kept != 0 {
		t.Errorf("%d traces are kept (%v), want none", kept, err)
	}
}

// An alarm whose round could not be read opens under the rules of that moment, not
// under those its server last read. So a rule that was off by then never groups it.
func TestAnAlarmTheRulesCouldNotBeReadForIsNotAskedByOlderOnes(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	r.own(t, powerRule(""))
	r.down(t, "strip-1")
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	off := false
	if _, err := other.UpdateCorrelationRule(r.ctx, "", "camera-lost-power", storage.CorrelationRulePatch{Enabled: &off}, storage.CorrelationInclude{}, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `alter table alarm rename correlation_own to gone`); err != nil {
		t.Fatal(err)
	}
	c1 := r.down(t, "c1")
	if _, err := r.conn.Exec(r.ctx, `alter table alarm rename gone to correlation_own`); err != nil {
		t.Fatal(err)
	}
	var current bool
	if err := r.conn.QueryRow(r.ctx, `select correlation_version = (select version from correlation_rule_version) from alarm where id = $1::uuid`, c1.ID).Scan(&current); err != nil || !current {
		t.Errorf("it opened under the rules in force: %t, %v, want it so", current, err)
	}
	r.sent(t)
	if got := r.root(t, c1); got != "" {
		t.Errorf("asked again it is under %q, want it alone: the rule was off", got)
	}
}

// The clean-up of earlier forms waits for a write to the rules, and holds nothing
// that write needs.
func TestTheCleanUpOfEarlierFormsWaitsForAWriteToTheRules(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, nil)
	r.own(t, powerRule(""))
	r.enable(t, "camera-lost-power", false)
	r.down(t, "strip-1") // this server reads the rules, and the form kept
	beside, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { beside.Close(context.Background()) })
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(r.ctx) }()
	if _, err := beside.Exec(r.ctx, `update past_correlation_rule set replaced_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	r.down(t, "display-1")
	if _, err := tx.Exec(r.ctx, `update correlation_rule_version set version = version + 1`); err != nil {
		t.Fatal(err)
	}
	swept := make(chan error, 1)
	go func() { swept <- r.gw.SweepEventRules(r.ctx, time.Now()) }()
	for waiting := false; !waiting; time.Sleep(20 * time.Millisecond) {
		if err := beside.QueryRow(r.ctx, `select exists (select 1 from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(r.ctx, `select 1 from past_correlation_rule for update nowait`); err != nil {
		t.Errorf("the write to the rules = %v, want no form held by the clean-up that waits for it", err)
	}
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-swept; err != nil {
		t.Error(err)
	}
}

// A preview waits for nobody who is snoozing an alarm.
func TestAPreviewTakesNoLockOnASnooze(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", powerRule(""), r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.down(t, "strip-1")
	r.down(t, "c1")
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(r.ctx) }()
	if _, err := tx.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended('alarm-snooze:' || component_id || '/' || dedup_key, 0)) from alarm`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()
	p, err := r.gw.PreviewCorrelationRule(ctx, switched("camera-lost-power", true), r.all, &storage.RecipientView{All: true})
	if err != nil || p.Open.Total != 1 {
		t.Errorf("the preview = %+v, %v, want c1 listed", p, err)
	}
}

// The limit holds too where a shipped rule is the first step and the operator's is
// the next, over a component with no alarm of its own, one alarm at a time.
func TestTheLimitCountsAnOperatorsRuleFurtherUp(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"mid": -1})
	const over = 2
	n := storage.MaxCorrelationGroup + over
	r.many(t, n, "mid", "network")
	if _, err := r.conn.Exec(r.ctx, `update correlation_rule set enabled = true, protocols = '{network}' where name = 'upstream-down'`); err != nil {
		t.Fatal(err)
	}
	r.own(t, powerRule(""))
	r.down(t, "strip-1")
	for i := range n {
		r.down(t, fmt.Sprintf("many-%d", i+1))
	}
	var under, own int
	if err := r.conn.QueryRow(r.ctx, `select count(*) filter (where root_alarm_id is not null), count(*) filter (where correlation_own) from alarm where cleared_at is null`).Scan(&under, &own); err != nil {
		t.Fatal(err)
	}
	if under != storage.MaxCorrelationGroup || own != under {
		t.Errorf("%d are grouped and %d counted, want %d of each", under, own, storage.MaxCorrelationGroup)
	}
}

// Switching one rule off also moves alarms that other rules grouped: one further down
// the chain gets a nearer root or none, and one that a second rule fits gets that
// rule's cause. The preview lists them all, and that is what happens.
func TestAPreviewListsTheAlarmsOtherRulesGrouped(t *testing.T) {
	t.Parallel()
	const own = "camera-lost-power"
	for rule, want := range map[string]map[string]string{ // where each alarm the preview lists goes
		own:             {"mid": "", "many-1": "mid"},
		"upstream-down": {"many-1": "", "both": "strip-1"},
	} {
		t.Run(rule, func(t *testing.T) {
			t.Parallel()
			r := newCauseRig(t)
			r.cameras(t, map[string]float64{"mid": -1, "both": -1})
			r.many(t, 1, "mid", "network")
			r.wire(t, "both < switch-1 "+connection.KindNetworkLink+" ge1")
			if _, err := r.conn.Exec(r.ctx, `update correlation_rule set protocols = '{network}' where name = 'upstream-down'`); err != nil {
				t.Fatal(err)
			}
			r.enable(t, "upstream-down", true)
			r.own(t, powerRule(""))
			open := map[string]*storage.Alarm{}
			for _, name := range []string{"strip-1", "switch-1", "mid", "many-1", "both"} {
				open[name] = r.down(t, name)
			}
			is := map[string]string{"strip-1": "", "switch-1": "", "mid": "strip-1", "many-1": "strip-1", "both": "switch-1"}
			r.under(t, "as they opened", open, is)
			listed := map[string]string{}
			for _, m := range r.include(t, rule, false).Open.Moves {
				listed[m.ComponentName] = ""
				if m.To != nil {
					listed[m.ComponentName] = m.To.ComponentName
				}
			}
			if !maps.Equal(listed, want) {
				t.Errorf("the preview lists %v, want %v", listed, want)
			}
			r.recheck(t)
			maps.Copy(is, want)
			r.under(t, "after the change", open, is)
			if rule != own {
				return
			}
			// Switched on again for new alarms only, the rule says why it leaves mid alone.
			r.enable(t, own, true)
			_, vs, err := r.gw.ExplainAlarm(r.ctx, open["mid"].ComponentID, open["mid"].ID, r.all)
			if err != nil {
				t.Fatal(err)
			}
			said := map[string]correlate.Miss{}
			for _, v := range vs {
				said[v.RuleName] = v.Failed
			}
			if said[own] != correlate.MissNewer {
				t.Errorf("the rule says %q of an alarm older than it, want %q", said[own], correlate.MissNewer)
			}
		})
	}
}

// asks counts, from now on, how many times each component is marked to be asked again.
func (r *causeRig) asks(t *testing.T) func() map[string]int {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, `create table asked_log (component_id uuid);
		create function log_asked() returns trigger language plpgsql as $$ begin insert into asked_log values (new.component_id); return null; end $$;
		create trigger log_asked after insert on alarm_root_recheck_due for each row execute function log_asked()`); err != nil {
		t.Fatal(err)
	}
	return func() map[string]int {
		rows, err := r.conn.Query(r.ctx, `select c.name, count(*) from asked_log l join component c on c.id = l.component_id group by 1`)
		if err != nil {
			t.Fatal(err)
		}
		out, name, n := map[string]int{}, "", 0
		if _, err := pgx.ForEachRow(rows, []any{&name, &n}, func() error { out[name] = n; return nil }); err != nil {
			t.Fatal(err)
		}
		return out
	}
}

// The sweep asks again what a change with the open alarms could not see, a few times
// and not at every tick. What the change itself moved it leaves alone.
func TestTheSweepDoesNotAskAChangesOwnMovesAgain(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	spec := powerRule("")
	spec.TimeLimit = 10 * time.Minute
	r.own(t, spec)
	r.opened(t, r.down(t, "strip-1"), 30*time.Minute)
	c1 := r.down(t, "c1")
	if got := r.root(t, c1); got != "" {
		t.Fatalf("c1 is under %q, want it past the time limit", got)
	}
	const name = "camera-lost-power"
	longer := storage.CorrelationRulePatch{TimeLimit: new(time.Duration)}
	*longer.TimeLimit = 2 * time.Hour
	p := r.preview(t, storage.CorrelationRuleChange{Ref: name, Patch: longer}, r.all)
	if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", name, longer, storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: r.all}, r.all); err != nil {
		t.Fatal(err)
	}
	if got := r.root(t, c1); got != "strip-1" {
		t.Fatalf("c1 is under %q, want the change to have put it under strip-1", got)
	}
	for range 3 { // whatever else was marked is asked
		r.sweep(t)
	}
	asked := r.asks(t)
	// asks says how often c1 is marked by two sweeps, of a trace asked so often already.
	asks := func(already int) int {
		t.Helper()
		if _, err := r.conn.Exec(r.ctx, `update past_correlation_rule set asked = $1 where included`, already); err != nil {
			t.Fatal(err)
		}
		was := asked()["c1"]
		r.sweep(t)
		r.sweep(t)
		return asked()["c1"] - was
	}
	if n := asks(0); n != 0 {
		t.Errorf("the sweeps asked c1 again %d times, want none: the change placed it", n)
	}
	// Written by something else at that moment, it is asked, and not at every sweep: the
	// third time is not due for ten minutes.
	if _, err := r.conn.Exec(r.ctx, `update alarm set updated_at = updated_at + interval '1 millisecond' where component_id = $1::uuid`, r.comps["c1"]); err != nil {
		t.Fatal(err)
	}
	if n := asks(0); n < 1 {
		t.Error("the sweeps did not ask c1 again, want it asked: the change did not write it last")
	}
	if n := asks(3); n != 0 {
		t.Errorf("asked three times already, the sweeps asked c1 again %d times, want none so soon", n)
	}
}

// Another server made the change, and this one's sweep still holds the rules as they
// were. It goes by the database, so the trace of the change does not stay.
func TestASweepWithOlderRulesStillCleansUp(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, nil)
	r.own(t, powerRule(""))
	if _, err := r.conn.Exec(r.ctx, `delete from past_correlation_rule`); err != nil {
		t.Fatal(err)
	}
	r.down(t, "strip-1") // this server reads the rules
	for range 4 {        // and has nothing left to ask, so it does not read them again
		r.sweep(t)
	}
	mine := r.gw
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	r.gw = other
	r.include(t, "camera-lost-power", false)
	r.gw = mine
	if _, err := r.conn.Exec(r.ctx, `update past_correlation_rule set replaced_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	r.gw.ExportLookAtPastRulesAgain()
	r.sweep(t)
	var kept int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from past_correlation_rule`).Scan(&kept); err != nil || kept != 0 {
		t.Errorf("%d traces are kept (%v), want none", kept, err)
	}
}

// A rule's when reads a key of the operator's own. The key is deleted, a server
// reads the rules without it, and the key is made again: the rule works again.
func TestAWhenReadsAKeyThatWasMadeAgain(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1, "c2": -1})
	key := func() {
		t.Helper()
		if _, err := r.conn.Exec(r.ctx, `insert into property_type (name, label, data_type) values ('own-key', 'Own key', 'string')`); err != nil {
			t.Fatal(err)
		}
	}
	key()
	r.own(t, powerRule(`!event.has["own-key"]`))
	r.down(t, "strip-1")
	if _, err := r.conn.Exec(r.ctx, `delete from property_type where name = 'own-key'`); err != nil {
		t.Fatal(err)
	}
	if got := r.root(t, r.down(t, "c1")); got != "" {
		t.Errorf("with its key gone, the rule put c1 under %q, want it alone", got)
	}
	key()
	if got := r.root(t, r.down(t, "c2")); got != "strip-1" {
		t.Errorf("with its key back, c2 is under %q, want strip-1", got)
	}
}

// A new rule has no mark: nothing can take in the open alarms before it is saved.
func TestAPreviewOfANewRuleHasNoMark(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, nil)
	spec := powerRule("")
	if p := r.preview(t, storage.CorrelationRuleChange{New: &spec}, r.all); p.Mark != "" {
		t.Errorf("the mark is %q, want none", p.Mark)
	}
}

// A rule's when reads a key that is gone. The rule can still be switched off. It cannot
// be switched on again, since it would link nothing, and the refusal names the key.
func TestARuleWhoseKeyIsGoneCannotBeSwitchedOn(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	if _, err := r.conn.Exec(r.ctx, `insert into property_type (name, label, data_type) values ('own-key', 'Own key', 'string')`); err != nil {
		t.Fatal(err)
	}
	spec := powerRule(`!event.has["own-key"]`)
	r.own(t, spec)
	if _, err := r.conn.Exec(r.ctx, `delete from property_type where name = 'own-key'`); err != nil {
		t.Fatal(err)
	}
	turn := func(on bool) error {
		_, err := r.gw.UpdateCorrelationRule(r.ctx, "", spec.Name, storage.CorrelationRulePatch{Enabled: &on}, storage.CorrelationInclude{}, r.all)
		return err
	}
	if err := turn(false); err != nil {
		t.Fatalf("switch it off: %v", err)
	}
	_, preview := r.gw.PreviewCorrelationRule(r.ctx, storage.CorrelationRuleChange{Ref: spec.Name, Patch: storage.CorrelationRulePatch{Enabled: new(true)}}, r.all, nil)
	for what, err := range map[string]error{"switch it on": turn(true), "preview switching it on": preview} {
		if !errors.Is(err, storage.ErrCorrelationRuleInvalid) || !strings.Contains(err.Error(), "own-key") {
			t.Errorf("%s: %v, want a refusal that names own-key", what, err)
		}
	}
}
