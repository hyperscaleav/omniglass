package api_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// checksQuery is a watch query following topics, and the check times of some.
func checksQuery(topics, observed string) string {
	return topicsQuery(topics, "") + "&observed=" + url.QueryEscape(observed)
}

// #4433: a value that is read again unchanged stores nothing and names no
// changed topic. A stream that asks for the entity's check times hears
// observed instead, at most once in its window, and reads the value again.
func TestViewsWatchSaysAValueWasCheckedAgain(t *testing.T) {
	t.Parallel()
	r := newOutpostRig(t)
	at := time.Now().UTC().Add(-2 * time.Minute)
	check := func(comp, ep string, ago time.Duration) {
		r.verdictAt(t, comp, ep, "up", at.Add(2*time.Minute-ago))
	}
	check(r.codecA, r.epA, 100*time.Second)
	check(r.codecB, r.epB, 100*time.Second)

	asks := r.openWatchQuery(t, r.ownerTok, checksQuery("component:codec-a", "component:codec-a"), "")
	plain := r.openWatchQuery(t, r.ownerTok, topicsQuery("component:codec-a", ""), "")
	// A person with one location asks for a component outside it: the topic is
	// dropped, and no check of it is ever named.
	var locA string
	if err := r.conn.QueryRow(r.ctx, `select id::text from location where name = 'loc-a'`).Scan(&locA); err != nil {
		t.Fatal(err)
	}
	one := setupScopedViewer(t, r.ctx, r.dsn, "one-location", "viewer", "location", locA)
	scoped := r.openWatchQuery(t, one, checksQuery("component:codec-a,component:codec-b", "component:codec-a,component:codec-b"), "")
	for _, w := range []*watch{asks, plain, scoped} {
		if w.status != http.StatusOK {
			t.Fatalf("the watch answered %d", w.status)
		}
		w.until(t, "the stream's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	}

	checked := func(topic string) func(sseEvent) bool {
		return func(ev sseEvent) bool {
			if ev.Event != "observed" {
				return false
			}
			var got struct{ Topic, Kind, ID string }
			if err := json.Unmarshal([]byte(ev.Data), &got); err != nil {
				t.Fatalf("decode observed %q: %v", ev.Data, err)
			}
			if got.Topic != topic {
				t.Fatalf("observed named %q, want %q", got.Topic, topic)
			}
			return true
		}
	}
	check(r.codecB, r.epB, 60*time.Second)
	check(r.codecA, r.epA, 60*time.Second)
	asks.until(t, "the check of codec-a", checked("component:codec-a"))
	scoped.until(t, "the one-location person's check of codec-a", checked("component:codec-a"))
	anyObserved := func(ev sseEvent) bool { return ev.Event == "observed" }
	plain.quiet(t, "a stream that asked for no check times", time.Second, func(ev sseEvent) bool {
		return ev.Event == "observed" || ev.Event == "changed"
	})
	// The next check falls inside the window, so it waits.
	check(r.codecA, r.epA, 30*time.Second)
	asks.quiet(t, "a second check inside the window", time.Second, anyObserved)
	scoped.quiet(t, "checks of a component outside the person's location", time.Second, anyObserved)
}

func TestViewsWatchRefusesACheckTimeOfNoTopic(t *testing.T) {
	t.Parallel()
	f := newViewsFixture(t)
	w := f.openWatchQuery(t, f.ownerTok, checksQuery("component:codec-a", "component:codec-b"), "")
	if w.status != http.StatusUnprocessableEntity {
		t.Fatalf("observed naming no topic answered %d, want 422", w.status)
	}
}

// A person whose location grant moves while the page is open stops hearing of
// what they no longer see: the stream ends at its next heartbeat, and the
// reconnect drops the topic.
func TestViewsWatchStopsCheckTimesWhenTheGrantMoves(t *testing.T) {
	t.Parallel()
	r := newOutpostRig(t, api.WithViewWatchLimits(0, 0, 200*time.Millisecond))
	var locA, locB string
	if err := r.conn.QueryRow(r.ctx, `select (select id::text from location where name = 'loc-a'), (select id::text from location where name = 'loc-b')`).Scan(&locA, &locB); err != nil {
		t.Fatal(err)
	}
	one := setupScopedViewer(t, r.ctx, r.dsn, "moving", "viewer", "location", locA)
	q := checksQuery("component:codec-a", "component:codec-a")
	w := r.openWatchQuery(t, one, q, "")
	w.until(t, "the opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	if _, err := r.conn.Exec(r.ctx, `update user_grant set scope_id = $1 where scope_id = $2`, locB, locA); err != nil {
		t.Fatalf("move the grant: %v", err)
	}
	w.ends(t, "its grants changed", 5*time.Second)
	again := r.openWatchQuery(t, one, q, "")
	again.until(t, "the topic named gone", func(ev sseEvent) bool { return ev.Event == "gone" })
	r.verdict(t, r.codecA, r.epA, "up")
	again.quiet(t, "a check of a component now outside the location", time.Second, func(ev sseEvent) bool { return ev.Event == "observed" })
}

// A system's At a glance is mostly its members' values, and many systems have
// none of their own. A watch following a system's check times hears of a
// member's, named as the system: of the members the caller may read, as they
// join and leave while the stream is open.
func TestViewsWatchSaysAMembersValueWasCheckedAgain(t *testing.T) {
	t.Parallel()
	r := newOutpostRig(t)
	all := scope.Set{All: true}
	loc := "loc-a"
	system := func(name string, parent *string, members ...string) string {
		sys, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: name, LocationName: &loc, MemberOf: parent, MemberOfWrite: all}, all, all, all)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		for _, m := range members {
			if err := r.gw.AddMember(r.ctx, "", name, m, all, all, all, all); err != nil {
				t.Fatalf("add %s to %s: %v", m, name, err)
			}
		}
		return sys.ID
	}
	outer := "sys-outer"
	system(outer, nil, "codec-a")
	both := system("sys-both", &outer, "codec-a", "codec-b")
	system("sys-join", nil)
	system("sys-leave", nil, "codec-a")
	at := time.Now().UTC().Add(-10 * time.Minute)
	checks := 0
	check := func(comp, ep string) {
		checks++
		r.verdictAt(t, comp, ep, "up", at.Add(time.Duration(checks)*time.Minute))
	}
	check(r.codecA, r.epA)
	check(r.codecB, r.epB)

	// A grant on sys-both alone (self) and one on codec-a: this person may open
	// both of those, and not codec-b.
	one := userWithGrants(t, r.ctx, r.dsn, "one-member", []grant{
		{role: "viewer", scopeKind: "system", scopeID: both, scopeOp: "self"},
		{role: "viewer", scopeKind: "component", scopeID: entityID(t, r.c, r.ownerTok, "/components", "codec-a")},
	})
	r.c.do(one, http.MethodGet, "/systems/sys-both", nil, http.StatusOK)
	r.c.do(one, http.MethodGet, "/components/codec-b", nil, http.StatusNotFound)
	open := func(tok, name string) *watch {
		w := r.openWatchQuery(t, tok, checksQuery("system:"+name, "system:"+name), "")
		if w.status != http.StatusOK {
			t.Fatalf("the watch of %s answered %d", name, w.status)
		}
		w.until(t, "the stream's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
		return w
	}
	isObserved := func(ev sseEvent) bool { return ev.Event == "observed" }
	heard := func(topic, id string) func(sseEvent) bool {
		return func(ev sseEvent) bool {
			if !isObserved(ev) {
				return false
			}
			var got struct{ Topic, Kind, ID string }
			if err := json.Unmarshal([]byte(ev.Data), &got); err != nil {
				t.Fatalf("decode observed %q: %v", ev.Data, err)
			}
			// The member is never named: only the topic the caller asked for.
			if got.Topic != topic || got.Kind != "system" || (id != "" && got.ID != id) {
				t.Fatalf("observed %s, want system %s as %s", ev.Data, id, topic)
			}
			return true
		}
	}
	changed := func(ev sseEvent) bool { return ev.Event == "changed" }

	// A check of a member they may not open says nothing to them.
	scoped := open(one, "sys-both")
	owner := open(r.ownerTok, "sys-both")
	check(r.codecB, r.epB)
	owner.until(t, "the check of a member", heard("system:sys-both", both))
	scoped.quiet(t, "a check of a member the person may not open", time.Second, isObserved)
	check(r.codecA, r.epA)
	scoped.until(t, "the check of a member they may open", heard("system:sys-both", both))

	join := open(r.ownerTok, "sys-join")
	leave := open(r.ownerTok, "sys-leave")
	if err := r.gw.AddMember(r.ctx, "", "sys-join", "codec-b", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.RemoveMember(r.ctx, "", "sys-leave", "codec-a", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	join.until(t, "the system's change on a join", changed)
	leave.until(t, "the system's change on a leave", changed)
	check(r.codecB, r.epB)
	join.until(t, "the check of a member that joined", heard("system:sys-join", ""))
	check(r.codecA, r.epA)
	leave.quiet(t, "a check of a member that left", time.Second, isObserved)
}
