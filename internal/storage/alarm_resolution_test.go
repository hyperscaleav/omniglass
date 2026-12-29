package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The order of resolution (#3101, ADR-2895): when a root alarm clears, its
// caused alarms are judged again by their own rules. One whose condition
// cleared with the root closes naming it and tells nobody (its raise was
// never told); one still failing once its rule's fire sustain has run since
// the root cleared becomes a root of its own and notifies then.

type resolutionRig struct {
	*corrFixture
	conn *pgx.Conn
	root *storage.Alarm
}

// newResolutionRig is the correlation fixture with a rule on reachability
// (fire sustain 10 s, clear at once) firing on both displays behind a down
// switch, each caused by the switch's outage.
func newResolutionRig(t *testing.T) *resolutionRig {
	t.Helper()
	f := newCorrFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	r := &resolutionRig{corrFixture: f, conn: conn}
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "probe-lost", SampleKey: "endpoint-reachable",
		Fire: criteria("eq", "down"), FireSustain: 10 * time.Second, Clear: ptrCriteria(criteria("eq", "up")), Severity: "high"}, f.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, f.gw, "probe-lost", "display-1", "display-2")
	r.root = f.down(t, "switch-1")
	for _, d := range []string{"display-1", "display-2"} {
		r.probe(t, d, "down")
		r.elapse(t, 12*time.Second)
		r.probe(t, d, "down")
		if a := r.ruleAlarm(t, d); a == nil || a.RootAlarmID != r.root.ID {
			t.Fatalf("%s's probe-lost alarm = %+v, want caused by the switch", d, a)
		}
	}
	return r
}

func (r *resolutionRig) probe(t *testing.T, comp, v string) {
	t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: "endpoint-reachable", Instance: "tcp", Value: v, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}

// downNoSustain has comp stop answering under a rule of its own that waits for
// nothing, and returns its alarm: due for promotion the moment its root clears.
func (r *resolutionRig) downNoSustain(t *testing.T, comp string) *storage.Alarm {
	t.Helper()
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "gone-" + comp, SampleKey: "endpoint-reachable",
		Fire: criteria("eq", "down"), Severity: "high"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "gone-"+comp, comp)
	r.probe(t, comp, "down")
	return r.raisedBy(t, comp, "gone-"+comp)
}

// elapse stands in for server time passing: every pending streak, and the
// switch's clear if it has one, moves back by d.
func (r *resolutionRig) elapse(t *testing.T, d time.Duration) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, `update component_event_rule_state set since = since - make_interval(secs => $1)`, d.Seconds()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update alarm set cleared_at = cleared_at - make_interval(secs => $1) where cleared_at is not null`, d.Seconds()); err != nil {
		t.Fatal(err)
	}
}

func (r *resolutionRig) sweep(t *testing.T) {
	t.Helper()
	if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// ruleAlarm is the probe-lost alarm on comp, the newest, open or not.
func (r *resolutionRig) ruleAlarm(t *testing.T, comp string) *storage.Alarm {
	t.Helper()
	as, err := r.gw.ListAlarms(r.ctx, comp, storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := range as {
		if as[i].RaisedByRule != nil && *as[i].RaisedByRule == "probe-lost" {
			return &as[i]
		}
	}
	return nil
}

func (r *resolutionRig) live(t *testing.T, alarmID, transition string) int {
	t.Helper()
	n := 0
	for _, row := range r.rows(t, alarmID) {
		if row.Transition == transition && row.Status != storage.NotificationSuppressed {
			n++
		}
	}
	return n
}

// The root clears: the display that recovers with it closes naming it and
// tells nobody; the one still down past its rule's sustain since the clear
// is promoted, a root of its own, and notifies once.
func TestARootsClearClosesItsRecoveredCausedAlarmsAndPromotesTheRest(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if err := r.gw.ClearAlarm(r.ctx, "", "switch-1", r.root.ID); err != nil {
		t.Fatal(err)
	}
	r.probe(t, "display-2", "up")
	recovered := r.ruleAlarm(t, "display-2")
	if recovered.Active() {
		t.Fatalf("display-2 read up after the root cleared and stayed open: %+v", recovered)
	}
	if n := r.live(t, recovered.ID, "cleared") + r.live(t, recovered.ID, "raised"); n != 0 {
		t.Errorf("display-2's recovery told %d rows; a caused alarm nobody was told of closes quietly", n)
	}

	// Still down, under its sustain since the root cleared: not yet.
	r.probe(t, "display-1", "down")
	r.sweep(t)
	still := r.ruleAlarm(t, "display-1")
	if !still.Caused() || r.live(t, still.ID, "raised") != 0 {
		t.Fatalf("display-1 under its 10 s sustain since the root cleared = %+v, %d told; want still a caused alarm", still, r.live(t, still.ID, "raised"))
	}
	r.elapse(t, 11*time.Second)
	r.sweep(t)
	promoted := r.ruleAlarm(t, "display-1")
	if promoted.Caused() || promoted.PromotedAt == nil || promoted.RootAlarmID != r.root.ID {
		t.Fatalf("display-1 still down past its sustain since the root cleared = %+v, want promoted, its old root kept", promoted)
	}
	if n := r.live(t, promoted.ID, "raised"); n != 1 {
		t.Errorf("the promoted alarm told %d raised rows, want 1", n)
	}
	if n := auditRows(t, r.dsn, "promote", promoted.ID); n != 0 {
		t.Errorf("the platform's promotion wrote %d audit rows, want none (#3357)", n)
	}
	r.sweep(t)
	if n := r.live(t, promoted.ID, "raised"); n != 1 {
		t.Errorf("a second sweep told the promotion again: %d rows", n)
	}
	// A promoted alarm is a root: its clear is told.
	r.probe(t, "display-1", "up")
	if n := r.live(t, promoted.ID, "cleared"); n != 1 {
		t.Errorf("the promoted alarm's clear told %d rows, want 1", n)
	}
}

// A caused alarm whose rule has no sustain is promoted by the first sweep after
// its root clears.
func TestACausedAlarmWithNoSustainIsPromotedWhenItsRootClears(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	late := r.downNoSustain(t, "decoder-1")
	if a := r.alarm(t, "decoder-1", late.ID); !a.Caused() {
		t.Fatalf("decoder alarm = %+v, want a caused alarm", a)
	}
	r.sweep(t)
	if a := r.alarm(t, "decoder-1", late.ID); !a.Caused() {
		t.Fatalf("decoder alarm promoted while its root is open: %+v", a)
	}
	if err := r.gw.ClearAlarm(r.ctx, "", "switch-1", r.root.ID); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	if a := r.alarm(t, "decoder-1", late.ID); a.Caused() || a.PromotedAt == nil {
		t.Errorf("decoder alarm after its root cleared = %+v, want promoted", a)
	}
}

// A promotion that waits on a clear holding the alarm's row reads the clear
// once it commits: it promotes nothing and tells nothing, so nobody is paged
// raised for an alarm already closed (#3101).
func TestAPromotionWaitingOnAClearPromotesNothing(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	late := r.downNoSustain(t, "decoder-1")
	if err := r.gw.ClearAlarm(r.ctx, "", "switch-1", r.root.ID); err != nil {
		t.Fatal(err)
	}
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(r.ctx, `update alarm set cleared_at = now() where id = $1`, late.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- r.gw.SweepEventRules(r.ctx, time.Now()) }()
	time.Sleep(500 * time.Millisecond)
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a := r.alarm(t, "decoder-1", late.ID); a.PromotedAt != nil {
		t.Errorf("a cleared caused alarm was promoted: %+v", a)
	}
	if n := r.live(t, late.ID, "raised"); n != 0 {
		t.Errorf("a cleared caused alarm was told raised %d times", n)
	}
}

// keepDown holds a display down through five minutes of samples and sweeps,
// the way a real fleet would.
func (r *resolutionRig) keepDown(t *testing.T, comp string) {
	t.Helper()
	for i := 0; i < 5; i++ {
		r.probe(t, comp, "down")
		r.elapse(t, time.Minute)
		r.sweep(t)
	}
}

// The root's component is deleted (#3663): nothing explains the display's
// alarm any more, so once it is still failing it is told, once.
func TestACausedAlarmWhoseRootsComponentIsDeletedIsToldOnce(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if err := r.gw.DeleteComponent(r.ctx, "", "switch-1", r.all, r.all, storage.Edits{Components: r.all, Systems: r.all}); err != nil {
		t.Fatal(err)
	}
	r.keepDown(t, "display-1")
	a := r.ruleAlarm(t, "display-1")
	if !a.Active() || a.Caused() || a.PromotedAt == nil {
		t.Fatalf("display-1 after its root's component was deleted = %+v, want open and promoted", a)
	}
	if n := r.live(t, a.ID, "raised"); n != 1 {
		t.Errorf("the alarm was told %d times, want 1", n)
	}
	r.keepDown(t, "display-1")
	if n := r.live(t, a.ID, "raised"); n != 1 {
		t.Errorf("more sweeps told it again: %d rows", n)
	}
}

// The relationship to the root is removed while the root is still open
// (#3663): the root no longer explains the display, so it is told once.
func TestACausedAlarmWhoseRelationshipIsRemovedIsToldOnce(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if err := storagetest.Disconnect(r.ctx, r.gw, "", "display-1", connection.KindNetworkLink, "switch-1", r.all); err != nil {
		t.Fatal(err)
	}
	r.keepDown(t, "display-1")
	a := r.ruleAlarm(t, "display-1")
	if !a.Active() || a.Caused() || a.PromotedAt == nil {
		t.Fatalf("display-1 after its relationship was removed = %+v, want open and promoted", a)
	}
	if n := r.live(t, a.ID, "raised"); n != 1 {
		t.Errorf("the alarm was told %d times, want 1", n)
	}
	r.keepDown(t, "display-1")
	if n := r.live(t, a.ID, "raised"); n != 1 {
		t.Errorf("more sweeps told it again: %d rows", n)
	}
	// display-2 still sits behind the open switch alarm: it stays quiet.
	if b := r.ruleAlarm(t, "display-2"); !b.Caused() || r.live(t, b.ID, "raised") != 0 {
		t.Errorf("display-2 = %+v, want still a quiet caused alarm", b)
	}
}

// A relationship above another caused alarm is removed: the display is told
// once, and the speaker behind it stays quiet under the display's alarm, which
// now explains it as a root.
func TestACausedAlarmBehindAPromotedOneStaysQuiet(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "speaker-1", storagetest.Link{Upstream: "display-1", Kind: connection.KindNetworkLink}, r.all); err != nil {
		t.Fatal(err)
	}
	behind := r.down(t, "speaker-1")
	if err := storagetest.Disconnect(r.ctx, r.gw, "", "display-1", connection.KindNetworkLink, "switch-1", r.all); err != nil {
		t.Fatal(err)
	}
	r.keepDown(t, "display-1")
	d := r.ruleAlarm(t, "display-1")
	if d.Caused() || d.PromotedAt == nil || r.live(t, d.ID, "raised") != 1 {
		t.Fatalf("display-1 = %+v, told %d; want promoted and told once", d, r.live(t, d.ID, "raised"))
	}
	if a := r.alarm(t, "speaker-1", behind.ID); !a.Caused() || a.RootAlarmID != d.ID || r.live(t, behind.ID, "raised") != 0 {
		t.Errorf("speaker alarm = %+v, told %d; want a quiet caused alarm under display-1's alarm", a, r.live(t, behind.ID, "raised"))
	}
}

// Another open alarm still explains the display: it moves under that one
// and nobody is told.
func TestACausedAlarmWhoseRelationshipIsRemovedMovesToAnotherRoot(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "display-1", storagetest.Link{Upstream: "server-1", Kind: connection.KindNetworkLink}, r.all); err != nil {
		t.Fatal(err)
	}
	other := r.down(t, "server-1")
	if err := storagetest.Disconnect(r.ctx, r.gw, "", "display-1", connection.KindNetworkLink, "switch-1", r.all); err != nil {
		t.Fatal(err)
	}
	r.keepDown(t, "display-1")
	a := r.ruleAlarm(t, "display-1")
	if a.RootAlarmID != other.ID || !a.Caused() {
		t.Fatalf("display-1 = %+v, want caused by the server's alarm %s", a, other.ID)
	}
	if n := r.live(t, a.ID, "raised"); n != 0 {
		t.Errorf("a re-rooted alarm was told %d times, want 0", n)
	}
}

// An alarm that is closing when it loses its root tells nobody.
func TestACausedAlarmThatClearsAfterItsRootIsGoneTellsNobody(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if err := r.gw.DeleteComponent(r.ctx, "", "switch-1", r.all, r.all, storage.Edits{Components: r.all, Systems: r.all}); err != nil {
		t.Fatal(err)
	}
	r.probe(t, "display-1", "up")
	a := r.ruleAlarm(t, "display-1")
	if a.Active() {
		t.Fatalf("display-1 read up and stayed open: %+v", a)
	}
	r.sweep(t)
	if n := r.live(t, a.ID, "raised") + r.live(t, a.ID, "cleared"); n != 0 {
		t.Errorf("a closed caused alarm told %d rows, want 0", n)
	}
	if b := r.ruleAlarm(t, "display-1"); b.PromotedAt != nil {
		t.Errorf("a closed alarm was promoted: %+v", b)
	}
}

// An alarm that never had a root is not made a root, and its raise is
// told once however many relationships are removed around it.
func TestAnAlarmThatNeverHadARootIsNotToldAgainWhenARelationshipIsRemoved(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	own := r.raise(t, "amp-1", "high", "no-power")
	if a := r.alarm(t, "amp-1", own.ID); a.RootAlarmID != "" {
		t.Fatalf("amp alarm = %+v, want no root", a)
	}
	before := r.live(t, own.ID, "raised")
	if err := storagetest.Disconnect(r.ctx, r.gw, "", "display-1", connection.KindNetworkLink, "switch-1", r.all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.DeleteComponent(r.ctx, "", "server-1", r.all, r.all, storage.Edits{Components: r.all, Systems: r.all}); err != nil {
		t.Fatal(err)
	}
	r.keepDown(t, "display-1")
	a := r.alarm(t, "amp-1", own.ID)
	if a.PromotedAt != nil || r.live(t, own.ID, "raised") != before {
		t.Errorf("amp alarm = %+v, told %d (was %d); want untouched", a, r.live(t, own.ID, "raised"), before)
	}
}

// Two servers sweeping at the same moment tell a lost-root alarm once.
func TestTwoSweepsTellALostRootAlarmOnce(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if err := storagetest.Disconnect(r.ctx, r.gw, "", "display-1", connection.KindNetworkLink, "switch-1", r.all); err != nil {
		t.Fatal(err)
	}
	r.probe(t, "display-1", "down")
	done := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() { done <- r.gw.SweepEventRules(r.ctx, time.Now()) }()
	}
	for i := 0; i < 4; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	a := r.ruleAlarm(t, "display-1")
	if a.PromotedAt == nil || r.live(t, a.ID, "raised") != 1 {
		t.Errorf("display-1 = %+v, told %d; want promoted and told once", a, r.live(t, a.ID, "raised"))
	}
}

// An alarm can be written quiet from a relationship that is removed before
// the alarm commits (#3708): a sweep that runs in between cannot see it. The
// relationship stays marked until every transaction that was open then has
// ended, so a later sweep still finds the alarm and tells it.
func TestAnAlarmCommittedAfterItsRelationshipWasSweptIsStillTold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		removalFirst bool // the removal's transaction opens before the alarm's
	}{{"the alarm's write began first", false}, {"the removal began first", true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newResolutionRig(t)
			other, err := pgx.Connect(r.ctx, r.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close(r.ctx)
			begin := func(conn *pgx.Conn) pgx.Tx {
				t.Helper()
				tx, err := conn.Begin(r.ctx)
				if err != nil {
					t.Fatal(err)
				}
				return tx
			}
			removal, alarm := begin(other), begin(r.conn)
			var late string
			steps := []func() error{
				func() error {
					return alarm.QueryRow(r.ctx, `insert into alarm (owner_kind, component_id, severity, message, dedup_key, root_alarm_id)
						select 'component', d.dependent_component_id, 'high', 'no picture', 'late', $1::uuid from connection_edge d
						where d.dependent_component_id = $2::uuid and d.provider_component_id = $3::uuid returning id::text`,
						r.root.ID, r.comps["display-1"], r.comps["switch-1"]).Scan(&late)
				},
				func() error {
					_, err := removal.Exec(r.ctx, `delete from connection_relationship where to_component_id = $1::uuid and from_component_id = $2::uuid`,
						r.comps["display-1"], r.comps["switch-1"])
					return err
				},
			}
			if tc.removalFirst {
				steps[0], steps[1] = steps[1], steps[0]
			}
			for _, step := range append(steps, func() error { return removal.Commit(r.ctx) }) {
				if err := step(); err != nil {
					t.Fatal(err)
				}
			}
			r.sweep(t)
			r.sweep(t)
			if err := alarm.Commit(r.ctx); err != nil {
				t.Fatal(err)
			}
			// Postgres counts the open transactions of the whole server, other
			// tests' databases included, so the last check can be a few sweeps off.
			marks := 1
			for deadline := time.Now().Add(time.Minute); marks > 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				r.sweep(t)
				if err := r.conn.QueryRow(r.ctx, `select count(*) from alarm_root_recheck_due`).Scan(&marks); err != nil {
					t.Fatal(err)
				}
			}
			if marks != 0 {
				t.Errorf("%d marks left a minute after the last write ended, want none", marks)
			}
			if a := r.alarm(t, "display-1", late); a.PromotedAt == nil || r.live(t, late, "raised") != 1 {
				t.Errorf("the late alarm = %+v, told %d; want promoted and told once", a, r.live(t, late, "raised"))
			}
		})
	}
}

// A recheck waits on no alarm (#3708): one whose row another transaction
// holds is passed over, and checked again by a later sweep.
func TestARecheckPassesOverAHeldAlarmAndComesBack(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if err := storagetest.Disconnect(r.ctx, r.gw, "", "display-1", connection.KindNetworkLink, "switch-1", r.all); err != nil {
		t.Fatal(err)
	}
	id := r.ruleAlarm(t, "display-1").ID
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(r.ctx) }()
	if _, err := tx.Exec(r.ctx, `select 1 from alarm where id = $1::uuid for update`, id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
	defer cancel()
	for range 3 {
		if err := r.gw.ExportRecheckRoots(ctx); err != nil {
			t.Fatalf("a recheck while the alarm is held: %v", err)
		}
	}
	if err := tx.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.keepDown(t, "display-1")
	if a := r.ruleAlarm(t, "display-1"); a.PromotedAt == nil || r.live(t, a.ID, "raised") != 1 {
		t.Errorf("display-1 = %+v, told %d; want promoted and told once", a, r.live(t, a.ID, "raised"))
	}
}

// A relationship removed before the upgrade left its alarm quiet with no
// mark (#3708). The upgrade marks every quiet alarm's component once: the
// stranded one is told, and one its root still explains stays quiet.
func TestTheUpgradeTellsAnAlarmStrandedBeforeIt(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if err := migrate.RollbackBelow(r.dsn, "20261216131147"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `delete from component_dependency where component_id = $1::uuid and upstream_id = $2::uuid`,
		r.comps["display-1"], r.comps["switch-1"]); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Run(r.dsn); err != nil {
		t.Fatal(err)
	}
	// A server writes the correlation rules as it starts, before it sweeps.
	if err := seed.Run(r.ctx, r.gw); err != nil {
		t.Fatal(err)
	}
	r.keepDown(t, "display-1")
	if a := r.ruleAlarm(t, "display-1"); a.PromotedAt == nil || r.live(t, a.ID, "raised") != 1 {
		t.Errorf("the stranded alarm = %+v, told %d; want promoted and told once", a, r.live(t, a.ID, "raised"))
	}
	if a := r.ruleAlarm(t, "display-2"); a.PromotedAt != nil || !a.Caused() {
		t.Errorf("display-2, still below its root, = %+v; want quiet", a)
	}
}
