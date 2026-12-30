package api_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"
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
