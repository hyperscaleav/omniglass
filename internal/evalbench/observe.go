package evalbench

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The outcome observer: a scripted change sets what a rule should read once
// it has evaluated the sample that carries it (a firing started or ended, a
// calc output holding the sample's value). After every phase of the loop it
// reads, on a connection of its own, the outcomes still awaited, and an
// outcome reached is timed from the commit of the batch that carried its
// change to the end of the phase after which it was seen. An outcome
// reached in the batch's own transaction (a rule evaluated at ingest) times as
// zero.

// expectation is one awaited outcome.
type expectation struct {
	kind       storage.EvalKind
	rule       string
	owner      string
	wantFiring bool
	wantValue  float64
	committed  time.Time
	// sustain is how long the rule holds the change before its outcome:
	// the fire sustain for a firing, the clear sustain for its end, none
	// for a calc (#3454). Lateness is the latency past it.
	sustain time.Duration
	// burst marks an outcome a burst's second set (#3391), whose latest
	// arrival is the time the burst took to drain.
	burst bool
	// unit and level are the unit whose change set it and the level it
	// changed to, sec the stream second it landed in: what the listing of
	// outcomes never reached names (#3476).
	unit, level, sec int
}

type outcomeKey struct {
	kind        storage.EvalKind
	rule, owner string
}

// outcomes are the awaited outcomes and the latencies of those reached,
// shared by the loop's goroutines under mu.
type outcomes struct {
	mu         sync.Mutex
	pending    map[outcomeKey]expectation
	latency    map[storage.EvalKind][]time.Duration
	late       map[storage.EvalKind][]time.Duration
	superseded map[storage.EvalKind]int
	// burstN and burstDrain are the burst's outcomes reached and the
	// longest of their latencies.
	burstN     int
	burstDrain time.Duration
	// log is every outcome reached, for the stages (stages.go).
	log []reachedRec
}

func newOutcomes() *outcomes {
	return &outcomes{pending: map[outcomeKey]expectation{}, latency: map[storage.EvalKind][]time.Duration{}, late: map[storage.EvalKind][]time.Duration{},
		superseded: map[storage.EvalKind]int{}}
}

// expect awaits e; one still awaited for the same rule and owner is
// superseded, as the later change overtook it.
func (o *outcomes) expect(e expectation) {
	o.mu.Lock()
	defer o.mu.Unlock()
	k := outcomeKey{e.kind, e.rule, e.owner}
	if _, ok := o.pending[k]; ok {
		o.superseded[e.kind]++
	}
	o.pending[k] = e
}

// len is how many outcomes are awaited.
func (o *outcomes) len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.pending)
}

// burstUnresolved counts the burst's outcomes still awaited.
func (o *outcomes) burstUnresolved() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, e := range o.pending {
		if e.burst {
			n++
		}
	}
	return n
}

// unresolved counts the awaited outcomes by kind.
func (o *outcomes) unresolved() map[storage.EvalKind]int {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := map[storage.EvalKind]int{}
	for k := range o.pending {
		out[k.kind]++
	}
	return out
}

// reached times every pending outcome now read as wanted, at phaseEnd.
func (o *outcomes) reached(firing map[outcomeKey]bool, values map[outcomeKey]float64, phaseEnd time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.reachedOf(o.pending, firing, values, nil, phaseEnd)
}

// reachedOf times the outcomes of snap, a copy of pending the state was read
// for, that are still awaited as they were and read as wanted. One a later
// change replaced after the read is left for a later read. Under mu.
// at is the start of the transaction that wrote each outcome, where the row
// stores it.
func (o *outcomes) reachedOf(snap map[outcomeKey]expectation, firing map[outcomeKey]bool, values map[outcomeKey]float64, at map[outcomeKey]time.Time, phaseEnd time.Time) {
	for k, e := range snap {
		if cur, ok := o.pending[k]; !ok || cur != e {
			continue
		}
		var ok bool
		switch k.kind {
		case storage.EvalComponentEvent, storage.EvalSystemEvent:
			ok = firing[k] == e.wantFiring
		default:
			v, have := values[k]
			ok = have && math.Abs(v-e.wantValue) < 1e-9
		}
		if ok {
			seen := phaseEnd
			if k.kind == storage.EvalComponentCalc || k.kind == storage.EvalSystemCalc {
				// A calc value is timed at its row's computed_at, the start of
				// the drain's transaction that wrote it, not at the read after
				// the tick's later phases. One outside the commit and the read is
				// another clock's, and the read stands.
				if t := at[k]; !t.Before(e.committed) && !t.After(phaseEnd) {
					seen = t
				}
			}
			d := max(0, seen.Sub(e.committed))
			o.latency[k.kind] = append(o.latency[k.kind], d)
			if !e.burst {
				// A burst's outcomes are timed by its drain (BurstFigures).
				o.late[k.kind] = append(o.late[k.kind], max(0, d-e.sustain))
			}
			if e.burst {
				o.burstN++
				o.burstDrain = max(o.burstDrain, d)
			}
			o.log = append(o.log, reachedRec{kind: k.kind, committed: e.committed, seen: seen, sustain: e.sustain, wantFiring: e.wantFiring,
				txn: at[k], burst: e.burst})
			delete(o.pending, k)
		}
	}
}

// read reads the current state of the outcomes in snap: the firings of the
// event rules, the values of the calc rules, and when the transaction that
// wrote each firing or value started.
func read(ctx context.Context, conn *pgx.Conn, snap map[outcomeKey]expectation) (map[outcomeKey]bool, map[outcomeKey]float64, map[outcomeKey]time.Time, error) {
	ids := map[storage.EvalKind][2][]string{}
	for k := range snap {
		v := ids[k.kind]
		v[0], v[1] = append(v[0], k.rule), append(v[1], k.owner)
		ids[k.kind] = v
	}
	firing := map[outcomeKey]bool{}
	values := map[outcomeKey]float64{}
	at := map[outcomeKey]time.Time{}
	for kind, v := range ids {
		var q string
		switch kind {
		case storage.EvalComponentEvent:
			q = `select f.rule_id::text, f.component_id::text, '', max(f.since) from component_event_rule_firing f
				join unnest($1::uuid[], $2::uuid[]) as k(r, o) on f.rule_id = k.r and f.component_id = k.o group by 1, 2`
		case storage.EvalSystemEvent:
			q = `select f.rule_id::text, f.system_id::text, '', max(f.since) from system_event_rule_firing f
				join unnest($1::uuid[], $2::uuid[]) as k(r, o) on f.rule_id = k.r and f.system_id = k.o group by 1, 2`
		case storage.EvalComponentCalc:
			q = `select s.rule_id::text, s.component_id::text, coalesce(s.value #>> '{}', ''), s.computed_at from component_calc_rule_state s
				join unnest($1::uuid[], $2::uuid[]) as k(r, o) on s.rule_id = k.r and s.component_id = k.o`
		case storage.EvalSystemCalc:
			q = `select s.rule_id::text, s.system_id::text, coalesce(s.value #>> '{}', ''), s.computed_at from system_calc_rule_state s
				join unnest($1::uuid[], $2::uuid[]) as k(r, o) on s.rule_id = k.r and s.system_id = k.o`
		}
		rows, err := conn.Query(ctx, q, v[0], v[1])
		if err != nil {
			return nil, nil, nil, fmt.Errorf("evalbench: read outcomes (%s): %w", kind, err)
		}
		for rows.Next() {
			var rule, owner, val string
			var ts time.Time
			if err := rows.Scan(&rule, &owner, &val, &ts); err != nil {
				rows.Close()
				return nil, nil, nil, err
			}
			k := outcomeKey{kind, rule, owner}
			at[k] = ts
			if kind == storage.EvalComponentEvent || kind == storage.EvalSystemEvent {
				firing[k] = true
			} else if f, err := strconv.ParseFloat(val, 64); err == nil {
				values[k] = f
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, nil, err
		}
	}
	return firing, values, at, nil
}

// observe reads the awaited outcomes and times those reached at phaseEnd.
func (o *outcomes) observe(ctx context.Context, conn *pgx.Conn, phaseEnd time.Time) error {
	o.mu.Lock()
	snap := make(map[outcomeKey]expectation, len(o.pending))
	for k, e := range o.pending {
		snap[k] = e
	}
	o.mu.Unlock()
	if len(snap) == 0 {
		return nil
	}
	firing, values, at, err := read(ctx, conn, snap)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.reachedOf(snap, firing, values, at, phaseEnd)
	return nil
}

// expectationsOf are the outcomes a unit's change at level awaits.
func expectationsOf(f *Fleet, u Unit, level int, churn bool, committed time.Time) []expectation {
	var out []expectation
	for _, fe := range u.Firing {
		if churn || level >= len(fe.Want) || fe.Want[level] < 0 {
			continue
		}
		sus := f.Sustains[fe.Rule][1]
		if fe.Want[level] == 1 {
			sus = f.Sustains[fe.Rule][0]
		}
		out = append(out, expectation{kind: fe.Kind, rule: fe.Rule, owner: fe.Owner, wantFiring: fe.Want[level] == 1, committed: committed,
			sustain: time.Duration(sus * float64(time.Second))})
	}
	for _, ce := range u.Calc {
		s := f.Series[ce.Series]
		if level >= len(s.Num) {
			continue
		}
		out = append(out, expectation{kind: ce.Kind, rule: ce.Rule, owner: ce.Owner, wantValue: s.Num[level], committed: committed})
	}
	return out
}

// awaited is a copy of the outcomes still awaited, in a stable order.
func (o *outcomes) awaited() []expectation {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]expectation, 0, len(o.pending))
	for _, e := range o.pending {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b expectation) int {
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.rule, b.rule), cmp.Compare(a.owner, b.owner))
	})
	return out
}

// awaitedLines names each outcome still awaited (#3476): its kind, rule,
// owner, the unit's series (key and instance) and the level the change set,
// the firing or value it wants, the second its sample landed and when its
// batch committed.
func awaitedLines(f *Fleet, es []expectation) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		u := f.Units[e.unit]
		var series []string
		for _, si := range u.Series {
			s := f.Series[si]
			series = append(series, s.Key+"@"+cmp.Or(s.Instance, "-"))
		}
		want := fmt.Sprintf("value %v", e.wantValue)
		if e.kind == storage.EvalComponentEvent || e.kind == storage.EvalSystemEvent {
			want = "clear"
			if e.wantFiring {
				want = "fire"
			}
		}
		out = append(out, fmt.Sprintf("%s rule %s on %s (%s), unit %d [%s] to level %d: want %s, from second %d committed %s, burst %v",
			e.kind, e.rule, e.owner, u.OwnerName, e.unit, strings.Join(series, " "), e.level, want, e.sec, e.committed.Format(time.RFC3339Nano), e.burst))
	}
	return out
}
