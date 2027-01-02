package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Taking a network link or a power cord away from a port (#4411, ADR-4411). The due marks of
// what reads it say which ports lost one (lost_ports), so an evaluation closes
// the alarm whose cause is gone, though its clear criteria is not true, as a
// rule does when a value is taken away (#4369).

// readLostPorts reads what the due marks of some series say their components
// lost. Only a series woken past the owner skip can carry any, so the rest cost
// no statement.
func readLostPorts(ctx context.Context, tx pgx.Tx, marks []seriesMark, newest map[seriesMark]newestSample) (map[seriesMark][]string, error) {
	var woken []seriesMark
	for _, m := range marks {
		if newest[m].unparked {
			woken = append(woken, m)
		}
	}
	if len(woken) == 0 {
		return nil, nil
	}
	slices.SortFunc(woken, compareMarks)
	c, l, k, i, s, _ := markColumns(woken, func(seriesMark) time.Time { return time.Time{} })
	rows, err := tx.Query(ctx, `select d.component_id::text, d.lane, d.key, d.instance, d.source, d.lost_ports
		from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[]) w(c, l, k, i, s)
		join component_event_due d on d.component_id = w.c and d.lane = w.l and d.key = w.k and d.instance = w.i and d.source = w.s
		where d.lost_ports is not null`, c, l, k, i, s)
	if err != nil {
		return nil, fmt.Errorf("storage: read the ports that lost a link: %w", err)
	}
	out := map[seriesMark][]string{}
	var m seriesMark
	var lane string
	var ports []string
	if _, err := pgx.ForEachRow(rows, []any{&m.component, &lane, &m.key, &m.instance, &m.source, &ports}, func() error {
		m.lane = rules.Lane(lane)
		out[m] = ports
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read the ports that lost a link: %w", err)
	}
	return out, nil
}

// readsPorts is whether a rule's criteria read what a component is connected to.
func readsPorts(r EventRule) bool {
	raw, err := json.Marshal([]any{r.FireCriteria, r.ClearCriteria})
	return err == nil && strings.Contains(string(raw), "connection_ports")
}

// closeOnLostPorts ends what a rule holds on an instance whose cause went with a
// link: the rule does not trip now, and either the instance is the port that
// lost its link or the rule would trip had the link stayed. It closes at once,
// with ClearReasonLinkEnded, and reports whether it closed anything; else the
// rule is stepped as for any sample. A value that cannot be read closes nothing.
func (p *PG) closeOnLostPorts(ctx context.Context, tx pgx.Tx, r EventRule, o *ruleOwner, instance string, lost []string, h ruleHistory) (bool, error) {
	has := connectedPorts(o.ports)
	var gone []string
	for _, port := range lost {
		// Something else may be on it now.
		if !slices.Contains(has.Network.Source, port) && !slices.Contains(has.ACPower.Source, port) {
			gone = append(gone, port)
		}
	}
	if len(gone) == 0 || !readsPorts(r) {
		return false, nil
	}
	newest, err := p.newestSamples(ctx, tx, r.SampleLane, r.SampleKey, o.comp.ID, instance)
	if err != nil {
		return false, err
	}
	now, decided, value, _ := p.decideObservers(r, o, instance, observerValues(newest), h)
	if !decided || now == rules.Fire {
		return false, nil
	}
	if !slices.Contains(gone, instance) {
		before := *o
		before.ports = slices.Clone(o.ports)
		for _, port := range gone {
			before.ports = append(before.ports, connection.ProtocolNetwork+"/"+port, connection.ProtocolACPower+"/"+port)
		}
		slices.Sort(before.ports)
		if then, ok, _, _ := p.decideObservers(r, &before, instance, observerValues(newest), h); !ok || then != rules.Fire {
			return false, nil
		}
	}
	if w := streakWritesFrom(ctx); w == nil || !w.locked[ruleSeriesLockKey(r.ID, o.comp.ID, instance)] {
		if err := lockRuleSeries(ctx, tx, r.ID, o.comp.ID, instance); err != nil {
			return false, err
		}
	}
	held, err := firingRead(ctx, tx, r, o.comp.ID, instance)
	if err != nil {
		return false, err
	}
	streak, err := loadStreak(ctx, tx, r.ID, o.comp.ID, instance)
	if err != nil {
		return false, err
	}
	if !held.inForce && streak.Pending != rules.Fire {
		return false, nil
	}
	stepRecorded(ctx, rules.Streak{})
	if err := saveStreak(ctx, tx, r.ID, o.comp.ID, instance, rules.Streak{}); err != nil {
		return false, err
	}
	if !held.inForce {
		return true, nil
	}
	if transitionsFrom(ctx) != nil {
		streakWritesFrom(ctx).setFiring(r.ID, o.comp.ID, instance, firingState{})
	} else {
		streakWritesFrom(ctx).forgetFiring(r.ID, o.comp.ID, instance)
	}
	return true, p.endFiring(ctx, tx, "", r, &o.comp, instance, sampled(value),
		clearCause{ClearReasonLinkEnded, "what was connected to the port was taken away"})
}
