package evalbench

import (
	"context"
	"fmt"
	"math"
	"strconv"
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
// reached in the batch's own transaction (a rule judged at ingest) times as
// zero.

// expectation is one awaited outcome.
type expectation struct {
	kind       storage.EvalKind
	rule       string
	owner      string
	wantFiring bool
	wantValue  float64
	committed  time.Time
}

type outcomeKey struct {
	kind        storage.EvalKind
	rule, owner string
}

// outcomes are the awaited outcomes and the latencies of those reached.
type outcomes struct {
	pending    map[outcomeKey]expectation
	latency    map[storage.EvalKind][]time.Duration
	superseded map[storage.EvalKind]int
}

func newOutcomes() *outcomes {
	return &outcomes{pending: map[outcomeKey]expectation{}, latency: map[storage.EvalKind][]time.Duration{},
		superseded: map[storage.EvalKind]int{}}
}

// expect awaits e; one still awaited for the same rule and owner is
// superseded, as the later change overtook it.
func (o *outcomes) expect(e expectation) {
	k := outcomeKey{e.kind, e.rule, e.owner}
	if _, ok := o.pending[k]; ok {
		o.superseded[e.kind]++
	}
	o.pending[k] = e
}

// reached times every pending outcome now read as wanted, at phaseEnd.
func (o *outcomes) reached(firing map[outcomeKey]bool, values map[outcomeKey]float64, phaseEnd time.Time) {
	for k, e := range o.pending {
		var ok bool
		switch k.kind {
		case storage.EvalComponentEvent, storage.EvalSystemEvent:
			ok = firing[k] == e.wantFiring
		default:
			v, have := values[k]
			ok = have && math.Abs(v-e.wantValue) < 1e-9
		}
		if ok {
			o.latency[k.kind] = append(o.latency[k.kind], max(0, phaseEnd.Sub(e.committed)))
			delete(o.pending, k)
		}
	}
}

// read reads the awaited outcomes' current state: the firings of the event
// rules, the values of the calc rules.
func (o *outcomes) read(ctx context.Context, conn *pgx.Conn) (map[outcomeKey]bool, map[outcomeKey]float64, error) {
	ids := map[storage.EvalKind][2][]string{}
	for k := range o.pending {
		v := ids[k.kind]
		v[0], v[1] = append(v[0], k.rule), append(v[1], k.owner)
		ids[k.kind] = v
	}
	firing := map[outcomeKey]bool{}
	values := map[outcomeKey]float64{}
	for kind, v := range ids {
		var q string
		switch kind {
		case storage.EvalComponentEvent:
			q = `select distinct f.rule_id::text, f.component_id::text, '' from component_event_rule_firing f
				join unnest($1::uuid[], $2::uuid[]) as k(r, o) on f.rule_id = k.r and f.component_id = k.o`
		case storage.EvalSystemEvent:
			q = `select distinct f.rule_id::text, f.system_id::text, '' from system_event_rule_firing f
				join unnest($1::uuid[], $2::uuid[]) as k(r, o) on f.rule_id = k.r and f.system_id = k.o`
		case storage.EvalComponentCalc:
			q = `select s.rule_id::text, s.component_id::text, coalesce(s.value #>> '{}', '') from component_calc_rule_state s
				join unnest($1::uuid[], $2::uuid[]) as k(r, o) on s.rule_id = k.r and s.component_id = k.o`
		case storage.EvalSystemCalc:
			q = `select s.rule_id::text, s.system_id::text, coalesce(s.value #>> '{}', '') from system_calc_rule_state s
				join unnest($1::uuid[], $2::uuid[]) as k(r, o) on s.rule_id = k.r and s.system_id = k.o`
		}
		rows, err := conn.Query(ctx, q, v[0], v[1])
		if err != nil {
			return nil, nil, fmt.Errorf("evalbench: read outcomes (%s): %w", kind, err)
		}
		for rows.Next() {
			var rule, owner, val string
			if err := rows.Scan(&rule, &owner, &val); err != nil {
				rows.Close()
				return nil, nil, err
			}
			k := outcomeKey{kind, rule, owner}
			if kind == storage.EvalComponentEvent || kind == storage.EvalSystemEvent {
				firing[k] = true
			} else if f, err := strconv.ParseFloat(val, 64); err == nil {
				values[k] = f
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	return firing, values, nil
}

// observe reads the awaited outcomes and times those reached at phaseEnd.
func (o *outcomes) observe(ctx context.Context, conn *pgx.Conn, phaseEnd time.Time) error {
	if len(o.pending) == 0 {
		return nil
	}
	firing, values, err := o.read(ctx, conn)
	if err != nil {
		return err
	}
	o.reached(firing, values, phaseEnd)
	return nil
}

// expectationsOf are the outcomes a unit's change at level awaits.
func expectationsOf(f *Fleet, u Unit, level int, committed time.Time) []expectation {
	var out []expectation
	for _, fe := range u.Firing {
		if level >= len(fe.Want) || fe.Want[level] < 0 {
			continue
		}
		out = append(out, expectation{kind: fe.Kind, rule: fe.Rule, owner: fe.Owner, wantFiring: fe.Want[level] == 1, committed: committed})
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
