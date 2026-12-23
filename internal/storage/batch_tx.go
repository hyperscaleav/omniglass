package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// batchTx is an ingest batch's transaction carrying what the batch resolves
// once and every lane reuses (#1274): each owner's primary key, and the
// transaction's clock. LandBatch wraps its transaction in one and hands it to
// the lock pass and every lane writer, which take a pgx.Tx and so need no
// change; ownerArcValue and dbNow recognize it and answer from it.
//
// Both memos answer what the database would: now() is the transaction's start
// time, the same for every statement in it, and an owner's primary key does
// not change within the batch's transaction. A savepoint opened inside a lane
// (tx.Begin) is a plain pgx.Tx and resolves afresh, which is only slower.
type batchTx struct {
	pgx.Tx
	arcs map[string]string
	now  time.Time
	// targeted is the batch's command-targeted property names when its caller
	// carried them (#1299), else as the batch first read them; nil reads them
	// in the transaction.
	targeted map[string]bool
	// writers is each key's resolved writer class, per lane, once the batch
	// has read it (keyWriters), so a tick of many task groups reads a key's
	// calc claims once however many groups carry it (#1582).
	writers map[writeLane]map[string]keyWriterOf
	// bindings is each outpost writer's component, by the name it named, once
	// resolved (outpostBinding).
	bindings map[string]string
	// The locks the batch took up front for every lane (lockGroups, #1928),
	// so a lane writer's own take of one is skipped rather than repeated:
	// ruleKeys is every sample key whose enabled event rules it read FOR
	// SHARE, rules those rules by key, marked each writer rule's calc marks
	// (by the rule a write excepts), and series each property series lock.
	// Only the batch's own transaction records them, never a savepoint, so a
	// rolled-back savepoint never leaves a lock recorded that it released:
	// lockGroups refuses a batchTx whose sp is set.
	sp bool
	// notedRecords is whether the batch noted every record its rows are kept
	// under (noteLandedRecords), so no lane notes its own again.
	notedRecords bool
	ruleKeys     map[string]bool
	rules        map[string][]EventRule
	marked       map[string]*calcMarks
	series       map[string]bool
	// lane is the metric lane's days, as the series read takes them, once the
	// batch has read them (metricLaneOf).
	lane map[string]string
}

func newBatchTx(tx pgx.Tx) *batchTx {
	return &batchTx{Tx: tx, arcs: map[string]string{}, writers: map[writeLane]map[string]keyWriterOf{}, bindings: map[string]string{},
		ruleKeys: map[string]bool{}, rules: map[string][]EventRule{}, marked: map[string]*calcMarks{}, series: map[string]bool{}, lane: map[string]string{}}
}

// savepoint is sp, a savepoint opened in b, answering from b's memos: what
// the batch resolved holds inside it, and what the savepoint resolves holds
// for the batch (a read a rolled-back savepoint made is still the
// transaction's answer).
func (b *batchTx) savepoint(sp pgx.Tx) *batchTx {
	return &batchTx{Tx: sp, sp: true, notedRecords: b.notedRecords, arcs: b.arcs, now: b.now, targeted: b.targeted, writers: b.writers, bindings: b.bindings,
		ruleKeys: b.ruleKeys, rules: b.rules, marked: b.marked, series: b.series, lane: b.lane}
}

// heldRules is the enabled event rules reading keys, when the batch already
// read every one of them FOR SHARE.
func (b *batchTx) heldRules(keys []string) (map[string][]EventRule, bool) {
	byKey := map[string][]EventRule{}
	for _, k := range keys {
		if !b.ruleKeys[k] {
			return nil, false
		}
		if rs := b.rules[k]; len(rs) > 0 {
			byKey[k] = rs
		}
	}
	return byKey, true
}

// heldMarks reports whether the batch already marked every sample in marks
// for the writer rule exceptRule.
func (b *batchTx) heldMarks(marks *calcMarks, exceptRule string) bool {
	held := b.marked[exceptRule]
	if held == nil {
		return false
	}
	for owner, ks := range marks.keys {
		for k := range ks {
			if !held.keys[owner][k] {
				return false
			}
		}
	}
	for owner, ks := range marks.systems {
		for k := range ks {
			if !held.systems[owner][k] {
				return false
			}
		}
	}
	return true
}

// heldSeries reports whether the batch already holds every property series
// lock in keys.
func (b *batchTx) heldSeries(keys []string) bool {
	for _, k := range keys {
		if !b.series[k] {
			return false
		}
	}
	return true
}

// arc resolves an owner's primary key once per batch.
func (b *batchTx) arc(ctx context.Context, p *PG, ownerKind, ownerRef string) (string, error) {
	k := ownerKind + "\x00" + ownerRef
	if v, ok := b.arcs[k]; ok {
		return v, nil
	}
	v, err := p.ownerArcValue(ctx, b.Tx, ownerKind, ownerRef)
	if err != nil {
		return "", err
	}
	b.arcs[k] = v
	return v, nil
}

// clock reads the transaction's now once per batch.
func (b *batchTx) clock(ctx context.Context) (time.Time, error) {
	if b.now.IsZero() {
		now, err := dbNow(ctx, b.Tx)
		if err != nil {
			return time.Time{}, err
		}
		b.now = now
	}
	return b.now, nil
}

// metricLaneOf is metricLane read once per landing batch: the marking of each
// lane compares a sample with the series' newest through the series read,
// which takes the lane's days.
func (p *PG) metricLaneOf(ctx context.Context, tx pgx.Tx) (string, error) {
	b, ok := tx.(*batchTx)
	if ok {
		if d, ok := b.lane["days"]; ok {
			return d, nil
		}
	}
	d, err := p.metricLane(ctx, tx)
	if err == nil && ok {
		b.lane["days"] = d
	}
	return d, err
}

// arcRef is one owner reference a write names: its kind and its reference.
type arcRef struct{ kind, ref string }

// ownerArcs resolves many owner references to their arc values (#3419): the
// uuid references of components, systems and locations in one statement per
// kind, each existing id its own arc, as ownerArcValue resolves one; every
// other reference (a name, an address, an outpost, an id that matches
// nothing) through ownerArcValue, so its answer and its error are that
// path's. A batch transaction keeps what it resolved for its later writes.
func (p *PG) ownerArcs(ctx context.Context, q querier, refs []arcRef) (map[arcRef]string, error) {
	out := make(map[arcRef]string, len(refs))
	b, _ := q.(*batchTx)
	byKind := map[string][]string{}
	for _, r := range refs {
		if _, done := out[r]; done {
			continue
		}
		if b != nil {
			if v, ok := b.arcs[r.kind+"\x00"+r.ref]; ok {
				out[r] = v
				continue
			}
		}
		switch r.kind {
		case "component", "system", "location":
			if isUUID(r.ref) {
				byKind[r.kind] = append(byKind[r.kind], r.ref)
			}
		}
	}
	for _, kind := range []string{"component", "system", "location"} {
		ids := distinctIDs(byKind[kind])
		if len(ids) == 0 {
			continue
		}
		rows, err := q.Query(ctx, `select id::text from `+kind+` where id = any($1::uuid[])`, ids)
		if err != nil {
			return nil, fmt.Errorf("storage: resolve %d %s owners: %w", len(ids), kind, err)
		}
		found, err := scanNames(rows, kind+" owners")
		if err != nil {
			return nil, err
		}
		for _, id := range found {
			out[arcRef{kind, id}] = id
			if b != nil {
				b.arcs[kind+"\x00"+id] = id
			}
		}
	}
	for _, r := range refs {
		if _, done := out[r]; done {
			continue
		}
		v, err := p.ownerArcValue(ctx, q, r.kind, r.ref)
		if err != nil {
			return nil, err
		}
		out[r] = v
	}
	return out, nil
}
