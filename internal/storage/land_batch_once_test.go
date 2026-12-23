package storage_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// The statements an outpost's tick of eight task groups costs (#1928), each
// group five metric samples and two properties on its own component,
// delivered by its own endpoint. The batch takes each lock and reads each
// rule set once, in lockGroups, and every lane writer answers from what it
// took; before, the metric and property lanes each read the rule rows and
// marked calc rules again, and the property lane took its series locks a
// second time. The endpoints' seen stamp is one statement of the batch's
// own transaction, not a transaction of its own after it. #3091 adds one,
// the properties' observed stamp, written for every series the tick
// delivers. #3889 adds one, the match values the tick's readings say, taken
// in one sorted pass before anything lands (lockMatchValues).
const (
	// maxSteadyBatchStatements is a tick whose properties are unchanged.
	maxSteadyBatchStatements = 17
	// maxJudgedBatchStatements is a tick whose endpoint-reachable flips on
	// every group: the seeded rules reading it are not evaluated in the landing
	// (#3309), which writes their due marks, one statement for the lot. A
	// moved verdict also notes the outpost collecting its endpoint for a page
	// following that outpost (#3579): one more statement for the lot, and
	// only on a tick whose verdicts moved, so a steady tick costs nothing.
	maxJudgedBatchStatements = 19
)

func TestLandBatchTakesEachLockAndRuleReadOnce(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	const groups = 8
	ids, endpoints := make([]string, groups), make([]string, groups)
	for i := range ids {
		c, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: fmt.Sprintf("once-disp-%d", i)}, all, all, all, all, all)
		if err != nil {
			t.Fatalf("create component: %v", err)
		}
		ids[i] = c.ID
		if err := f.conn.QueryRow(ctx, `insert into endpoint (name, transport, component, params)
			values ($1, 'tcp', $2::uuid, '{}'::jsonb) returning id`, fmt.Sprintf("ep-%d", i), c.ID).Scan(&endpoints[i]); err != nil {
			t.Fatalf("create endpoint: %v", err)
		}
	}
	counter := querycount.New()
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	gw.EventKicks() // the server drives the event pass: a landing evaluates nothing itself (#3309)
	tick := func(id, reach string, ts time.Time) storage.IngestBatch {
		b := storage.IngestBatch{BatchID: id, Writer: storage.OutpostWriter("", "")}
		for i := range groups {
			ep := fmt.Sprintf("ep-%d", i)
			w := storage.OutpostWriter(ids[i], ep)
			w.Outpost = f.outpost
			g := storage.IngestGroup{TaskID: fmt.Sprintf("task-%d", i), Writer: w, SeenEndpoint: endpoints[i]}
			for j := range 5 {
				g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: ids[i],
					Key: "room-temperature", Instance: fmt.Sprintf("i%d", j), Value: 21.5, Source: "poll", TS: ts})
			}
			g.Properties = []storage.PropertySampleWrite{
				{OwnerKind: "component", OwnerID: ids[i], Key: "endpoint-reachable", Instance: ep, Value: reach, Source: "reachability", TS: ts},
				{OwnerKind: "component", OwnerID: ids[i], Key: "power-state", Value: "on", Source: "poll", TS: ts},
			}
			b.Groups = append(b.Groups, g)
		}
		return b
	}
	base := time.Now().UTC().Add(-10 * time.Minute)
	land := func(id, reach string, ts time.Time) []string {
		t.Helper()
		counter.Reset()
		res, err := gw.LandBatch(ctx, tick(id, reach, ts))
		if err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land %s: %+v, %v", id, res, err)
		}
		out := counter.Statements()
		for i, s := range out {
			out[i] = strings.Join(strings.Fields(s), " ")
		}
		return out
	}
	check := func(name string, got []string, ceiling int) {
		t.Helper()
		t.Logf("%s batch: %d statements", name, len(got))
		count := func(match func(string) bool) int {
			n := 0
			for _, s := range got {
				if match(s) {
					n++
				}
			}
			return n
		}
		bad := false
		for _, c := range []struct {
			what  string
			match func(string) bool
		}{
			{"rule row reads", func(s string) bool {
				return strings.Contains(s, "from component_event_rule r where r.enabled and r.sample_key = any")
			}},
			{"calc rule probes", func(s string) bool { return strings.HasPrefix(s, "with k(lane, name) as") }},
			{"property series lock passes", func(s string) bool {
				return strings.HasPrefix(s, "select pg_advisory_xact_lock(hashtextextended(t.k, 0)) from unnest")
			}},
			{"endpoint seen stamps", func(s string) bool { return strings.Contains(s, "insert into \"endpoint_live\"") }},
			{"commits", func(s string) bool { return s == "commit" }},
		} {
			if n := count(c.match); n != 1 {
				t.Errorf("%s batch: %d %s, want one", name, n, c.what)
				bad = true
			}
		}
		if len(got) > ceiling {
			t.Errorf("%s batch: %d statements, want at most %d", name, len(got), ceiling)
			bad = true
		}
		if bad {
			for i, s := range got {
				t.Logf("  %02d %.120s", i, s)
			}
		}
	}
	land("first", "up", base)
	steady := land("steady", "up", base.Add(30*time.Second))
	check("steady", steady, maxSteadyBatchStatements)
	judged := land("judged", "down", base.Add(60*time.Second))
	check("judged", judged, maxJudgedBatchStatements)
	// The outposts of moved verdicts are looked up once for the lot, and not
	// at all when no verdict moved (#3579).
	outpostNotes := func(got []string) int {
		n := 0
		for _, s := range got {
			if strings.HasPrefix(s, "select distinct pl.outpost_id::text from endpoint e") {
				n++
			}
		}
		return n
	}
	if n := outpostNotes(steady); n != 0 {
		t.Errorf("steady batch: %d outpost lookups, want none", n)
	}
	if n := outpostNotes(judged); n != 1 {
		t.Errorf("judged batch: %d outpost lookups, want one", n)
	}
}
