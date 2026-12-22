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

// ExportLinkedLogRead is a component's read of its log lines over the last
// hour, newest by arrival first (#3820): $1 the component, as
// ListComponentLogs passes it.
func ExportLinkedLogRead() string {
	return `select log_line.id from ` + componentLogLinesSQL("= $1::uuid") + ` log_line
		where ` + logArrival + ` >= now() - interval '1 hour'
		order by ` + logArrival + ` desc, log_line.id desc limit 50`
}
