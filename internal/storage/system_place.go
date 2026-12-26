package storage

// systemPlaceSQL is the uuid of the location a system is at, as an expression
// over a row of the system table: its own location, or, when it has none, that
// of the nearest system above it that has one (#4030). Null when none does. sys
// is the table's name or alias in the query around it.
//
// The rule is the SQL function system_place, which the record matching and the
// approvals already place a system by, so every read agrees on where a system
// is. It is worked out as it is read and never stored: location_id stays the
// system's own, so a caller can still tell a system with none. The function is
// asked only about a system with no location and a parent, so a placed system
// costs nothing more.
func systemPlaceSQL(sys string) string {
	return `case when ` + sys + `.location_id is null and ` + sys + `.parent_id is not null then system_place(` + sys + `.id) else ` + sys + `.location_id end`
}
