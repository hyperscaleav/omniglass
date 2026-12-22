package storage

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/health"
)

// rollUpLocations is the per-location rollup the recompute used to make one
// location at a time (record a location, then read it back as its parent's
// child), made for a whole set at once (#3366). The reference below is that
// per-location path over a map standing in for the recorded rows; the batch
// must record exactly the same verdicts and causes, on any tree.

// recordedRow is what a health row holds: the value, the cause word and the
// root, the three fields recordHealthMany writes.
type recordedRow struct {
	value health.Value
	word  string
	root  string
	since time.Time
	has   bool
}

func (r recordedRow) valued() health.Valued {
	if !r.has {
		return health.Valued{}
	}
	var since *time.Time
	if r.root != "" {
		since = &r.since
	}
	return recordedValued(r.value, r.word == "impacted", r.root, since)
}

func rowOf(v health.Value, c health.Cause) recordedRow {
	r := recordedRow{value: v, has: true}
	if v != health.Healthy {
		r.word = c.Word()
		r.root, r.since = c.Root, c.RootSince
	}
	return r
}

// perLocation is the old path: each location in order, its children read from
// the rows as recorded so far, its own row recorded before the next is read.
func perLocation(order []ownerRef, db map[string]recordedRow, systemsIn, locsUnder map[string][]string) []healthRecord {
	var out []healthRecord
	for _, l := range order {
		var children []health.Valued
		var values []health.Value
		for _, s := range systemsIn[l.ID] {
			if row := db[s]; row.has {
				children, values = append(children, row.valued()), append(values, row.value)
			}
		}
		for _, c := range locsUnder[l.ID] {
			if row := db[c]; row.has {
				children, values = append(children, row.valued()), append(values, row.value)
			}
		}
		v, c := health.RollUp(values), health.RollUpCause(children)
		db[l.ID] = rowOf(v, c)
		out = append(out, healthRecord{id: l.ID, value: v, cause: c})
	}
	return out
}

func TestRollUpLocationsMatchesTheOneLocationAtATimeRollup(t *testing.T) {
	t.Parallel()
	values := []health.Value{health.Healthy, health.Incomplete, health.Degraded, health.Outage}
	epoch := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for seed := uint64(1); seed <= 300; seed++ {
		rng := rand.New(rand.NewPCG(seed, seed*7919))
		// A random forest of locations, each with a parent among the earlier ones
		// or none, and some systems placed in them.
		nLoc := 2 + rng.IntN(12)
		parents := map[string]string{}
		locsUnder := map[string][]string{}
		var ids []string
		for i := range nLoc {
			id := fmt.Sprintf("l%02d", i)
			ids = append(ids, id)
			if i > 0 && rng.IntN(4) > 0 {
				p := ids[rng.IntN(i)]
				parents[id] = p
				locsUnder[p] = append(locsUnder[p], id)
			}
		}
		db := map[string]recordedRow{}
		systemsIn := map[string][]string{}
		var children []locationChild
		recordedChild := func(loc, id string, isLoc bool, row recordedRow) {
			if row.has {
				children = append(children, locationChild{loc: loc, id: id, isLoc: isLoc, valued: row.valued()})
			}
		}
		for i, l := range ids {
			for s := range rng.IntN(4) {
				sid := fmt.Sprintf("s%02d-%d", i, s)
				systemsIn[l] = append(systemsIn[l], sid)
				row := rowOf(values[rng.IntN(len(values))], health.Cause{Impacted: rng.IntN(2) == 0,
					Root: []string{"", "", fmt.Sprintf("a%d", rng.IntN(3))}[rng.IntN(3)], RootSince: epoch.Add(time.Duration(rng.IntN(5)) * time.Hour)})
				if rng.IntN(6) == 0 {
					row = recordedRow{}
				}
				db[sid] = row
				recordedChild(l, sid, false, row)
			}
		}
		// Which locations the recompute moves: a random set closed upward.
		inSet := map[string]bool{}
		for _, l := range ids {
			if rng.IntN(2) == 0 {
				for at := l; at != ""; at = parents[at] {
					inSet[at] = true
				}
			}
		}
		var set []ownerRef
		for _, l := range ids {
			if inSet[l] {
				set = append(set, ownerRef{ID: l})
			}
		}
		if len(set) == 0 {
			continue
		}
		// Locations stale rows: each one has a recorded row from before.
		for _, l := range ids {
			row := rowOf(values[rng.IntN(len(values))], health.Cause{Root: "stale", RootSince: epoch})
			if rng.IntN(5) == 0 {
				row = recordedRow{}
			}
			db[l] = row
			if parent, ok := parents[l]; ok {
				recordedChild(parent, l, true, row)
			}
		}
		order := bottomUp(set, parents)
		want := perLocation(order, db, systemsIn, locsUnder)
		got := rollUpLocations(order, parents, children)
		if len(got) != len(want) {
			t.Fatalf("seed %d: %d records, want %d", seed, len(got), len(want))
		}
		for i := range want {
			if got[i].id != want[i].id || got[i].value != want[i].value || got[i].cause != want[i].cause {
				t.Fatalf("seed %d: location %s rolled up to %v %+v, the one-at-a-time path gives %v %+v (order %v)",
					seed, want[i].id, got[i].value, got[i].cause, want[i].value, want[i].cause, order)
			}
		}
	}
}

// A location in the set reads its children's fresh verdicts, never the stale
// row a child location was recorded with before, and keeps a sibling outside
// the set as it was recorded.
func TestRollUpLocationsReadsFreshVerdictsForChildrenInTheSet(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	root := "alarm-1"
	order := []ownerRef{{ID: "room"}, {ID: "building"}}
	parents := map[string]string{"room": "building"}
	children := []locationChild{
		// the system in the room is down, and the room's own stale row says healthy
		{loc: "room", id: "sys", valued: recordedValued(health.Outage, false, root, &since)},
		{loc: "building", id: "room", isLoc: true, valued: recordedValued(health.Healthy, false, "", nil)},
		// a sibling room outside the set, degraded
		{loc: "building", id: "other-room", isLoc: true, valued: recordedValued(health.Degraded, true, "", nil)},
	}
	got := rollUpLocations(order, parents, children)
	if len(got) != 2 || got[0].id != "room" || got[1].id != "building" {
		t.Fatalf("records = %+v, want the room then the building", got)
	}
	if got[0].value != health.Outage || got[0].cause.Root != root || !got[0].cause.RootSince.Equal(since) {
		t.Errorf("room = %v %+v, want an outage under %s since %s", got[0].value, got[0].cause, root, since)
	}
	if got[1].value != health.Outage || got[1].cause.Root != root {
		t.Errorf("building = %v %+v, want the room's fresh outage, not its stale healthy row or the sibling's degraded one", got[1].value, got[1].cause)
	}
}

// A location with nothing recorded under it is healthy, as health.RollUp reads
// nothing.
func TestRollUpLocationsWithNoChildrenIsHealthy(t *testing.T) {
	t.Parallel()
	got := rollUpLocations([]ownerRef{{ID: "empty"}}, nil, nil)
	if len(got) != 1 || got[0].value != health.Healthy {
		t.Fatalf("records = %+v, want one healthy", got)
	}
}
