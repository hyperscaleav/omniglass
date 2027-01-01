package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// ExportRecheckRoots is the sweep's check of the alarms below a removed
// relationship, by itself.
func (p *PG) ExportRecheckRoots(ctx context.Context) error {
	_, err := p.recheckRoots(ctx, time.Now())
	return err
}

// ExportSharpenReasons is the sweep's check of the reasons read off other
// components, by itself.
func (p *PG) ExportSharpenReasons(ctx context.Context) error {
	return p.sharpenReasons(ctx, time.Now())
}

// ExportRetryCauseChecks runs the failed checks due at now, as the sweep does.
func (p *PG) ExportRetryCauseChecks(ctx context.Context, now time.Time) error {
	return p.retryCauseChecks(ctx, now)
}

// ExportRootRound finds the root of one open alarm as its raise does, and
// takes in the open alarms below it, in a transaction of its own.
func (p *PG) ExportRootRound(ctx context.Context, alarmID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	if _, err := p.rootRoundTx(ctx, tx, []string{alarmID}, true); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ExportRoundTakes is the open alarms the round of one open alarm would lock
// and look at again, in a transaction that is thrown away.
func (p *PG) ExportRoundTakes(ctx context.Context, alarmID string) ([]string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	round, _, err := p.readRound(ctx, tx, []string{alarmID}, true, 0)
	return round.Adopt, err
}

// ExportTendPastCorrelationRules runs the part of the sweep that looks after the earlier
// forms of correlation rules.
func (p *PG) ExportTendPastCorrelationRules(ctx context.Context) error {
	return p.tendPastCorrelationRules(ctx)
}

// ExportLookAtPastRulesAgain makes the next sweep look for earlier forms of correlation
// rules that may go, as it does ten minutes after it last did.
func (p *PG) ExportLookAtPastRulesAgain() { p.pastRulesLooked.Store(0) }

// The limits the docs name.
const (
	ExportPreviewClosedFor = previewClosedFor
)

// ExportPastEdges is the connections a preview reads for the closed alarms of the
// components of, each as text.
func (p *PG) ExportPastEdges(ctx context.Context, from time.Time, of []string, ports bool, read scope.Set) ([]string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	spans, err := pastEdges(ctx, tx, from, of, ports, read)
	out := make([]string, len(spans))
	for i, e := range spans {
		out[i] = fmt.Sprintf("%s under %s by %s, port %q to %q, ended %t", e.Dependent, e.Upstream, e.Protocol, e.Port, e.DependentPort, e.to != nil)
	}
	return out, err
}

// ExportOpenWorld is what a preview for read is given of the open alarms and the
// connections, by the rules as they stand: the components of both, and the alarms
// that could be asked again.
func (p *PG) ExportOpenWorld(ctx context.Context, read scope.Set) (components, adopt []string, err error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now, err := readRuleSet(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	round, _, err := readOpenWorld(ctx, tx, now.rules, true, read)
	for _, e := range round.Edges {
		components = append(components, e.Dependent, e.Upstream)
	}
	for _, a := range round.Alarms {
		components = append(components, a.Component)
	}
	return distinctIDs(components), round.Adopt, err
}
