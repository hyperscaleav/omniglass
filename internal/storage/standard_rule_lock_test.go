package storage_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A evaluation that raises one rule's alarm and then clears another's takes the
// system's health lock before that second alarm row. An edit that clears the
// same alarm (disabling its rule, unassigning its member) must not hold that
// row while it waits for the health lock, or the two deadlock and one of them
// is lost: the operator's edit fails, or the evaluation, whose due mark is
// already spent, never lands (#3200 review, blocking finding 1).
//
// The race is made deterministic by holding the system's health lock from a
// third transaction: the evaluation blocks there after its first raise, the
// edit starts and blocks wherever it blocks, then the lock is let go. Both
// must finish, and the evaluation's raise must stand.
func TestEvaluatingAndAnEditThatClearsItsAlarmsNeverDeadlock(t *testing.T) {
	t.Parallel()
	edits := map[string]func(f *sysAlarmFixture) error{
		"disable the rule": func(f *sysAlarmFixture) error {
			off := false
			_, err := f.gw.UpdateSystemEventRule(f.ctx, "", "b-held", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, Enabled: &off}, f.all)
			return err
		},
		"delete the rule": func(f *sysAlarmFixture) error {
			return f.gw.DeleteSystemEventRule(f.ctx, "", "b-held", f.all)
		},
		"unassign the member": func(f *sysAlarmFixture) error {
			return f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all)
		},
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			// a-raise is evaluated first (by name) and raises; b-held is open and
			// the same evaluation clears it.
			f.rule(t, "a-raise", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
			f.rule(t, "b-held", `slot.projection["signal-state"] == "present"`, `slot.projection["signal-state"] == "absent"`)
			f.report(t, f.projectorN, "signal-state", "present")
			f.sweep(t)
			if open := f.open(t); len(open) != 1 || *open[0].RaisedByRule != "b-held" {
				t.Fatalf("open = %+v, want b-held's alarm alone", open)
			}
			f.report(t, f.projectorN, "signal-state", "absent")

			conn, err := pgx.Connect(f.ctx, f.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(f.ctx)
			blocker, err := conn.Begin(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = blocker.Rollback(f.ctx) }()
			if _, err := blocker.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportHealthLockKey("system", f.sysID)); err != nil {
				t.Fatal(err)
			}
			// Waits are read on a connection of their own: pg_stat_activity is
			// snapshotted once per transaction, so the blocker's would go stale.
			probe, err := pgx.Connect(f.ctx, f.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer probe.Close(f.ctx)
			waiters := func() int {
				var n int
				if err := probe.QueryRow(f.ctx, `select count(*) from pg_stat_activity where datname = current_database()
					and wait_event_type = 'Lock'`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			waitFor := func(n int, what string) {
				t.Helper()
				deadline := time.Now().Add(10 * time.Second)
				for waiters() < n {
					if time.Now().After(deadline) {
						t.Fatalf("%s never waited on a lock", what)
					}
					time.Sleep(20 * time.Millisecond)
				}
			}

			evaluated := make(chan error, 1)
			go func() { evaluated <- f.gw.SweepStandardRules(f.ctx, time.Now()) }()
			waitFor(1, "the evaluation")
			edited := make(chan error, 1)
			go func() { edited <- edit(f) }()
			waitFor(2, "the edit")
			if err := blocker.Rollback(f.ctx); err != nil {
				t.Fatal(err)
			}
			for what, ch := range map[string]chan error{"the evaluation": evaluated, "the edit": edited} {
				select {
				case err := <-ch:
					if err != nil {
						t.Fatalf("%s failed: %v", what, err)
					}
				case <-time.After(20 * time.Second):
					t.Fatalf("%s never finished", what)
				}
			}
			// The sweep logs a lost evaluation rather than failing, so its raise
			// is the proof it landed: a-raise's alarm was raised by it, and
			// only the unassign may have cleared it since (as replaced).
			var raised int
			if err := conn.QueryRow(f.ctx, `select count(*) from alarm a join system_event_rule r on r.id = a.system_event_rule_id
				where a.system_id = $1::uuid and r.name = 'a-raise'`, f.sysID).Scan(&raised); err != nil {
				t.Fatal(err)
			}
			if raised != 1 {
				t.Fatalf("a-raise raised %d alarms, want 1: the evaluation was lost", raised)
			}
		})
	}
}

// A rule edit and an unassign that clear alarms naming the same member never
// deadlock (#3200 review, round 2): the unassign clears its member's alarms
// in id order, taking the health lock after the first, while an edit locks
// its rule's alarms up front and takes the health lock after them. Without a
// lock both share, the unassign holds the health lock and waits on the
// edit's alarm row while the edit waits on the health lock.
func TestAnEditAndAnUnassignThatClearTheSameMembersAlarmsNeverDeadlock(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	// p-raise raises first (judged by name), so its alarm holds the lower id.
	f.rule(t, "p-raise", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
	f.rule(t, "q-raise", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	if open := f.open(t); len(open) != 2 {
		t.Fatalf("open = %d, want p-raise's and q-raise's", len(open))
	}

	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	blocker, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(f.ctx) }()
	if _, err := blocker.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportHealthLockKey("system", f.sysID)); err != nil {
		t.Fatal(err)
	}
	probe, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close(f.ctx)
	waitFor := func(n int, what string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			var got int
			if err := probe.QueryRow(f.ctx, `select count(*) from pg_stat_activity where datname = current_database()
				and wait_event_type = 'Lock'`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got >= n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never waited on a lock", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	unassigned := make(chan error, 1)
	go func() {
		unassigned <- f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all)
	}()
	waitFor(1, "the unassign")
	off := false
	edited := make(chan error, 1)
	go func() {
		_, err := f.gw.UpdateSystemEventRule(f.ctx, "", "q-raise", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, Enabled: &off}, f.all)
		edited <- err
	}()
	waitFor(2, "the edit")
	if err := blocker.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	for what, ch := range map[string]chan error{"the unassign": unassigned, "the edit": edited} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s failed: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
	if open := f.open(t); len(open) != 0 {
		t.Fatalf("open = %d after the unassign and the disable, want none", len(open))
	}
}

// A binding that lands while an evaluation is under way, its rule then
// edited, never deadlocks the evaluation and the edit (#3253 review): the
// evaluation acts only on the rules it holds shared, so a rule whose binding
// landed after it took its locks is not evaluated (the system is kept due),
// and the edit never holds that rule's row against a raise the evaluation
// makes.
func TestABindingLandingMidEvaluationThenAnEditNeverDeadlocks(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "a-raise", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, Name: "z-late", FireCriteria: sp(`slot.projection["signal-state"] == "absent"`),
		ClearCriteria: sp(`slot.projection["signal-state"] == "present"`), Severity: sp("high")})
	f.report(t, f.projectorN, "signal-state", "absent")

	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	blocker, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(f.ctx) }()
	if _, err := blocker.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportHealthLockKey("system", f.sysID)); err != nil {
		t.Fatal(err)
	}
	probe, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close(f.ctx)
	waitFor := func(n int, what string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			var got int
			if err := probe.QueryRow(f.ctx, `select count(*) from pg_stat_activity where datname = current_database()
				and wait_event_type = 'Lock'`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got >= n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never waited on a lock", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	// The binding lands after the evaluation read its rules and before it
	// evaluates them.
	bound := false
	f.gw.ExportSetEvaluationHook(func(string) error {
		if bound {
			return nil
		}
		bound = true
		_, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "z-late", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"}, f.all, f.all, f.all)
		return err
	})
	evaluated := make(chan error, 1)
	go func() { evaluated <- f.gw.ExportEvaluateSystemRules(f.ctx, f.sysID, time.Now()) }()
	waitFor(1, "the evaluation")
	edited := make(chan error, 1)
	go func() {
		_, err := f.gw.UpdateSystemEventRule(f.ctx, "", "z-late", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, Severity: sp("average")}, f.all)
		edited <- err
	}()
	// The edit either finishes while the evaluation waits (the evaluation
	// left z-late unlocked and kept the system due; a due mark waits on no
	// one, #3650) or waits itself; either way it is under way before the
	// evaluation goes on.
	editDone := make(chan error, 1)
	deadline := time.Now().Add(10 * time.Second)
	for waiting := false; !waiting; {
		if time.Now().After(deadline) {
			t.Fatal("the edit neither finished nor waited on a lock")
		}
		select {
		case err := <-edited:
			editDone <- err
			waiting = true
		default:
			var got int
			if err := probe.QueryRow(f.ctx, `select count(*) from pg_stat_activity where datname = current_database()
				and wait_event_type = 'Lock'`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got >= 2 {
				editDone = edited
				waiting = true
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if err := blocker.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	for what, ch := range map[string]chan error{"the evaluation": evaluated, "the edit": editDone} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s failed: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
	// No alarm stands at the severity the edit replaced.
	for _, a := range f.openOn(t, "room-101") {
		if a == "z-late high" {
			t.Fatalf("open = %v: z-late's alarm stands at the severity its edit replaced", f.openOn(t, "room-101"))
		}
	}
}

// A rule an evaluation meets as a newcomer, its id below one the evaluation
// already holds, is never waited on (#3253 review): a writer holding several
// rules exclusive in id order (a standard created from a template) may hold
// the lower and wait on the higher, so a blocking take would close the cycle.
// The evaluation tries it, leaves it unlocked when it is held, evaluates
// what it holds, and keeps the system due; a later sweep evaluates both.
func TestANewcomerBelowAHeldRuleIsNeverWaitedOn(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	dark, light := `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`
	// Created in turn, so low's uuidv7 sorts below high's.
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, Name: "low", FireCriteria: sp(dark), ClearCriteria: sp(light), Severity: sp("high")})
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, Name: "high", FireCriteria: sp(dark), ClearCriteria: sp(light), Severity: sp("high")})
	low, err := f.gw.GetSystemEventRule(f.ctx, "low")
	if err != nil {
		t.Fatal(err)
	}
	high, err := f.gw.GetSystemEventRule(f.ctx, "high")
	if err != nil {
		t.Fatal(err)
	}
	if low.ID >= high.ID {
		t.Fatalf("low %s does not sort below high %s", low.ID, high.ID)
	}
	f.bind(t, "high", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t) // high fires; the system's marks are spent

	writer, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close(f.ctx)
	wtx, err := writer.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wtx.Rollback(f.ctx) }()
	probe, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close(f.ctx)
	writerDone := make(chan error, 1)
	f.gw.ExportSetRuleLockRoundHook(func(_ string, round int) {
		if round != 1 {
			return
		}
		// Low lands bound after the evaluation took high, then a writer
		// takes low exclusive and waits on high: the template's shape.
		if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "low", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"}, f.all, f.all, f.all); err != nil {
			t.Error(err)
			return
		}
		if _, err := wtx.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSystemRuleLockKey(low.ID)); err != nil {
			t.Error(err)
			return
		}
		go func() {
			_, err := wtx.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSystemRuleLockKey(high.ID))
			writerDone <- err
		}()
		deadline := time.Now().Add(10 * time.Second)
		for {
			var n int
			if err := probe.QueryRow(f.ctx, `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&n); err != nil {
				t.Error(err)
				return
			}
			if n >= 1 {
				return
			}
			if time.Now().After(deadline) {
				t.Error("the writer never waited on high")
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	evaluated := make(chan error, 1)
	go func() { evaluated <- f.gw.ExportEvaluateSystemRules(f.ctx, f.sysID, time.Now()) }()
	select {
	case err := <-evaluated:
		if err != nil {
			t.Fatalf("the evaluation failed: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the evaluation never finished")
	}
	select {
	case err := <-writerDone:
		if err != nil {
			t.Fatalf("the writer failed: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the writer never took high")
	}
	if err := wtx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.gw.ExportSetRuleLockRoundHook(nil)
	if due := f.rows(t, `select system_id::text from system_event_rule_due where system_id = $1::uuid`, f.sysID); len(due) != 1 {
		t.Fatal("the system is not due after an evaluation that left low unlocked")
	}
	f.sweep(t)
	if got := strings.Join(f.openOn(t, "room-101"), ","); got != "high high,low high" {
		t.Fatalf("open = %s, want both rules' alarms once a sweep evaluated low", got)
	}
}

// A set-based system batch and a binding write on one of its rules never
// deadlock (#3375 review): the batch takes the rules' shared locks before it
// spends the systems' due marks, as the serial evaluation does. A binding
// write holds its rule's lock exclusive and then marks the systems it reaches
// due; were the batch to delete a system's mark first and then wait on the
// rule, that mark would wait on the batch and the two would deadlock.
//
// The writer here does what the binding write does, in its order: the rule's
// lock, then the due mark, the batch started in between.
func TestASystemBatchAndABindingWriteNeverDeadlock(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "a-raise", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
	f.report(t, f.projectorN, "signal-state", "absent")
	r, err := f.gw.GetSystemEventRule(f.ctx, "a-raise")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close(f.ctx)
	if _, err := probe.Exec(f.ctx, `insert into system_event_rule_due (system_id) values ($1::uuid)`, f.sysID); err != nil {
		t.Fatal(err)
	}
	deadlocks := func() int64 {
		t.Helper()
		var n int64
		if err := probe.QueryRow(f.ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()

	writer, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close(f.ctx)
	wtx, err := writer.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wtx.Rollback(f.ctx) }()
	if _, err := wtx.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSystemRuleLockKey(r.ID)); err != nil {
		t.Fatal(err)
	}
	evaluated := make(chan error, 1)
	go func() { evaluated <- f.gw.ExportEvaluateSystemBatch(f.ctx, []string{f.sysID}, time.Now()) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := probe.QueryRow(f.ctx, `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the batch never waited on the rule's lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	marked := make(chan error, 1)
	go func() {
		_, err := wtx.Exec(f.ctx, `insert into system_event_rule_due (system_id) values ($1::uuid)`, f.sysID)
		if err == nil {
			err = wtx.Commit(f.ctx)
		}
		marked <- err
	}()
	for what, ch := range map[string]chan error{"the binding write": marked, "the batch": evaluated} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s failed: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
	if n := deadlocks() - before; n != 0 {
		t.Fatalf("the database counted %d deadlocks", n)
	}
}

// A system handed off mid-batch is marked due for its new holder, and that
// mark is written only after the batch has taken its rules' shared locks. A
// binding write holds its rule exclusive and then marks the systems it
// reaches due; a batch that wrote the handed-off system's mark first would
// hold that row while it waited on the rule, and the two would deadlock, the
// binding write failing with nothing to retry it (#3375 review, catalog-5).
func TestASystemBatchMarksAHandedOffSystemAfterItsRuleLocks(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "a-raise", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
	f.report(t, f.projectorN, "signal-state", "absent")
	r, err := f.gw.GetSystemEventRule(f.ctx, "a-raise")
	if err != nil {
		t.Fatal(err)
	}
	std := "classroom-std"
	other, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "room-102", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	// This process holds room-101 only: room-102 was handed off.
	f.gw.ExportSetEvaluationHolder(holding(storage.SystemKey(f.sysID)))
	probe, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close(f.ctx)
	if _, err := probe.Exec(f.ctx, `delete from system_event_rule_due where system_id = $1::uuid`, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := probe.Exec(f.ctx, `insert into system_event_rule_due (system_id) values ($1::uuid)`, f.sysID); err != nil {
		t.Fatal(err)
	}
	deadlocks := func() int64 {
		t.Helper()
		var n int64
		if err := probe.QueryRow(f.ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()

	writer, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close(f.ctx)
	wtx, err := writer.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wtx.Rollback(f.ctx) }()
	if _, err := wtx.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportSystemRuleLockKey(r.ID)); err != nil {
		t.Fatal(err)
	}
	batch := []string{f.sysID, other.ID}
	slices.Sort(batch)
	evaluated := make(chan error, 1)
	go func() { evaluated <- f.gw.ExportEvaluateSystemBatch(f.ctx, batch, time.Now()) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := probe.QueryRow(f.ctx, `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the batch never waited on the rule's lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	marked := make(chan error, 1)
	go func() {
		_, err := wtx.Exec(f.ctx, `insert into system_event_rule_due (system_id) values ($1::uuid)`, other.ID)
		if err == nil {
			err = wtx.Commit(f.ctx)
		}
		marked <- err
	}()
	for what, ch := range map[string]chan error{"the binding write": marked, "the batch": evaluated} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s failed: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
	if n := deadlocks() - before; n != 0 {
		t.Fatalf("the database counted %d deadlocks", n)
	}
	var due bool
	if err := probe.QueryRow(f.ctx, `select exists (select 1 from system_event_rule_due where system_id = $1::uuid)`, other.ID).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if !due {
		t.Fatal("the handed-off system is not due for its new holder")
	}
}
