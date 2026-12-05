package storage

// ExportHealthLockKey is the string an owner's health lock hashes, for a test
// that holds or probes it.
func ExportHealthLockKey(ownerKind, ownerID string) string { return healthLockKey(ownerKind, ownerID) }

// ExportRuleSeriesLockKey is the string a rule's series lock hashes, for a
// test that holds it.
func ExportRuleSeriesLockKey(ruleID, componentID, instance string) string {
	return ruleSeriesLockKey(ruleID, componentID, instance)
}
