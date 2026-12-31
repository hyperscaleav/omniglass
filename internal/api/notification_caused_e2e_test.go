package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A caused alarm is held back from a person exactly when the API lets them open
// its cause (#4510). The two are decided by different code, so this drives both
// for people who reach the cause in every way a role can: whoever finds the
// cause's page is told nothing about their own alarm, and whoever gets a 404
// there is told, with the cause's name alone.
func TestACausedAlarmIsHeldBackFromExactlyThoseWhoCanOpenTheCause(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	all := scope.Set{All: true}
	location := func(name string) string {
		l, err := p.gw.CreateLocation(p.ctx, "", storage.LocationSpec{Name: name, LocationType: "campus"}, all, all)
		if err != nil {
			t.Fatal(err)
		}
		return l.ID
	}
	rack, hall := location("rack"), location("hall")
	sys, err := p.gw.CreateSystem(p.ctx, "", storage.SystemSpec{Name: "uplink"}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	at := "rack"
	sw, err := p.gw.CreateComponent(p.ctx, "", storage.ComponentSpec{Name: "switch-1", LocationName: &at}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(p.ctx, p.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(p.ctx) }()
	if _, err := conn.Exec(p.ctx, `update component set location_id = $2::uuid where id = $1::uuid`, p.comps["display-2"], hall); err != nil {
		t.Fatal(err)
	}
	if err := p.gw.AddMember(p.ctx, "", "uplink", "switch-1", all, all, all, all); err != nil {
		t.Fatal(err)
	}

	p.person("everywhere", "viewer", "all", "")
	p.person("display-only", "viewer", "component", p.comps["display-2"])
	p.person("at-hall", "viewer", "location", hall)
	// Each of these reads the display, and the switch another way.
	for user, grant := range map[string][2]string{
		"by-component": {"component", sw.ID}, "by-system": {"system", sys.ID}, "by-location": {"location", rack},
	} {
		p.person(user, "viewer", "component", p.comps["display-2"])
		p.c.do(p.owner, http.MethodPost, "/users/"+p.ids[user]+"/grants", map[string]any{"role": "viewer", "scope_kind": grant[0], "scope_id": grant[1]}, http.StatusCreated)
	}
	users := []string{"everywhere", "display-only", "at-hall", "by-component", "by-system", "by-location"}

	root, err := p.gw.RaiseAlarm(p.ctx, "", "switch-1", storage.AlarmSpec{Severity: "high", Message: "switch secret", DedupKey: "down"})
	if err != nil {
		t.Fatal(err)
	}
	kid, err := p.gw.RaiseAlarm(p.ctx, "", "display-2", storage.AlarmSpec{Severity: "high", Message: "no video", DedupKey: "video"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(p.ctx, `update alarm set root_alarm_id = $2::uuid where id = $1::uuid`, kid.ID, root.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := p.gw.CreateGroup(p.ctx, "", storage.GroupSpec{Name: "on-call"}, all); err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		p.c.do(p.owner, http.MethodPost, "/user-groups/on-call/members", map[string]any{"user_id": p.ids[u]}, http.StatusNoContent)
	}
	if _, err := p.gw.CreateNotificationTarget(p.ctx, "", storage.NotificationTargetSpec{Name: "people", Kind: storage.TargetUserGroup,
		UserGroup: "on-call", Channels: []string{storage.DeliveryInbox}}, all, storage.SecretUse{}, storage.PeopleUse{Groups: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.gw.CreateActionRule(p.ctx, "", storage.ActionRuleSpec{Name: "page", On: []string{"raised"},
		When: "severity_rank >= 40", Targets: []string{"people"}}, all); err != nil {
		t.Fatal(err)
	}
	// A snooze ending announces the display's alarm again, past both rules.
	p.c.do(p.owner, http.MethodPost, "/components/display-2/alarms/"+kid.ID+":snooze", map[string]any{"duration": "1h"}, http.StatusOK)
	p.c.do(p.owner, http.MethodPost, "/components/display-2/alarms/"+kid.ID+":unsnooze", nil, http.StatusOK)

	told := map[string]bool{}
	for _, u := range users {
		p.c.do(p.toks[u], http.MethodGet, "/components/display-2", nil, http.StatusOK)
		for _, n := range p.inbox(u).Notifications {
			told[u] = true
			if !strings.Contains(n.Text, "Caused by switch-1.") {
				t.Errorf("%s was told %q, want it to name switch-1", u, n.Text)
			}
			for _, hidden := range []string{"switch secret", sw.ID, root.ID} {
				if strings.Contains(n.Text+n.Subject, hidden) {
					t.Errorf("%s was told %q, which carries %q of the cause", u, n.Text, hidden)
				}
			}
		}
		opens := http.StatusOK
		if told[u] {
			opens = http.StatusNotFound
		}
		p.c.do(p.toks[u], http.MethodGet, "/components/switch-1", nil, opens)
	}
	if !told["display-only"] || !told["at-hall"] || len(told) != 2 {
		t.Errorf("told = %v, want display-only and at-hall alone", told)
	}
}
