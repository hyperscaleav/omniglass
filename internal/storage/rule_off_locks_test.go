package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// heldRule is a customer rule holding an alarm on every component of a fleet,
// on a Postgres with the settings it ships with, and a notification due for
// each alarm that clears.
type heldRule struct {
	ctx   context.Context
	gw    *storage.PG
	dsn   string
	conn  *pgx.Conn
	all   scope.Set
	id    string
	actor string
}

const heldRuleName = "fleet-wide"

func newHeldRule(t *testing.T, components int) *heldRule {
	t.Helper()
	ctx := context.Background()
	h := &heldRule{ctx: ctx, dsn: storagetest.NewStockDSN(t), all: scope.Set{All: true}}
	var err error
	if h.gw, err = storage.NewPG(ctx, h.dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.gw.Close)
	if err := seed.Run(ctx, h.gw); err != nil {
		t.Fatal(err)
	}
	if h.conn, err = pgx.Connect(ctx, h.dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.conn.Close(ctx) })
	if _, err := h.gw.CreateNotificationTarget(ctx, "", storage.NotificationTargetSpec{Name: "desk", Kind: storage.ChannelWebhook, URL: "https://hooks.example.com/desk"}, h.all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.gw.CreateActionRule(ctx, "", storage.ActionRuleSpec{Name: "tell-the-desk", On: []string{"cleared"}, Targets: []string{"desk"}}, h.all); err != nil {
		t.Fatal(err)
	}
	h.actor = h.one(t, `insert into users (kind) values ('machine') returning id::text`)
	h.exec(t, `insert into component (name, product_id) select 'part-' || n, (select id from product where name = 'generic-device') from generate_series(1, $1::int) n`, components)
	h.id = h.holds(t, heldRuleName)
	h.exec(t, `analyze`)
	return h
}

// holds makes one more rule with an alarm open on every component.
func (h *heldRule) holds(t *testing.T, name string) string {
	t.Helper()
	id := h.one(t, `insert into component_event_rule (name, namespace, label, sample_key, sample_lane, fire_criteria, clear_criteria, severity, message, enabled, official,
			fire_event_type_id, clear_event_type_id)
		select $1, 'local', 'Fleet wide', sample_key, sample_lane, fire_criteria, clear_criteria, 'high', 'down', true, false, fire_event_type_id, clear_event_type_id
		from component_event_rule where name = 'reachability-lost' returning id::text`, name)
	h.exec(t, `insert into component_event_rule_binding (rule_id, product_id) select $1::uuid, id from product where name = 'generic-device'`, id)
	h.exec(t, `insert into component_event_rule_firing (rule_id, component_id, instance, since) select $1::uuid, id, '', now() from component where name like 'part-%'`, id)
	h.exec(t, `insert into alarm (owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id)
		select 'component', id, 'high', 'down', 'rule:' || $1::text, $1::text::uuid from component where name like 'part-%'`, id)
	return id
}

func (h *heldRule) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := h.conn.Exec(h.ctx, sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (h *heldRule) one(t *testing.T, sql string, args ...any) (s string) {
	t.Helper()
	if err := h.conn.QueryRow(h.ctx, sql, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return s
}

func (h *heldRule) turnOff(actor string) error {
	off := false
	_, err := h.gw.UpdateEventRule(h.ctx, actor, heldRuleName, storage.EventRulePatch{Enabled: &off}, h.all)
	return err
}

// letGo checks every alarm ended once: its clear event, its notification and,
// for a person's write, its audit row.
func (h *heldRule) letGo(t *testing.T, want, audits string) {
	t.Helper()
	for _, c := range []struct{ what, sql, want string }{
		{"alarms open", `select count(*)::text from alarm where cleared_at is null`, "0"},
		{"alarms cleared", `select count(*)::text from alarm where cleared_at is not null`, want},
		{"firings left", `select count(*)::text from component_event_rule_firing f join component c on c.id = f.component_id where c.name like 'part-%'`, "0"},
		{"clear events", `select count(*)::text from event where source_rule = '` + heldRuleName + `'`, want},
		{"notifications", `select count(*)::text from notification`, want},
		{"alarms notified", `select count(distinct alarm_id)::text from notification`, want},
		{"audit rows of alarms", `select count(*)::text from audit_log where resource = 'alarm'`, audits},
	} {
		if got := h.one(t, c.sql); got != c.want {
			t.Errorf("%s = %s, want %s", c.what, got, c.want)
		}
	}
}

// A rule that holds an alarm on every component of a large fleet can be
// turned off (#3701). One lock for each alarm fills Postgres's lock table, and
// the write fails each time it is tried.
func TestARuleHoldingAFleetOfAlarmsTurnsOff(t *testing.T) {
	t.Parallel()
	h := newHeldRule(t, 16000)
	at := time.Now()
	if err := h.turnOff(h.actor); err != nil {
		t.Fatalf("a rule holding 16,000 alarms, after %s: %v", time.Since(at).Round(time.Millisecond), err)
	}
	t.Logf("took %s", time.Since(at).Round(time.Millisecond))
	h.letGo(t, "16000", "16000")
}

// However a rule lets go of its alarms, the write takes a few locks and not
// some for each alarm (#3701). The count is read while the write waits for its
// last row, the audit of the rule itself, with everything it locks still held.
func TestLettingGoOfManyAlarmsTakesAFewLocks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		what string
		do   func(h *heldRule, binding string) error
	}{
		{"turned off", func(h *heldRule, _ string) error { return h.turnOff("") }},
		{"deleted", func(h *heldRule, _ string) error { return h.gw.DeleteEventRule(h.ctx, "", heldRuleName, h.all) }},
		{"its binding turned off", func(h *heldRule, binding string) error {
			var patch storage.EventRuleBindingPatch
			off := false
			patch.Enabled.Set, patch.Enabled.Value = true, &off
			_, err := h.gw.UpdateEventRuleBinding(h.ctx, "", heldRuleName, binding, patch, h.all, h.all)
			return err
		}},
	} {
		t.Run(tc.what, func(t *testing.T) {
			h := newHeldRule(t, 1200)
			binding := h.one(t, `select id::text from component_event_rule_binding where rule_id = $1::uuid`, h.id)
			audits := h.one(t, `select count(*)::text from audit_log where resource = 'alarm'`)
			other, err := pgx.Connect(h.ctx, h.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close(h.ctx)
			hold, err := other.Begin(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := hold.Exec(h.ctx, `lock table audit_log in exclusive mode`); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- tc.do(h, binding) }()
			deadline := time.Now().Add(time.Minute)
			for h.one(t, `select count(*)::text from pg_locks where relation = 'audit_log'::regclass and not granted`) == "0" {
				select {
				case err := <-done:
					t.Fatalf("the write ended before its audit row: %v", err)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("the write never reached its audit row")
				}
				time.Sleep(20 * time.Millisecond)
			}
			var locks int
			if err := h.conn.QueryRow(h.ctx, `select count(*) from pg_locks where locktype = 'advisory'`).Scan(&locks); err != nil {
				t.Fatal(err)
			}
			if locks > 10 {
				t.Errorf("letting go of 1,200 alarms holds %d advisory locks, want a few", locks)
			}
			if err := hold.Rollback(h.ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			h.letGo(t, "1200", audits)
		})
	}
}

// A snooze and a write announcing a great many alarms wait for each other
// (#3701): the write takes one lock for all of their snoozes, and a snooze
// taken while it is in flight must not commit under it.
func TestASnoozeWaitsForAWriteAnnouncingManyAlarms(t *testing.T) {
	t.Parallel()
	h := newHeldRule(t, 1200)
	other, err := pgx.Connect(h.ctx, h.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(h.ctx)
	hold, err := other.Begin(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hold.Exec(h.ctx, `select pg_advisory_xact_lock_shared(hashtextextended('alarm-snoozes', 0))`); err != nil {
		t.Fatal(err)
	}
	alarm := h.one(t, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = 'part-1'`)
	done := make(chan error, 1)
	go func() {
		_, err := h.gw.SnoozeAlarm(h.ctx, "", "part-1", alarm, time.Hour)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the snooze did not wait: %v", err)
	case <-time.After(700 * time.Millisecond):
	}
	if err := hold.Rollback(h.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := h.turnOff(""); err != nil {
		t.Fatal(err)
	}
	if got := h.one(t, `select string_agg(c.name, ', ') from notification n join alarm a on a.id = n.alarm_id join component c on c.id = a.component_id where n.status = 'suppressed'`); got != "part-1" {
		t.Errorf("suppressed for %q, want the snoozed alarm alone", got)
	}
}

// Two rules holding alarms on the same components are turned off at the same
// time (#3701): neither write waits on the other for good, and each ends its own.
func TestTwoRulesLetGoOfOneFleetAtOnce(t *testing.T) {
	t.Parallel()
	h := newHeldRule(t, 1200)
	h.holds(t, "fleet-wide-too")
	off := false
	done := make(chan error, 2)
	for _, name := range []string{heldRuleName, "fleet-wide-too"} {
		go func() {
			_, err := h.gw.UpdateEventRule(h.ctx, "", name, storage.EventRulePatch{Enabled: &off}, h.all)
			done <- err
		}()
	}
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(2 * time.Minute):
			t.Fatal("the two writes never finished")
		}
	}
	for what, c := range map[string]struct{ sql, want string }{
		"alarms open":   {`select count(*)::text from alarm where cleared_at is null`, "0"},
		"clear events":  {`select count(*)::text from event where source_rule like 'fleet-wide%'`, "2400"},
		"notifications": {`select count(distinct alarm_id)::text || ' of ' || count(*)::text from notification`, "2400 of 2400"},
		"deadlocks":     {`select deadlocks::text from pg_stat_database where datname = current_database()`, "0"},
	} {
		if got := h.one(t, c.sql); got != c.want {
			t.Errorf("%s = %s, want %s", what, got, c.want)
		}
	}
}
