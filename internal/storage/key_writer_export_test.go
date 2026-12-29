package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/jackc/pgx/v5"
)

// SampleWritePaths is the registry of every gateway function that lands a
// sample or an event row, each with the writers it speaks for (ADR-0161).
// TestEverySampleWritePathAdmitsItsWriter reads every insert into metric,
// property and event from this package's source and fails on a function
// missing here or missing its admitWrites call; TestWriterMismatchRefused
// drives every entry with a writer its key's class does not admit. A new write
// path is registered here, with a refusal case there, or both fail.
var SampleWritePaths = map[string][]writerclass.Writer{
	"writeMetricSets":       {writerclass.Outpost, writerclass.Push, writerclass.Fanout, writerclass.CalcRule},
	"writePropertySets":     {writerclass.Outpost, writerclass.Push, writerclass.Fanout, writerclass.CalcRule},
	"writeEventSets":        {writerclass.Outpost, writerclass.Push, writerclass.Fanout},
	"recordHealthMany":      {writerclass.Process},
	"landOwnerHistory":      {writerclass.Process},
	"recordIssue":           {writerclass.Command},
	"writeReplyObservation": {writerclass.CommandReply},
	"writeLifecycleEvent":   {writerclass.Command},
	"setPropertyTx":         {writerclass.Operator},
	"ClearProperty":         {writerclass.Operator},
	"RetryEndpoint":         {writerclass.KeyPin},
	"writeRuleEvent":        {writerclass.EventRule},
	"writeSystemRuleEvent":  {writerclass.EventRule},
	"writeRuleEvents":       {writerclass.EventRule},
	"writeSystemRuleEvents": {writerclass.EventRule},
	"writeHandAlarmEvent":   {writerclass.HandAlarm},
	"LandSeededAlarms":      {writerclass.EventRule},
}

// WriteMetricAsRule writes evs through the metric sample path as the calc rule
// ruleID's tick would, in its own transaction.
func (p *PG) WriteMetricAsRule(ctx context.Context, ruleID string, evs []MetricSampleWrite) error {
	return p.sampleWrite(ctx, "write as rule", func(ctx context.Context, tx pgx.Tx) error {
		return p.writeMetricSamples(ctx, tx, calcWriter(&sampleLineage{ruleID: ruleID, ruleName: "test", version: 1}), evs)
	})
}

// WritePropertyAsRule is WriteMetricAsRule on the property lane.
func (p *PG) WritePropertyAsRule(ctx context.Context, ruleID string, evs []PropertySampleWrite) error {
	return p.sampleWrite(ctx, "write as rule", func(ctx context.Context, tx pgx.Tx) error {
		return p.writePropertySamples(ctx, tx, calcWriter(&sampleLineage{ruleID: ruleID, ruleName: "test", version: 1}), evs, false)
	})
}

// WriteReplyObservation records value as a command reply's observation of key
// on a component, as settleFromResponse does.
func (p *PG) WriteReplyObservation(ctx context.Context, componentID, key, instance, value string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := writeReplyObservation(ctx, tx, "component", componentID, key, instance, value, "tcp", "", time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// WriteRuleEvent records the event rule ruleID's event of eventType on a
// component, as the rule engine's transition does.
func (p *PG) WriteRuleEvent(ctx context.Context, ruleID, eventType, componentID, instance string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r := EventRule{ID: ruleID, Name: "test-rule", SampleKey: "video-input", Version: 1}
	if err := writeRuleEvent(ctx, tx, r, eventType, &Component{ID: componentID, Name: "test"}, instance, "", transitionSample{}, clearCause{}, eventMark{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// WriteSystemRuleEvent records a system event rule's event of eventType on a
// system, as the rule sweep's transition does.
func (p *PG) WriteSystemRuleEvent(ctx context.Context, eventType, systemID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := writeSystemRuleEvent(ctx, tx, &SystemEventRule{Name: "test-rule"}, eventType, systemID, "", nil, "", eventMark{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AdmitWrite holds one write of key by writer to the gateway's check, outside
// any write path: what a path speaking for writer would be told.
func (p *PG) AdmitWrite(ctx context.Context, lane string, writer writerclass.Writer, key, instance string) error {
	switch writeLane(lane) {
	case writeMetric, writeProperty, writeEvent:
	default:
		return fmt.Errorf("unknown lane %q", lane)
	}
	return admitWrites(ctx, p.pool, writeLane(lane), gatewayWriter(writer), []keyedWrite{{key: key, instance: instance}})
}

// WriteRuleEvents records a rule's fire event of eventType on a component as a
// set-based batch's write does.
func (p *PG) WriteRuleEvents(ctx context.Context, ruleID, eventType, componentID, instance string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r := EventRule{ID: ruleID, Name: "test-rule", SampleKey: "video-input", Version: 1}
	if err := writeRuleEvents(ctx, tx, []compEvent{{r: r, typ: eventType, compID: componentID, instance: instance}}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// WriteSystemRuleEvents records a system rule's event of eventType on a system
// as a set-based batch's write does, refusing as a strict write does.
func (p *PG) WriteSystemRuleEvents(ctx context.Context, eventType, systemID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := writeSystemRuleEvents(ctx, tx, []sysEvent{{r: &SystemEventRule{Name: "test-rule"}, typ: eventType, sys: systemID, strict: true}}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
