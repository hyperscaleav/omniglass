package storage_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A batch of alarm transitions queues exactly the rows the same transitions
// queue one at a time (#3447): each rule's when, a platform-only rule, a
// personal rule held to its owner's scope and permission, a snoozed alarm, a
// consequence of an open root, a member opted out of a group, a person named
// twice told once a channel, and each person kept to what they may read.
func TestABatchQueuesTheRowsOneAtATimeDoes(t *testing.T) {
	t.Parallel()
	f := newPeopleFixture(t)
	alice, bob, root := f.ids["alice"], f.ids["bob"], f.ids["root"]
	for _, spec := range []storage.NotificationTargetSpec{
		{Name: "on-call-page", Kind: storage.TargetUserGroup, UserGroup: "on-call", Channels: []string{storage.DeliveryInbox}},
		{Name: "alice-direct", Kind: storage.TargetUser, User: "alice", Channels: []string{storage.DeliveryInbox}},
		{Name: "ops-chat", Kind: storage.ChannelWebhook, URL: "https://hooks.example.com/ops"},
	} {
		if _, err := f.gw.CreateNotificationTarget(f.ctx, "", spec, f.all, storage.SecretUse{}, bindAll); err != nil {
			t.Fatal(err)
		}
	}
	for _, spec := range []storage.ActionRuleSpec{
		{Name: "page-on-call", On: []string{"raised", "cleared"}, When: "severity_rank >= 40", OptOutAllowed: true,
			Targets: []string{"alice-direct", "on-call-page", "ops-chat"}},
		{Name: "warn-chat", On: []string{"raised", "cleared"}, When: "severity_rank < 40", Targets: []string{"ops-chat"}},
		{Name: "platform-chat", On: []string{"raised", "cleared"}, When: "platform", Targets: []string{"ops-chat"}},
	} {
		if _, err := f.gw.CreateActionRule(f.ctx, "", spec, f.all); err != nil {
			t.Fatal(err)
		}
	}
	// bob opts out of the group page; alice opts out too, but is named directly.
	for _, u := range []string{alice, bob} {
		if _, err := f.gw.SetRuleOptOut(f.ctx, u, u, "page-on-call", true); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []string{alice, bob} {
		if _, err := f.gw.CreatePersonalRule(f.ctx, u, u, storage.PersonalRuleSpec{Name: "mine", On: []string{"raised", "cleared"},
			Channels: []string{storage.DeliveryInbox}}); err != nil && !strings.Contains(err.Error(), "permission") {
			t.Fatal(err)
		}
	}
	type raised struct{ comp, sev, key string }
	var owners, alarms []string
	ids := map[string]string{}
	for _, r := range []raised{{"display-1", "high", "a"}, {"display-2", "high", "b"}, {"display-2", "warning", "c"},
		{"display-1", "high", "snoozed"}, {"display-2", "disaster", "consequence"}} {
		a, err := f.gw.RaiseAlarm(f.ctx, "", r.comp, storage.AlarmSpec{Severity: r.sev, Message: "fault " + r.key, DedupKey: r.key})
		if err != nil {
			t.Fatal(err)
		}
		owners, alarms = append(owners, f.comps[r.comp]), append(alarms, a.ID)
		ids[r.key] = a.ID
	}
	if _, err := f.gw.SnoozeAlarm(f.ctx, root, "display-1", ids["snoozed"], time.Hour); err != nil {
		t.Fatal(err)
	}
	execDirect(t, f.ctx, f.dsn, `update alarm set root_alarm_id = '`+ids["b"]+`' where id = '`+ids["consequence"]+`'`)
	for _, transition := range []string{"raised", "cleared"} {
		batch, single, err := f.gw.ExportQueueBothWays(f.ctx, "component", transition, owners, alarms)
		if err != nil {
			t.Fatal(err)
		}
		if len(single) == 0 {
			t.Fatalf("%s: the alarms queued nothing one at a time; the fixture tests nothing", transition)
		}
		if strings.Join(batch, "\n") != strings.Join(single, "\n") {
			t.Fatalf("%s: the batch queued\n%s\n\none at a time queued\n%s", transition, strings.Join(batch, "\n"), strings.Join(single, "\n"))
		}
		var suppressed, inbox int
		for _, l := range single {
			if strings.Contains(l, "|suppressed|") {
				suppressed++
			}
			if strings.Contains(l, "|inbox|") {
				inbox++
			}
		}
		if transition == "raised" && (suppressed == 0 || inbox == 0) {
			t.Fatalf("raised: %d suppressed and %d inbox rows; the fixture does not reach the snooze, the root or a person:\n%s", suppressed, inbox, strings.Join(single, "\n"))
		}
	}
}

// outboxCounter counts the statements the notification lane issues.
type outboxCounter struct {
	mu sync.Mutex
	n  int
}

func (c *outboxCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if storage.OutboxWriteOf(ctx) {
		c.mu.Lock()
		c.n++
		c.mu.Unlock()
	}
	return ctx
}

func (c *outboxCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (c *outboxCounter) take() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.n
	c.n = 0
	return n
}

// A batch's notifications cost a fixed handful of statements, not a handful an
// alarm (#3447): the tick raising ten alarms and the tick raising eighty, with
// a rule paging a webhook and a group on every raise, queue theirs in about
// the same number of statements.
func TestABatchQueuesItsNotificationsInAFixedHandfulOfStatements(t *testing.T) {
	t.Parallel()
	run := func(systems int) int {
		bf := newRuleBenchFull(t, systems, 0, false)
		all := scope.Set{All: true}
		if _, err := bf.gw.CreateNotificationTarget(bf.ctx, "", storage.NotificationTargetSpec{Name: "ops-chat", Kind: storage.ChannelWebhook,
			URL: "https://hooks.example.com/ops"}, all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
			t.Fatal(err)
		}
		if _, err := bf.gw.CreateActionRule(bf.ctx, "", storage.ActionRuleSpec{Name: "page-all", On: []string{"raised"}, Targets: []string{"ops-chat"}}, all); err != nil {
			t.Fatal(err)
		}
		c := &outboxCounter{}
		cg, err := storage.NewPG(bf.ctx, bf.dsn, storage.WithQueryTracer(c))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cg.Close)
		pl := storage.NewPipeline(cg, storage.PipelineOptions{})
		for range 3 {
			if err := pl.SystemTick(bf.ctx); err != nil {
				t.Fatal(err)
			}
		}
		var evs []storage.PropertySampleWrite
		for _, p := range bf.projectors {
			evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: p, Key: "signal-state", Value: "absent", TS: time.Now().UTC()})
		}
		if err := cg.InsertPropertySamples(bf.ctx, storage.PushWriter(), evs); err != nil {
			t.Fatal(err)
		}
		c.take()
		if err := pl.SystemTick(bf.ctx); err != nil {
			t.Fatal(err)
		}
		n := c.take()
		var queued int
		conn, err := pgx.Connect(bf.ctx, bf.dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(bf.ctx) }()
		if err := conn.QueryRow(bf.ctx, `select count(*) from notification where rule_name = 'page-all'`).Scan(&queued); err != nil {
			t.Fatal(err)
		}
		if queued != systems*2 {
			t.Fatalf("%d notifications queued for %d raises", queued, systems*2)
		}
		return n
	}
	few, many := run(5), run(40)
	t.Logf("%d statements queue 10 raises' notifications, %d queue 80", few, many)
	if many > few+5 {
		t.Fatalf("%d statements queue 80 raises' notifications against %d for 10: a handful an alarm, want a fixed handful a batch", many, few)
	}
}
