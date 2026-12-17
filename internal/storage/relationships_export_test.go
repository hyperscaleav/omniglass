package storage

// ExportRelationshipsSQL is the fleet relationship list's two statements (its
// named rows, its hidden count) and their binds, narrowed to one downstream
// when downstreamKind is set, for the external tests that run and plan them
// (#3632).
func ExportRelationshipsSQL(downstreamKind, downstreamID string, sc RelationshipScopes) (rows, hidden string, args []any) {
	q, _ := fleetRelationshipsQuery("", "", "", downstreamKind, downstreamID, sc)
	return q.Rows, q.Hidden, q.Args
}

// ExportComponentRelationshipsSQL is one component's relationship list
// statements.
func ExportComponentRelationshipsSQL(componentID string, sc RelationshipScopes) (rows, hidden string, args []any) {
	q, _ := componentRelationshipsQuery(componentID, "", sc)
	return q.Rows, q.Hidden, q.Args
}

// ExportSystemRelationshipsSQL is one system's relationship list statements.
func ExportSystemRelationshipsSQL(systemID string, sc RelationshipScopes) (rows, hidden string, args []any) {
	q := systemRelationshipsQuery(systemID, sc)
	return q.Rows, q.Hidden, q.Args
}
