package storage_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// A caused alarm is held back only from people who can open its cause (#4510):
// someone who cannot is told about their own component or system, with the
// cause's name as plain text. Targets that are not people are held back as
// before.

// switched is the people fixture with display-2 reached through switch-1, which
// bob, who reads display-2 alone, cannot open. A webhook is paged beside the
// group.
func switched(t *testing.T, channel string) *peopleFixture {
	t.Helper()
	f := newPeopleFixture(t)
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "switch-1"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(f.ctx, f.gw, "", "display-2", storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink}, f.all); err != nil {
		t.Fatal(err)
	}
	if channel == storage.DeliveryEmail {
		f.relay(t)
	}
	if _, err := f.gw.CreateNotificationTarget(f.ctx, "", storage.NotificationTargetSpec{Name: "people", Kind: storage.TargetUserGroup,
		UserGroup: "on-call", Channels: []string{channel}}, f.all, storage.SecretUse{}, bindAll); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateNotificationTarget(f.ctx, "", storage.NotificationTargetSpec{Name: "hook", Kind: storage.ChannelWebhook,
		URL: "https://hooks.example.com/ops"}, f.all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page", On: []string{"raised", "cleared"},
		When: "severity_rank >= 40", Targets: []string{"people", "hook"}}, f.all); err != nil {
		t.Fatal(err)
	}
	return f
}

// lines is an alarm's rows of one transition as "who status", who a person or
// the webhook, with "+cause" where the message names switch-1 as the cause.
func (f *peopleFixture) lines(t *testing.T, alarmID, transition string) string {
	t.Helper()
	var out []string
	for _, n := range f.rows(t, alarmID) {
		if n.Transition != transition {
			continue
		}
		who := n.Recipient
		if who == "" {
			who = n.Target
		}
		line := who + " " + n.Status
		if strings.Contains(n.Text, "Caused by switch-1") {
			line += "+cause"
		}
		out = append(out, line)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

func (f *peopleFixture) want(t *testing.T, alarmID, transition, want string) {
	t.Helper()
	if got := f.lines(t, alarmID, transition); got != want {
		t.Errorf("%s rows = %q, want %q", transition, got, want)
	}
}

// Bob hears about his display, with the switch's name; alice, who can open the
// switch, hears about the switch alone; the webhook gets what it got before.
// The all-clear goes to bob and to nobody else.
func TestSomeoneWhoCannotOpenTheCauseIsToldAboutTheirOwn(t *testing.T) {
	t.Parallel()
	f := switched(t, storage.DeliveryInbox)
	root := stopAnswering(t, f.ctx, f.gw, "switch-1")
	kid := stopAnswering(t, f.ctx, f.gw, "display-2")

	rootComponent := root.ComponentID
	f.want(t, root.ID, "raised", "alice sent, hook queued")
	f.want(t, kid.ID, "raised", "alice suppressed, bob sent+cause, hook suppressed")
	for _, n := range f.rows(t, kid.ID) {
		if n.Recipient == "bob" && (n.RootAlarmID != "" || n.RootComponentID != "" || strings.Contains(n.Text, root.ID) || strings.Contains(n.Text, rootComponent)) {
			t.Errorf("bob's row carries more of the cause than its name: %+v", n)
		}
	}
	if err := f.gw.ClearAlarm(f.ctx, "", "display-2", kid.ID); err != nil {
		t.Fatal(err)
	}
	f.want(t, kid.ID, "cleared", "alice suppressed, bob sent, hook suppressed")
}

// The switch comes back and the display does not: it is promoted and told as
// raised to whoever has not heard of it. Bob has.
func TestACauseThatEndsSendsNoSecondMessage(t *testing.T) {
	t.Parallel()
	f := switched(t, storage.DeliveryInbox)
	root := stopAnswering(t, f.ctx, f.gw, "switch-1")
	kid := stopAnswering(t, f.ctx, f.gw, "display-2")
	if err := f.gw.ClearAlarm(f.ctx, "", "switch-1", root.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SweepEventRules(f.ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Alice's and the webhook's suppressed rows stay, beside the ones now told.
	f.want(t, kid.ID, "raised", "alice sent, alice suppressed, bob sent+cause, hook queued, hook suppressed")
	if err := f.gw.ClearAlarm(f.ctx, "", "display-2", kid.ID); err != nil {
		t.Fatal(err)
	}
	f.want(t, kid.ID, "cleared", "alice sent, bob sent, hook queued")
}

// A raise queued before its cause was known is checked again as it is sent: the
// person who cannot open the cause is still sent it, now naming the cause.
func TestAQueuedRaiseNamesTheCauseFoundBeforeItIsSent(t *testing.T) {
	t.Parallel()
	f := switched(t, storage.DeliveryEmail)
	kid := stopAnswering(t, f.ctx, f.gw, "display-2")
	stopAnswering(t, f.ctx, f.gw, "switch-1")
	bodies := map[string]string{}
	for {
		took, err := f.gw.DeliverNext(f.ctx, func(_ context.Context, n storage.NotificationSend) storage.SendResult {
			if n.AlarmID == kid.ID {
				who := "hook"
				if n.Email != nil {
					who = strings.Join(n.Email.To, ",")
				}
				bodies[who] = n.Text
			}
			return storage.SendResult{OK: true}
		})
		if err != nil {
			t.Fatal(err)
		}
		if !took {
			break
		}
	}
	if len(bodies) != 1 || !strings.Contains(bodies["bob@example.com"], "Caused by switch-1") {
		t.Fatalf("sent %q, want bob's alone, naming switch-1", bodies)
	}
	f.want(t, kid.ID, "raised", "alice suppressed, bob sent+cause, hook suppressed")
}

// A device outside a room takes the room down: someone who reads the room and
// not the device gets one message about the room, naming the device.
func TestADeviceElsewhereTakesYourSystemDown(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.component(t, "switch-1")
	if _, err := storagetest.Connect(f.ctx, f.gw, "", f.projectorN, storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink}, f.all); err != nil {
		t.Fatal(err)
	}
	people := &peopleFixture{gw: f.gw, dsn: f.dsn, ctx: f.ctx, all: f.all, ids: map[string]string{}}
	people.human(t, "near", storage.GrantSpec{Role: "viewer", ScopeKind: "system", ScopeID: f.sysID})
	people.human(t, "wide", storage.GrantSpec{Role: "viewer", ScopeKind: "all"})
	if _, err := f.gw.CreateGroup(f.ctx, "", storage.GroupSpec{Name: "on-call"}, f.all); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"near", "wide"} {
		if err := f.gw.AddGroupMember(f.ctx, "", "on-call", u, f.all, coversAny); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.gw.CreateNotificationTarget(f.ctx, "", storage.NotificationTargetSpec{Name: "people", Kind: storage.TargetUserGroup,
		UserGroup: "on-call", Channels: []string{storage.DeliveryInbox}}, f.all, storage.SecretUse{}, bindAll); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page-rooms", On: []string{"raised", "cleared"},
		When: `system != ""`, Targets: []string{"people"}}, f.all); err != nil {
		t.Fatal(err)
	}
	f.down(t, "switch-1")
	f.down(t, f.projectorN)
	f.sweep(t)

	open := f.open(t)
	if len(open) == 0 {
		t.Fatal("the room opened no alarm")
	}
	for _, a := range open {
		if a.RootComponentName != "switch-1" {
			t.Fatalf("the room's alarm = %+v, want it caused by switch-1", a)
		}
		got := f.rows(t, `select recipient_name || ' ' || status || case when strpos(text, 'Caused by switch-1') > 0 then '+cause' else '' end
			from notification where alarm_id = $1::uuid and transition = 'raised' order by 1`, a.ID)
		if strings.Join(got, ", ") != "near sent+cause, wide suppressed" {
			t.Errorf("the room's alarm told %q, want near sent with the cause and wide held back", got)
		}
	}
}

// Who is told past a cause is worked out for the whole round at once: the
// statements do not grow with the people or with the alarms.
func TestTellingPastACauseCostsNoStatementAPersonOrAnAlarm(t *testing.T) {
	t.Parallel()
	cost := func(members, alarms int) int {
		ctx := context.Background()
		dsn := storagetest.NewDSN(t)
		counter := querycount.New()
		gw, err := storage.NewPG(ctx, dsn, storage.WithQueryTracer(counter))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(gw.Close)
		if err := seed.Run(ctx, gw); err != nil {
			t.Fatal(err)
		}
		all := scope.Set{All: true}
		component := func(name string) string {
			c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all)
			if err != nil {
				t.Fatal(err)
			}
			return c.ID
		}
		component("switch-1")
		root, err := gw.RaiseAlarm(ctx, "", "switch-1", storage.AlarmSpec{Severity: "high", Message: "down"})
		if err != nil {
			t.Fatal(err)
		}
		var owners, ids []string
		for i := range alarms {
			name := fmt.Sprintf("display-%d", i)
			id := component(name)
			a, err := gw.RaiseAlarm(ctx, "", name, storage.AlarmSpec{Severity: "high", Message: "no video"})
			if err != nil {
				t.Fatal(err)
			}
			owners, ids = append(owners, id), append(ids, a.ID)
		}
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, `update alarm set root_alarm_id = $2::uuid where id = any($1::uuid[])`, ids, root.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := gw.CreateGroup(ctx, "", storage.GroupSpec{Name: "on-call"}, all); err != nil {
			t.Fatal(err)
		}
		for i := range members {
			u := fmt.Sprintf("member-%d", i)
			pr, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: u}, all)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range owners {
				if _, err := gw.CreateGrant(ctx, "", pr.ID, storage.GrantSpec{Role: "viewer", ScopeKind: "component", ScopeID: id}, all); err != nil {
					t.Fatal(err)
				}
			}
			if err := gw.AddGroupMember(ctx, "", "on-call", u, all, coversAny); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := gw.CreateNotificationTarget(ctx, "", storage.NotificationTargetSpec{Name: "on-call-page", Kind: storage.TargetUserGroup,
			UserGroup: "on-call", Channels: []string{storage.DeliveryInbox}}, all, storage.SecretUse{}, bindAll); err != nil {
			t.Fatal(err)
		}
		if _, err := gw.CreateActionRule(ctx, "", storage.ActionRuleSpec{Name: "page", On: []string{"raised"}, Targets: []string{"on-call-page"}}, all); err != nil {
			t.Fatal(err)
		}
		counter.Reset()
		if err := gw.ExportQueueRaises(ctx, "component", owners, ids); err != nil {
			t.Fatal(err)
		}
		n := counter.N()
		var told int
		if err := conn.QueryRow(ctx, `select count(*) from notification where status = 'sent' and facts->>'Cause' = 'switch-1'`).Scan(&told); err != nil {
			t.Fatal(err)
		}
		if told != members*alarms {
			t.Fatalf("%d people told past the cause of %d alarms wrote %d rows, want %d", members, alarms, told, members*alarms)
		}
		return n
	}
	one, many := cost(1, 1), cost(8, 6)
	if one != many {
		t.Errorf("one person and one alarm cost %d statements, eight and six cost %d", one, many)
	}
}
