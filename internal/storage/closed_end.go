package storage

// The one rule of a relationship list (ADR-4472): every relationship of a row
// its reader can open is listed, and an end they cannot open is its name and
// label and nothing else of it. Each list's statement selects whatever else
// belongs to an end through openOnly, so it is withheld in the query and never
// read for a reader it is closed to.

// NameOnly is an end its reader cannot open, where a list keeps those apart
// from the ones it can act on: a slot's occupants, a port's plugged-in
// components, a health report's members.
type NameOnly struct {
	Name  string
	Label string
}

// openOnly is expr where the SQL condition open holds, and otherwise the SQL
// literal closed.
func openOnly(open, expr, closed string) string {
	return "case when " + open + " then " + expr + " else " + closed + " end"
}
