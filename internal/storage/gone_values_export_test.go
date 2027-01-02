package storage

// ExportStopRecordValues has this gateway start no more passes over the work
// written down, as a server that stops right after a write does.
func ExportStopRecordValues(p *PG) { p.waitRecordValues(true) }

// ExportRuleSeriesLockKey is the lock one rule's series of a component takes.
func ExportRuleSeriesLockKey(rule, component, instance string) string {
	return ruleSeriesLockKey(rule, component, instance)
}
