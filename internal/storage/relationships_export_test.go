package storage

// ExportRelationshipsSQL is the fleet relationship list's statement and its
// binds, narrowed to one downstream when downstreamKind is set, for the
// external tests that run and plan it (#3632).
func ExportRelationshipsSQL(downstreamKind, downstreamID string, sc RelationshipScopes) (rows string, args []any) {
	q, _ := fleetRelationshipsQuery("", "", "", downstreamKind, downstreamID, sc)
	return q.Rows, q.Args
}

// ExportComponentRelationshipsSQL is one component's relationship list
// statement.
func ExportComponentRelationshipsSQL(componentID string, sc RelationshipScopes) (rows string, args []any) {
	q, _ := componentRelationshipsQuery(componentID, "", sc)
	return q.Rows, q.Args
}

// ExportSystemRelationshipsSQL is one system's relationship list statement.
func ExportSystemRelationshipsSQL(systemID string, sc RelationshipScopes) (rows string, args []any) {
	q := systemRelationshipsQuery(systemID, sc)
	return q.Rows, q.Args
}
