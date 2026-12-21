package storage

// ExportLinkedMemberReads is what a system rule's member reads take their
// rows from when a record links to a member (#3820), by lane: $1 the
// members, $2 the keys, as memberValuesOf passes them.
func ExportLinkedMemberReads() map[string]string {
	return map[string]string{
		"property":      `select p.id from ` + propertiesOfSQL("= any($1::uuid[])", memberPropertyTypesSQL, false) + ` p`,
		"metric_series": `select s.id from ` + metricSeriesOfSQL("= any($1::uuid[])", memberMetricTypesSQL, false) + ` s`,
	}
}
