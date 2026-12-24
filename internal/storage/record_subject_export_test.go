package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// ExportWaitRecordValues waits until every value a link covers has its
// subject.
func ExportWaitRecordValues(p *PG) { p.waitRecordValues(false) }

// ExportEvaluationWait sets how long this gateway waits out the evaluations in
// flight before it leaves a look for a later pass.
func ExportEvaluationWait(p *PG, d time.Duration) { p.evaluationWait.Store(int64(d)) }

// ExportHoldRecordValues keeps the filling in from starting until the function
// it returns is called.
func ExportHoldRecordValues(p *PG) (release func()) {
	set := func(closed bool) {
		p.settler.mu.Lock()
		p.settler.closed = closed
		p.settler.mu.Unlock()
	}
	set(true)
	return func() { set(false) }
}

// ExportMoveValuesOnce moves one slice of what links left to move.
func ExportMoveValuesOnce(ctx context.Context, p *PG) error {
	_, err := p.moveValues(ctx, "")
	return err
}

// ExportPropertyNow is what a rule on the property reads of the component now.
func ExportPropertyNow(ctx context.Context, p *PG, key, componentID string) (string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now, err := newestOfSeries(ctx, tx, rules.LaneProperty, key, componentID, "", "")
	var out []string
	for _, s := range now {
		out = append(out, fmt.Sprint(s.value))
	}
	return strings.Join(out, ","), err
}
