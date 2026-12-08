package storage

import (
	"context"
	"fmt"
	"strconv"
	"time"
)

// The evaluation pipeline's freshness (#3363, #3249): what a skipped
// evaluation cannot show by writing a row. A holder stamps a last pass on each
// partition it holds, coalesced like every live stamp (liveStamp, at most one
// write per liveStampEvery), and a pass that only skipped stamps too, so a
// partition read as fresh is one a holder passed, not one that happened to
// change. Pass lag is now minus that stamp; the oldest unspent due mark of
// each kind says how far behind the work itself runs.

// partitionPass is the last-pass stamp: one row per partition.
var partitionPass = liveStamp{table: "evaluation_partition_pass", key: "partition", at: "passed_at", keyType: "integer"}

// Due mark kinds, the instance of the oldest-mark-age metric.
const (
	MarkKindCalcComponent  = "calc-component"
	MarkKindCalcSystem     = "calc-system"
	MarkKindComponentEvent = "component-event"
	MarkKindSystemEvent    = "system-event"
)

// MarkKinds are the kinds of durable due mark, in report order.
func MarkKinds() []string {
	return []string{MarkKindCalcComponent, MarkKindCalcSystem, MarkKindComponentEvent, MarkKindSystemEvent}
}

// heldPartitionList is the partitions this process holds now, as numbers.
func (p *PG) heldPartitionList() []int {
	parts, all := p.HeldPartitions()
	if !all {
		return parts
	}
	out := make([]int, PartitionCount)
	for i := range out {
		out[i] = i
	}
	return out
}

// StampPass records, by the database's clock, a completed pass over every
// partition this process holds: one coalesced statement, a write only for a
// partition not stamped within liveStampEvery.
func (p *PG) StampPass(ctx context.Context) error {
	parts := p.heldPartitionList()
	if len(parts) == 0 {
		return nil
	}
	ids := make([]string, len(parts))
	for i, n := range parts {
		ids[i] = strconv.Itoa(n)
	}
	if err := partitionPass.stamp(ctx, p.pool, ids, liveStampEvery); err != nil {
		return fmt.Errorf("storage: stamp the evaluation pass: %w", err)
	}
	return nil
}

// PartitionPassLags is each stamped partition's pass lag: the database's now
// minus the partition's last pass. A partition never stamped has no row.
func (p *PG) PartitionPassLags(ctx context.Context) (map[int]time.Duration, error) {
	rows, err := p.pool.Query(ctx, `select partition, greatest(extract(epoch from now() - passed_at), 0)::float8 from evaluation_partition_pass`)
	if err != nil {
		return nil, fmt.Errorf("storage: partition pass lag: %w", err)
	}
	defer rows.Close()
	out := map[int]time.Duration{}
	for rows.Next() {
		var n int
		var secs float64
		if err := rows.Scan(&n, &secs); err != nil {
			return nil, err
		}
		out[n] = time.Duration(secs * float64(time.Second))
	}
	return out, rows.Err()
}

// OldestDueMarkAges is the age of the oldest unspent due mark of each kind
// (MarkKinds), zero for a kind with none: one statement, each read the head
// of the mark table's time index.
func (p *PG) OldestDueMarkAges(ctx context.Context) (map[string]time.Duration, error) {
	var comp, sys, ev, sysEv *float64
	if err := p.pool.QueryRow(ctx, `select
		(select extract(epoch from now() - min(marked_at)) from component_calc_rule_pending),
		(select extract(epoch from now() - min(marked_at)) from system_calc_rule_pending),
		(select extract(epoch from now() - min(marked_at)) from component_event_due where marked_at < 'infinity'),
		(select extract(epoch from now() - min(marked_at)) from system_event_rule_due)`).Scan(&comp, &sys, &ev, &sysEv); err != nil {
		return nil, fmt.Errorf("storage: oldest due mark: %w", err)
	}
	age := func(s *float64) time.Duration {
		if s == nil || *s < 0 {
			return 0
		}
		return time.Duration(*s * float64(time.Second))
	}
	return map[string]time.Duration{
		MarkKindCalcComponent: age(comp), MarkKindCalcSystem: age(sys),
		MarkKindComponentEvent: age(ev), MarkKindSystemEvent: age(sysEv),
	}, nil
}
