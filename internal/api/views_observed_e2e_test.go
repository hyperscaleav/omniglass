package api_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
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
