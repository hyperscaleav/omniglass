package snmp

import (
	"strings"

	"github.com/hyperscaleav/omniglass/sim/surface"
)

// Table is a conceptual SNMP table (#2853), the ifTable row pattern: each
// column's OID with a row's index as its suffix (`<column>.<index>`), one OID
// per column per row. Rows lists the indexes the family's state holds when a
// request arrives (an index is an OID suffix: "3", or "6.0.12.41.34.55.66"),
// so a row the state gains or loses is served or gone on the next request.
type Table struct {
	Columns []Column
	Rows    func() []string
	// Path is the state path the rows are read from, for the console.
	Path string
}

// Column is one column of a table: its OID, the type it answers with, and
// its value at a row, the Go type the Kind names (see surface.OID).
type Column struct {
	OID  string
	Kind surface.Kind
	Get  func(index string) any
}

// Subtree is the table as the agent serves it: each column at each row the
// state holds now, column by column.
func (t Table) Subtree() surface.Subtree {
	return surface.Subtree{Path: t.Path, OIDs: func() []surface.OID {
		rows := t.Rows()
		out := make([]surface.OID, 0, len(rows)*len(t.Columns))
		for _, c := range t.Columns {
			col := strings.TrimPrefix(c.OID, ".")
			for _, idx := range rows {
				get := c.Get
				out = append(out, surface.OID{OID: col + "." + idx, Kind: c.Kind, Path: t.Path, Get: func() any { return get(idx) }})
			}
		}
		return out
	}}
}
