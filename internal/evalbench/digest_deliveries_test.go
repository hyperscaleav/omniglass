package evalbench

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// digestRig is a migrated database with two components and the raises a test
// tells of their alarms.
type digestRig struct {
	t    *testing.T
	ctx  context.Context
	gw   *storage.PG
	conn *pgx.Conn
}

func newDigestRig(t *testing.T) *digestRig {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	r := &digestRig{t: t, ctx: ctx, gw: gw, conn: conn}
	all := scope.Set{All: true}
	prod := storagetest.MintProduct(t, ctx, gw, "projector").Name
	for _, name := range []string{"pdu-1", "proj-1"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name, ProductName: &prod}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r *digestRig) exec(sql string, args ...any) {
	r.t.Helper()
	if _, err := r.conn.Exec(r.ctx, sql, args...); err != nil {
		r.t.Fatal(err)
	}
}

func (r *digestRig) alarm(component, key string) string {
	r.t.Helper()
	a, err := r.gw.RaiseAlarm(r.ctx, "", component, storage.AlarmSpec{Severity: "high", Message: key, DedupKey: key})
	if err != nil {
		r.t.Fatal(err)
	}
	return a.ID
}

// notice is one raised notification of an alarm to a target.
type notice struct{ alarm, target, status string }

// digest is the digest with these notices written and no others.
func (r *digestRig) digest(ns ...notice) Digest {
	r.t.Helper()
	r.exec(`delete from notification`)
	for _, n := range ns {
		r.exec(`insert into notification (alarm_id, component_id, transition, rule_name, type_name, target_name, status)
			select a.id, a.component_id, 'raised', 'page-everyone', 'alarm', $2, $3 from alarm a where a.id = $1::uuid`, n.alarm, n.target, n.status)
	}
	d, err := readDigest(r.ctx, r.conn)
	if err != nil {
		r.t.Fatal(err)
	}
	return d
}

// Whether an alarm is told a second time, when it is promoted after its root
// clears, depends on when the evaluator's ticks fell, so telling one alarm
// twice leaves the same digest. An alarm or a target never told still
// differs, even where a second telling of another makes up the row count.
func TestDigestCountsTheAlarmsToldNotTheTimesTheyWereTold(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	lamp, fan := r.alarm("proj-1", "lamp"), r.alarm("proj-1", "fan")
	sent := func(alarm, target string) notice { return notice{alarm, target, "sent"} }
	want := r.digest(sent(lamp, "ops"), sent(fan, "ops")).SHA256
	if got := r.digest(sent(lamp, "ops"), sent(lamp, "ops"), sent(fan, "ops")).SHA256; got != want {
		t.Errorf("one alarm told twice hashed %s, want %s: the same alarms were told", got, want)
	}
	if r.digest(sent(lamp, "ops")).SHA256 == want {
		t.Error("an alarm never told hashed the same as one that was")
	}
	if r.digest(sent(lamp, "ops"), sent(lamp, "ops")).SHA256 == want {
		t.Error("an alarm never told, beside another told twice, hashed the same as both told")
	}
	if r.digest(sent(lamp, "ops"), sent(fan, "desk")).SHA256 == want {
		t.Error("a notice sent to the wrong target hashed the same as the right one")
	}
	both := r.digest(sent(lamp, "ops"), sent(lamp, "desk"), sent(fan, "ops"), sent(fan, "desk")).SHA256
	if r.digest(sent(lamp, "ops"), sent(lamp, "desk"), sent(fan, "ops")).SHA256 == both {
		t.Error("a target never told of an alarm hashed the same as one that was")
	}
}

// An alarm whose root cleared is told when it is promoted. A build that never
// promotes it leaves its raise suppressed, which the untold section holds. An
// alarm still under its root, one whose root has only just cleared and one
// that cleared were rightly told nothing, or may yet be told, so they hash as
// told ones do.
func TestDigestHoldsAnAlarmNeverPromoted(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	root, proj := r.alarm("pdu-1", "down"), r.alarm("proj-1", "down")
	r.exec(`update alarm set root_alarm_id = $2::uuid where id = $1::uuid`, proj, root)
	pdu := notice{root, "ops", "sent"}
	held, told := notice{proj, "ops", "suppressed"}, notice{proj, "ops", "sent"}

	under := r.digest(pdu, held)
	if n := under.Rows["untold"]; n != 0 {
		t.Errorf("a consequence of an open root: %d untold, want none", n)
	}
	// The root clears: a tick may or may not have promoted the alarm yet.
	r.exec(`update alarm set cleared_at = now() where id = $1::uuid`, root)
	waiting := r.digest(pdu, held)
	r.exec(`update alarm set promoted_at = now() where id = $1::uuid`, proj)
	promoted := r.digest(pdu, held, told)
	if waiting.SHA256 != promoted.SHA256 || promoted.Rows["untold"] != 0 {
		t.Errorf("an alarm promoted and told hashed %+v, one about to be %+v, want the same", promoted, waiting)
	}
	// Promoted but told nobody.
	if d := r.digest(pdu, held); d.SHA256 == promoted.SHA256 || d.Rows["untold"] != 1 {
		t.Errorf("an alarm promoted and never told: %d untold, want 1 and another hash", d.Rows["untold"])
	}
	// Never promoted: the root cleared an hour ago.
	r.exec(`update alarm set promoted_at = null where id = $1::uuid`, proj)
	r.exec(`update alarm set cleared_at = now() - interval '1 hour', raised_at = now() - interval '2 hours' where id = $1::uuid`, root)
	if d := r.digest(pdu, held); d.SHA256 == promoted.SHA256 || d.Rows["untold"] != 1 {
		t.Errorf("an alarm never promoted: %d untold, want 1 and another hash", d.Rows["untold"])
	}
	// Told one target and not the other.
	r.exec(`update alarm set promoted_at = now() where id = $1::uuid`, proj)
	if d := r.digest(pdu, held, told, notice{proj, "desk", "suppressed"}); d.Rows["untold"] != 1 {
		t.Errorf("one of two targets told: %d untold, want 1", d.Rows["untold"])
	}
	// Cleared before it was told: sent or suppressed is timing (#3100).
	r.exec(`update alarm set cleared_at = now() where id = $1::uuid`, proj)
	if a, b := r.digest(pdu, held), r.digest(pdu, told); a.SHA256 != b.SHA256 {
		t.Error("a cleared alarm's raise hashed apart sent and suppressed")
	}
}

// A system alarm is untold on the same terms: its rule's longest fire sustain
// has run since its root cleared, and its rule holds no clear.
func TestDigestHoldsASystemAlarmNeverPromoted(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	all := scope.Set{All: true}
	sys, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "room-101"}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	root := r.alarm("proj-1", "down")
	r.exec(`update alarm set cleared_at = now() - interval '5 minutes', raised_at = now() - interval '1 hour' where id = $1::uuid`, root)
	r.exec(`insert into alarm (owner_kind, system_id, severity, message, dedup_key, system_event_rule_id, root_alarm_id)
		select 'system', $1::uuid, 'high', 'out', 'standard-rule:' || id::text || ':slot:projection', id, $2::uuid
		from system_event_rule where name = 'slot-outage'`, sys.ID, root)
	untold := func(what string, want int) {
		t.Helper()
		r.exec(`delete from notification`)
		r.exec(`insert into notification (alarm_id, system_id, transition, rule_name, type_name, target_name, status)
			select id, system_id, 'raised', 'page-everyone', 'alarm', 'ops', 'suppressed' from alarm where system_id is not null`)
		d, err := readDigest(r.ctx, r.conn)
		if err != nil {
			t.Fatal(err)
		}
		if d.Rows["untold"] != want {
			t.Errorf("%s: %d untold, want %d", what, d.Rows["untold"], want)
		}
	}
	untold("its root cleared five minutes ago", 1)
	r.exec(`insert into system_event_rule_state (rule_id, system_id, identity, pending, since)
		select system_event_rule_id, system_id, 'slot:projection', 'clear', now() from alarm where system_id is not null`)
	untold("its rule holds its clear", 0)
	r.exec(`delete from system_event_rule_state`)
	r.exec(`update system_event_rule_binding set fire_sustain = interval '10 minutes' where rule_id = (select id from system_event_rule where name = 'slot-outage')`)
	untold("the sustain its binding sets has not run", 0)
}
