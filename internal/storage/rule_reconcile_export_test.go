package storage

import (
	"errors"
	"sync"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// ExportRuleMarks reads a reconcile state's two marks, oldest first: how far
// the passes have read, which nothing a pass returns reports.
func ExportRuleMarks(st *RuleReconcileState) [2]RuleMark { return st.marks }

// ExportSeriesNewestSQL is the statement that reads one series' newest sample
// on a lane, parameterized ($1 component, $2 type id, $3 instance), so a test
// can EXPLAIN exactly what the reconcile and sweep run.
func ExportSeriesNewestSQL(lane string) string {
	return seriesNewestSQL(rules.Lane(lane), "$1::uuid", "$2::uuid", "$3", "14")
}

// ExportPropertyNewestSQL is the first of the two an evaluation asks on the
// property lane, with the same parameters.
func ExportPropertyNewestSQL() string { return propertyNewestSQL() }

// SetRulePreviewRowCap lowers the preview's row cap for a test and returns
// the restore.
func SetRulePreviewRowCap(n int) func() {
	was := rulePreviewRowCap
	rulePreviewRowCap = n
	return func() { rulePreviewRowCap = was }
}

// ExportPreviewSQL is a preview's per-series statement on a lane, by part
// (instances, seed, window), so a test can EXPLAIN what a preview runs.
func ExportPreviewSQL(lane, part string) string {
	switch part {
	case "instances":
		return previewInstancesSQL(rules.Lane(lane), "14")
	case "seed":
		return previewSeedSQL(rules.Lane(lane), "14")
	}
	return previewWindowSQL(rules.Lane(lane), "14")
}

// ExportLatestPerInstanceSQL is the multi-instance current-value read
// (ADR-0456) on the component arc, for its plan test.
func ExportLatestPerInstanceSQL(lane string) string {
	if lane == "metric" {
		return latestObservedMetricPerInstanceSQL("14")
	}
	return latestObservedPerInstanceSQL(lane, declaredCurrentExpr, "component_id")
}

// ExportToldSQL is reconciliation's told read on the component arc ($1 owner
// kind, $2 arc, $3 key), for its plan test.
func ExportToldSQL() string { return latestIntendedSQL("component_id") }

// ExportSeriesKeysSQL exposes the properties read's key discovery for an arc
// column, so a test can explain it.
func ExportSeriesKeysSQL(col string) string { return seriesKeysSQL(col) }

// ExportToldSQLFor is ExportToldSQL on any arc column.
func ExportToldSQLFor(col string) string { return latestIntendedSQL(col) }

// ExportRuleMarksSQL is the reconcile's marks read ($1 the metric lane's
// lower mark), so a test can EXPLAIN it.
const ExportRuleMarksSQL = ruleMarksSQL

// ExportRuleCandidatesSQL is the reconcile's candidates scan on a lane ($1
// the lane, $2 and $3 the id window), so a test can EXPLAIN it.
func ExportRuleCandidatesSQL(lane string) string { return ruleCandidatesSQL(rules.Lane(lane), "14") }

// ExportRuleWindowSQL is a windowed rule's window read ($1 component, $2 key,
// $3 instance, $4 bucket seconds, $5 buckets, $6 samples a bucket), so a
// test can EXPLAIN it.
var ExportRuleWindowSQL = ruleWindowSQL

// ExportWindowBucketSamples is the most samples a window's bucket reads.
const ExportWindowBucketSamples = windowBucketSamples

// ExportFailEvaluation makes every evaluation of the given instance fail, as a
// deadlock would, until the returned release is called. Instances are unique
// to a test, so parallel tests do not see each other's faults.
func ExportFailEvaluation(instance string) (release func()) {
	faults.Store(instance, true)
	evaluateFault.Store(&evaluateFaultFn)
	return func() { faults.Delete(instance) }
}

// ExportBeforeEvaluation runs fn once, just before the first evaluation of
// the given instance, inside that evaluation's transaction: a test's way to
// land a sample between an evaluation's read of the newest sample and its
// decision. Instances are unique to a test.
func ExportBeforeEvaluation(instance string, fn func()) {
	before.Store(instance, fn)
	evaluateFault.Store(&evaluateFaultFn)
}

var faults, before sync.Map

var evaluateFaultFn = func(_, instance string) error {
	if fn, ok := before.LoadAndDelete(instance); ok {
		fn.(func())()
	}
	if _, ok := faults.Load(instance); ok {
		return errors.New("injected evaluation failure")
	}
	return nil
}
