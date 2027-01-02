package correlate_test

import (
	"fmt"
	"maps"
	"math/rand"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// mine is a rule of an operator's: an outage above causes one below, over a
// network connection.
func mine(when func(event, related correlate.Alarm, e correlate.Edge) bool) correlate.Rule {
	return correlate.Rule{ID: "mine", Name: "mine", Event: correlate.ReachableKey, Related: correlate.ReachableKey,
		Protocols: []string{"network"}, TimeLimit: 10 * time.Minute, When: when}
}

func charge(x correlate.Alarm, percent int) correlate.Alarm { x.Facts = percent; return x }

func low(event, _ correlate.Alarm, _ correlate.Edge) bool {
	n, saved := event.Facts.(int)
	return saved && n < 10
}

// A when narrows what the fields picked: the camera on a full battery stands
// alone, the one that was about to run out is grouped, and one nothing is known
// of stands alone.
func TestAWhenNarrowsWhatTheFieldsPicked(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("camera", "outlet", "network")}
	for _, c := range []struct {
		camera correlate.Alarm
		want   string
	}{{charge(gone("camera", 60), 80), ""}, {charge(gone("camera", 60), 4), "outlet"}, {gone("camera", 60), ""}} {
		alarms := []correlate.Alarm{gone("outlet", 0), c.camera}
		got, _ := correlate.Root(c.camera, []correlate.Rule{mine(low)}, edges, alarms)
		if got.Root != c.want {
			t.Errorf("charge %v: root %q, want %q", c.camera.Facts, got.Root, c.want)
		}
		v := correlate.Explain(c.camera, correlate.Round{Rules: []correlate.Rule{mine(low)}, Edges: edges, Alarms: alarms})
		want := correlate.MissWhen
		if c.want != "" {
			want = ""
		}
		if len(v) != 1 || v[0].Miss != want || v[0].Alarm != "outlet" {
			t.Errorf("charge %v: explained as %+v, want the miss %q by the outlet's alarm", c.camera.Facts, v, want)
		}
	}
}

// The when of a step holds for the alarm at the end of the walk, past a component
// with no alarm of its own, and a second way up that asks nothing still finds it.
func TestAWhenOnTheWayHoldsForWhatTheWalkFinds(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("camera", "switch", "network"), edge("switch", "outlet", "network")}
	camera := charge(gone("camera", 60), 80)
	alarms := []correlate.Alarm{gone("outlet", 0), camera}
	if got, ok := correlate.Root(camera, []correlate.Rule{mine(low)}, edges, alarms); ok {
		t.Errorf("a full camera behind a switch with no alarm is under %q, want it alone", got.Root)
	}
	plain := mine(nil)
	plain.ID, plain.Name = "plain", "plain"
	for _, rules := range [][]correlate.Rule{{mine(low), plain}, {plain, mine(low)}} {
		if got, _ := correlate.Root(camera, rules, edges, alarms); got.Root != "outlet" || got.Rule != "plain" {
			t.Errorf("with a rule that asks nothing: %+v, want it under the outlet by that rule", got)
		}
	}
}

// An alarm is asked by the rules it opened under, whichever changed since, and
// says so of a rule newer than itself.
func TestAnAlarmKeepsTheRulesItOpenedUnder(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("camera", "outlet", "network")}
	early, late := mine(nil), mine(nil)
	early.TimeLimit, early.Since, early.Until = 10*time.Minute, 3, 7
	late.TimeLimit, late.Since = 2*time.Minute, 7
	rules := []correlate.Rule{early, late}
	for _, c := range []struct {
		version int64
		want    string
		miss    correlate.Miss
	}{{2, "", correlate.MissNewer}, {3, "outlet", ""}, {6, "outlet", ""}, {7, "", correlate.MissTime}, {9, "", correlate.MissTime}} {
		camera := gone("camera", 300)
		camera.Version = c.version
		round := correlate.Round{Rules: rules, Edges: edges, Alarms: []correlate.Alarm{gone("outlet", 0), camera}}
		if got, _ := correlate.Root(camera, rules, edges, round.Alarms); got.Root != c.want {
			t.Errorf("opened at version %d: root %q, want %q", c.version, got.Root, c.want)
		}
		if v := correlate.Explain(camera, round); len(v) != 1 || v[0].Miss != c.miss {
			t.Errorf("opened at version %d: explained as %+v, want one verdict %q", c.version, v, c.miss)
		}
		// The recheck and an outage that opens later answer the same.
		stood := camera
		if c.want != "" {
			stood.Root, stood.Cause = "outlet", correlate.Cause{Alarm: "outlet", Rule: "mine", Via: "outlet", Protocol: "network", Event: correlate.ReachableKey, Related: correlate.ReachableKey}
			round.Alarms, round.Raised = []correlate.Alarm{gone("outlet", 0), stood}, []string{"camera"}
			if moved := correlate.Recheck(round); len(moved) != 0 {
				t.Errorf("opened at version %d: the recheck moves it to %v, want nothing moved", c.version, moved)
			}
		}
	}
}

// A rule of an operator's groups exactly as a shipped one of the same shape does, over
// random fleets: how many it may put under one root has no limit of its own.
func TestARuleOfYourOwnGroupsAsAShippedOneDoes(t *testing.T) {
	t.Parallel()
	const all = 500
	var edges []correlate.Edge
	alarms := []correlate.Alarm{gone("core", 0)}
	var ids []string
	for i := range all {
		c := fmt.Sprintf("c%d", i)
		edges, alarms, ids = append(edges, edge(c, "core", "network")), append(alarms, gone(c, 1)), append(ids, c)
	}
	if got := correlate.Decide(correlate.Round{Rules: []correlate.Rule{mine(nil)}, Edges: edges, Alarms: alarms, Raised: ids}).Raised; len(got) != all {
		t.Errorf("%d are grouped, want all %d", len(got), all)
	}
	for seed := range int64(1000) {
		rng := rand.New(rand.NewSource(seed))
		edges, alarms := fleet(rng)
		round := correlate.Round{Edges: edges, Alarms: alarms}
		for _, a := range alarms {
			round.Raised = append(round.Raised, a.ID)
		}
		by := func(shippedToo bool) map[string]correlate.Rooting {
			own := mine(nil)
			own.Shipped = shippedToo
			round.Rules = append([]correlate.Rule{own}, shipped...)
			return correlate.Replay(round)
		}
		if a, b := by(false), by(true); !maps.Equal(a, b) {
			t.Fatalf("seed %d: an operator's rule gives %v, a shipped one %v", seed, a, b)
		}
	}
}

// Over random fleets and rules with whens: a replay is a place to rest. Written
// down, asking every alarm again moves none of them, and no alarm ends in its own
// chain.
func TestAReplayIsAPlaceToRest(t *testing.T) {
	t.Parallel()
	rounds := 6000
	if testing.Short() {
		rounds = 1000
	}
	grouped := 0
	for seed := range int64(rounds) {
		rng := rand.New(rand.NewSource(seed))
		edges, alarms := fleet(rng)
		own := mine(low)
		own.TimeLimit = time.Hour
		rules := append([]correlate.Rule{own}, shipped[rng.Intn(len(shipped)+1):]...)
		round := correlate.Round{Rules: rules, Edges: edges, Alarms: alarms}
		for _, a := range alarms {
			round.Raised = append(round.Raised, a.ID)
		}
		at := correlate.Replay(round)
		roots := map[string]string{}
		written := round
		written.Alarms = nil
		for _, a := range alarms {
			a.Root, a.Named, a.Cause = at[a.ID].Root, at[a.ID].Root, at[a.ID].Cause
			roots[a.ID] = a.Root
			if a.Cause.Rule == own.ID {
				grouped++
			}
			written.Alarms = append(written.Alarms, a)
		}
		if id := loops(roots); id != "" {
			t.Fatalf("seed %d: %s's chain never ends: %v", seed, id, roots)
		}
		if moved := correlate.Recheck(written); len(moved) != 0 {
			t.Fatalf("seed %d: asked again after the replay, %v moved\nedges %v", seed, moved, edges)
		}
	}
	if grouped < rounds/10 {
		t.Errorf("the own rule grouped %d alarms in %d fleets: too few to say anything", grouped, rounds)
	}
}

// fleet is a random tree-like fleet, some of it out: each component has one or two
// above it, and its alarm may have a charge saved.
func fleet(rng *rand.Rand) ([]correlate.Edge, []correlate.Alarm) {
	n := 3 + rng.Intn(9)
	var edges []correlate.Edge
	var alarms []correlate.Alarm
	for i := range n {
		c := fmt.Sprintf("c%02d", i)
		for range 1 + rng.Intn(2) {
			if i > 0 {
				edges = append(edges, edge(c, fmt.Sprintf("c%02d", rng.Intn(i)), []string{"network", "ac_power", "video"}[rng.Intn(3)]))
			}
		}
		if rng.Intn(4) > 0 {
			a := gone(c, rng.Intn(1500))
			if rng.Intn(3) > 0 {
				a.Facts = rng.Intn(20)
			}
			alarms = append(alarms, a)
		}
	}
	return edges, alarms
}

// Over random fleets that stand where the rules left them: a change moves what the
// new rules would say, no more, and it is a place to rest. Undone, it all goes back.
func TestAChangeMovesWhatTheNewRulesSay(t *testing.T) {
	t.Parallel()
	rounds := 6000
	if testing.Short() {
		rounds = 1000
	}
	moved := 0
	for seed := range int64(rounds) {
		rng := rand.New(rand.NewSource(seed))
		edges, alarms := fleet(rng)
		own := mine(low)
		own.TimeLimit = time.Hour
		without := shipped[rng.Intn(len(shipped)+1):]
		with := append([]correlate.Rule{own}, without...)
		round := correlate.Round{Rules: without, Edges: edges, Alarms: alarms}
		for _, a := range alarms {
			round.Raised = append(round.Raised, a.ID)
		}
		write := func(to map[string]correlate.Rooting) {
			next := round
			next.Alarms = nil
			for _, a := range round.Alarms {
				if x, ok := to[a.ID]; ok {
					a.Root, a.Named, a.Cause = x.Root, x.Root, x.Cause
				}
				next.Alarms = append(next.Alarms, a)
			}
			round = next
		}
		write(correlate.Replay(round))
		first := round.Alarms
		for _, to := range [][]correlate.Rule{with, without} {
			move := correlate.Change(round, to)
			moved += len(move)
			write(move)
			round.Rules = to
			if again := correlate.Recheck(round); len(again) != 0 {
				t.Fatalf("seed %d: asked again after the change, %v moved", seed, again)
			}
			if again := correlate.Change(round, to); len(again) != 0 {
				t.Fatalf("seed %d: the change made twice moves %v", seed, again)
			}
		}
		for i, a := range round.Alarms {
			if a.Root != first[i].Root {
				t.Fatalf("seed %d: %s is under %q once the rule is off again, and was under %q", seed, a.ID, a.Root, first[i].Root)
			}
		}
	}
	if moved < rounds/10 {
		t.Errorf("%d moves in %d fleets: too few to say anything", moved, rounds)
	}
}
