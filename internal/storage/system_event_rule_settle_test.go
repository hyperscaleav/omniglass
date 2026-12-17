package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// openIDs is the ids of a system's open rule alarms, in order.
func (f *sysAlarmFixture) openIDs(t *testing.T, system string) string {
	t.Helper()
	return strings.Join(f.rows(t, `select a.id::text || ' ' || a.severity from alarm a join system s on s.id = a.system_id
		where s.name = $1 and a.cleared_at is null and a.system_event_rule_id is not null order by 1`, system), ",")
}

// Editing a system event rule evaluates it again in place, as a component
// event rule's edit does (#3333): an alarm whose condition still holds under
// the new criteria stays open, the same alarm, with no second fire event; a
// level change leaves the open alarm at the level it was raised at; one
// whose condition no longer holds clears, as resolved.
func TestEditingASystemEventRuleEvaluatesAgainInPlace(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear),
		Severity: sp("high"), ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	raised := f.openIDs(t, "room-101")
	if raised == "" {
		t.Fatal("the rule raised nothing")
	}
	edit := func(spec storage.SystemEventRuleSpec) {
		t.Helper()
		spec.ComponentRead, spec.SystemRead = all, all
		if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", spec, f.all); err != nil {
			t.Fatal(err)
		}
	}
	edit(storage.SystemEventRuleSpec{FireCriteria: sp(`slot.projection["signal-state"] != "present"`)})
	if got := f.openIDs(t, "room-101"); got != raised {
		t.Fatalf("after a criteria edit that still holds, open = %q, want %q kept", got, raised)
	}
	f.sweep(t)
	if got := f.openIDs(t, "room-101"); got != raised {
		t.Fatalf("evaluated again under the new criteria, open = %q, want %q kept", got, raised)
	}
	edit(storage.SystemEventRuleSpec{Severity: sp("warning")})
	f.sweep(t)
	if got := f.openIDs(t, "room-101"); got != raised {
		t.Fatalf("after a level change, open = %q, want %q kept at the level it was raised at", got, raised)
	}
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired +alarm" {
		t.Fatalf("events = %s, want the one fire transition", got)
	}
	edit(storage.SystemEventRuleSpec{FireCriteria: sp(`slot.projection["signal-state"] == "flicker"`), ClearCriteria: sp(darkFire)})
	f.sweep(t)
	if got := f.openIDs(t, "room-101"); got != "" {
		t.Fatalf("after an edit whose condition no longer holds, open = %q, want it cleared", got)
	}
	if r := clearReason(t, f.ctx, f.dsn, strings.Fields(raised)[0]); r != storage.ClearReasonResolved {
		t.Fatalf("clear reason = %q, want resolved", r)
	}
}

// A severity turned off resolves the open alarm and keeps the firing; turned
// back on, the firing opens its alarm again; neither writes a transition, as on
// the component tier.
func TestASystemEventRuleSeverityTurnedOffAndOnCarriesToItsFirings(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear),
		Severity: sp("high"), ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	for _, c := range []struct{ severity, want string }{{"", ""}, {"high", "dark high"}} {
		if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Severity: sp(c.severity)}, f.all); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(f.openOn(t, "room-101"), ","); got != c.want {
			t.Fatalf("severity %q: open = %q, want %q", c.severity, got, c.want)
		}
		f.sweep(t)
		if got := strings.Join(f.openOn(t, "room-101"), ","); got != c.want {
			t.Fatalf("severity %q, evaluated again: open = %q, want %q", c.severity, got, c.want)
		}
	}
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired +alarm" {
		t.Fatalf("events = %s, want the one fire transition", got)
	}
}

// A binding override's edit settles the same way: an override of the
// criteria that still holds keeps the alarm open.
func TestEditingASystemBindingOverrideEvaluatesAgainInPlace(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear), Severity: sp("high")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	raised := f.openIDs(t, "room-101")
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{System: "room-101", Overrides: storage.SystemEventRuleOverrides{
		FireCriteria: sp(`slot.projection["signal-state"] != "present"`)}})
	f.sweep(t)
	if got := f.openIDs(t, "room-101"); got != raised || raised == "" {
		t.Fatalf("after an override that still holds, open = %q, want %q kept", got, raised)
	}
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired +alarm" {
		t.Fatalf("events = %s, want the one fire transition", got)
	}
}

// An edit that changes the slots a rule reads changes who each firing is
// about, so it ends what the rule held there as the rule's (reason rule), in
// the edit, the way a rule edit ended them before #3333: never as a member
// leaving its slot on the next sweep.
func TestAnEditThatChangesTheSlotsARuleReadsEndsItsFiringsAsTheRules(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "audio", Quorum: new(0), AcceptedTypes: []string{"projector"}}); err != nil {
		t.Fatal(err)
	}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear), Severity: sp("high"),
		FireEventType: sp("rule-fired"), ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	raised := f.openIDs(t, "room-101")
	if raised == "" {
		t.Fatal("the rule raised nothing")
	}
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all,
		FireCriteria: sp(darkFire + ` && slot.audio["signal-state"] == "absent"`)}, f.all); err != nil {
		t.Fatal(err)
	}
	if got := f.openIDs(t, "room-101"); got != "" {
		t.Fatalf("after an edit reading another slot, open = %q, want it ended in the edit", got)
	}
	if r := clearReason(t, f.ctx, f.dsn, strings.Fields(raised)[0]); r != storage.ClearReasonRule {
		t.Fatalf("clear reason = %q, want rule", r)
	}
}

// An edit that turns a severity on and makes the condition false evaluates
// first, as the component tier's does: the firing the new criteria no longer
// hold ends, and no alarm is raised for it (#3333 review).
func TestAnEditTurningSeverityOnEvaluatesBeforeItRaises(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear),
		ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired" {
		t.Fatalf("events = %s, want the fire transition with no alarm", got)
	}
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Severity: sp("high"),
		FireCriteria: sp(`slot.projection["signal-state"] == "flicker"`), ClearCriteria: sp(darkFire)}, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if n := f.rows(t, `select a.id::text from alarm a join system s on s.id = a.system_id where s.name = 'room-101' and a.system_event_rule_id is not null`); len(n) != 0 {
		t.Fatalf("the edit raised %d alarms for a firing its criteria no longer hold", len(n))
	}
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired,rule-cleared" {
		t.Fatalf("events = %s, want the fire transition and its clear", got)
	}
}

// An edit naming a rule in explains holds that rule's name while it checks
// it (#3333 review): a rename of it in flight is waited for, and the edit
// then finds the name gone and is refused, so it never commits a name no rule
// has (it read the old name, the rename's rewrite missed its uncommitted row).
func TestAnExplainsEditNeverCommitsANameARenameIsTaking(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "dark", FireCriteria: sp(darkFire)})
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "blank", FireCriteria: sp(darkFire)})
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	rename, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rename.Rollback(f.ctx) }()
	// What RenameSystemEventRule takes and writes: its old and new names'
	// locks, the name, then every explains that names it (none yet: the
	// edit's row is not committed).
	for _, n := range []string{"dark", "dim"} {
		if _, err := rename.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSystemRuleNameLockKey(n)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rename.Exec(f.ctx, `update system_event_rule set name = 'dim' where name = 'dark'`); err != nil {
		t.Fatal(err)
	}
	if _, err := rename.Exec(f.ctx, `update system_event_rule set explains = array_replace(explains, 'dark', 'dim') where 'dark' = any(explains)`); err != nil {
		t.Fatal(err)
	}
	edited := make(chan error, 1)
	go func() {
		_, err := f.gw.UpdateSystemEventRule(f.ctx, "", "blank", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Explains: []string{"dark"}}, f.all)
		edited <- err
	}()
	var editErr error
	waiting := lockWaitersOrDone(t, f.ctx, f.dsn, edited, &editErr)
	if err := rename.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if waiting {
		select {
		case editErr = <-edited:
		case <-time.After(20 * time.Second):
			t.Fatal("the edit never finished")
		}
	}
	dangling := f.rows(t, `select e from system_event_rule r, unnest(r.explains) e
		where not exists (select 1 from system_event_rule x where x.name = e)`)
	if len(dangling) != 0 {
		t.Fatalf("explains names %v, which no rule has (the edit returned %v)", dangling, editErr)
	}
	if !errors.Is(editErr, storage.ErrSystemEventRuleInvalid) {
		t.Fatalf("the edit returned %v, want ErrSystemEventRuleInvalid naming dark", editErr)
	}
}

// lockWaitersOrDone waits until a session waits on a lock (true) or done
// delivers first (false, its value in *got).
func lockWaitersOrDone(t *testing.T, ctx context.Context, dsn string, done <-chan error, got *error) bool {
	t.Helper()
	probe, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close(ctx)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case *got = <-done:
			return false
		default:
		}
		var n int
		if err := probe.QueryRow(ctx, `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the edit neither finished nor waited")
	return false
}

// A rename of a rule never holds the row of a rule explaining it while it
// waits on its own evaluating lock (#3333 review, blocking finding 1): a
// sweep holding the renamed rule's evaluating lock shared and wanting the
// explainer's, and an edit of the explainer holding that one's evaluating
// lock and wanting its row, would otherwise close a cycle with the rename.
// Here the sweep and the edit are raw transactions taking those locks in
// their writers' order; the rename waits on the sweep, the edit takes its
// row without waiting, and all three finish.
func TestARenameNeverHoldsAnExplainersRowWhileItWaits(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "dark", FireCriteria: sp(darkFire)})
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "blank", FireCriteria: sp(darkFire), Explains: []string{"dark"}})
	dark, err := f.gw.GetSystemEventRule(f.ctx, "dark")
	if err != nil {
		t.Fatal(err)
	}
	blank, err := f.gw.GetSystemEventRule(f.ctx, "blank")
	if err != nil {
		t.Fatal(err)
	}
	sweep, sweepTx := rawTx(t, f)
	defer sweep.Close(f.ctx)
	edit, editTx := rawTx(t, f)
	defer edit.Close(f.ctx)
	if _, err := sweepTx.Exec(f.ctx, `select pg_advisory_xact_lock_shared(hashtextextended($1, 0))`, storage.ExportSystemRuleLockKey(dark.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := editTx.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSystemRuleLockKey(blank.ID)); err != nil {
		t.Fatal(err)
	}
	renamed := make(chan error, 1)
	go func() {
		_, err := f.gw.RenameSystemEventRule(f.ctx, "", "dark", "dim", f.all)
		renamed <- err
	}()
	var renameErr error
	if !lockWaitersOrDone(t, f.ctx, f.dsn, renamed, &renameErr) {
		t.Fatalf("the rename finished (%v) under the sweep's shared evaluating lock", renameErr)
	}
	// The edit's next lock: its row. The rename waiting must not hold it.
	if _, err := editTx.Exec(f.ctx, `select 1 from system_event_rule where id = $1::uuid for update nowait`, blank.ID); err != nil {
		t.Fatalf("the edit could not take its row while the rename waits: %v", err)
	}
	swept := make(chan error, 1)
	go func() {
		_, err := sweepTx.Exec(f.ctx, `select pg_advisory_xact_lock_shared(hashtextextended($1, 0))`, storage.ExportSystemRuleLockKey(blank.ID))
		swept <- err
	}()
	if err := editTx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := waitErr(t, swept, "the sweep"); err != nil {
		t.Fatalf("the sweep: %v", err)
	}
	if err := sweepTx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := waitErr(t, renamed, "the rename"); err != nil {
		t.Fatalf("the rename: %v", err)
	}
	if got := f.rows(t, `select array_to_string(explains, ',') from system_event_rule where name = 'blank'`); len(got) != 1 || got[0] != "dim" {
		t.Fatalf("blank explains %v, want dim", got)
	}
}

// Two rules that explain each other are edited at once without a deadlock
// (#3333 review, blocking finding 2): an edit of one never takes the other's
// row, so it finishes while an edit of the other holds that rule's
// evaluating lock and row, and that edit then finishes too.
func TestEditsOfRulesExplainingEachOtherNeverDeadlock(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "dark", FireCriteria: sp(darkFire)})
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "blank", FireCriteria: sp(darkFire), Explains: []string{"dark"}})
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Explains: []string{"blank"}}, f.all); err != nil {
		t.Fatal(err)
	}
	dark, err := f.gw.GetSystemEventRule(f.ctx, "dark")
	if err != nil {
		t.Fatal(err)
	}
	blank, err := f.gw.GetSystemEventRule(f.ctx, "blank")
	if err != nil {
		t.Fatal(err)
	}
	// An edit of blank, part way: its evaluating lock, then its row.
	other, otherTx := rawTx(t, f)
	defer other.Close(f.ctx)
	if _, err := otherTx.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSystemRuleLockKey(blank.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := otherTx.Exec(f.ctx, `select 1 from system_event_rule where id = $1::uuid for update`, blank.ID); err != nil {
		t.Fatal(err)
	}
	edited := make(chan error, 1)
	go func() {
		_, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Label: sp("Dark"), Explains: []string{"blank"}}, f.all)
		edited <- err
	}()
	var editErr error
	if lockWaitersOrDone(t, f.ctx, f.dsn, edited, &editErr) {
		// Waiting on blank's row is the old order: the other edit then
		// reads dark's, and Postgres aborts one of the two.
		_, otherErr := otherTx.Exec(f.ctx, `select 1 from system_event_rule where id = $1::uuid for key share`, dark.ID)
		editErr = waitErr(t, edited, "the edit")
		t.Fatalf("the edit of dark waited on blank's row (edit %v, other %v)", editErr, otherErr)
	}
	if editErr != nil {
		t.Fatalf("the edit of dark: %v", editErr)
	}
	if _, err := otherTx.Exec(f.ctx, `select 1 from system_event_rule where id = $1::uuid for key share`, dark.ID); err != nil {
		t.Fatalf("the other edit: %v", err)
	}
	if err := otherTx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
}

// rawTx is a transaction on a connection of its own, rolled back when the
// test ends if it is still open.
func rawTx(t *testing.T, f *sysAlarmFixture) (*pgx.Conn, pgx.Tx) {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return conn, tx
}

// waitErr is what done delivers, failing the test after 20 seconds.
func waitErr(t *testing.T, done <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatalf("%s never finished", what)
		return nil
	}
}
