package driver

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// An snmp poll's table read (#2853, ADR-2877 points 3, 7 and 8): the poll
// declares the columns of one table, the engine walks each to the end of its
// subtree (GETBULK on v2c), and every row the walk finds is an instance of
// each emit that reads a column, named by a declared name column of the same
// row (ifName) else by the row's OID index (the suffix after its column).

// Walk is a table an snmp poll reads: its columns, each a column OID whose
// rows share one index (ifName and ifOperStatus, say), the max-repetitions
// each GETBULK asks for, and the row cap the walk stops at.
type Walk struct {
	Columns        []string `json:"columns"`
	MaxRepetitions int      `json:"max_repetitions,omitempty"`
	MaxRows        int      `json:"max_rows,omitempty"`
}

// The walk's bounds (ADR-2877 point 7): the row cap pagination already holds,
// 10,000 rows by default and 100,000 at most, and the max-repetitions a
// GETBULK asks for, 25 by default and 100 at most (a response of 100
// varbinds stays inside one datagram for any column a table carries).
const (
	DefaultMaxWalkRows     = DefaultMaxPagedRecords
	HardMaxWalkRows        = HardMaxPagedRecords
	DefaultWalkRepetitions = 25
	MaxWalkRepetitions     = 100
)

// walkRowsNoun is what a walk's faults call its rows.
const walkRowsNoun = "rows"

// MaxRowsOr is the walk's row cap: the declared one, else the default.
func (w Walk) MaxRowsOr() int {
	if w.MaxRows > 0 {
		return w.MaxRows
	}
	return DefaultMaxWalkRows
}

// RepetitionsOr is the max-repetitions each GETBULK asks for: the declared
// one, else the default.
func (w Walk) RepetitionsOr() int {
	if w.MaxRepetitions > 0 {
		return w.MaxRepetitions
	}
	return DefaultWalkRepetitions
}

// ColumnOIDs is the walk's columns, each without a leading dot, the form the
// walker reads them in and an answer's OIDs are normalized to.
func (w Walk) ColumnOIDs() []string {
	out := make([]string, len(w.Columns))
	for i, c := range w.Columns {
		out[i] = strings.TrimPrefix(c, ".")
	}
	return out
}

// isColumn reports whether oid names one of the walk's columns.
func (w *Walk) isColumn(oid string) bool {
	return w != nil && oid != "" && slices.Contains(w.ColumnOIDs(), strings.TrimPrefix(oid, "."))
}

// readsRow reports whether a baked emit reads a row of the walk (a column)
// rather than the get beside it. Validation holds an emit to one of the two.
func (w *Walk) readsRow(em BakedEmit) bool {
	for _, ex := range em.extracts() {
		if w.isColumn(ex.OID) {
			return true
		}
	}
	return false
}

// Walks reports whether the function reads an snmp table (#2853).
func (fn *BakedFunction) Walks() bool { return fn.Request != nil && fn.Request.Walk != nil }

// validateWalk holds an snmp poll's walk to its shape: at least one column,
// each a numeric OID, none twice and none under another; the bounds within
// theirs; every emit reading either the get or the walk (a column emit names
// no static instance, its row being its instance), and no OID both a get and
// a column; and a declared row name read by one oid, a column of the walk.
// Pure.
func validateWalk(p Poll) error {
	w := p.Request.Walk
	if w == nil {
		return nil
	}
	if len(w.Columns) == 0 {
		return fmt.Errorf("driver: snmp poll %q walk names no column (walk.columns, the column OIDs of one table)", p.Name)
	}
	cols := w.ColumnOIDs()
	for i, c := range cols {
		if !isNumericOID(c) {
			return fmt.Errorf("driver: snmp poll %q walk column %q is not a numeric OID (1.3.6.1.2.1.31.1.1.1.1, say)", p.Name, w.Columns[i])
		}
		for j, o := range cols {
			switch {
			case i == j:
			case c == o:
				return fmt.Errorf("driver: snmp poll %q walk names column %s twice", p.Name, c)
			case strings.HasPrefix(o, c+"."):
				return fmt.Errorf("driver: snmp poll %q walk column %s is under column %s; a walk reads the columns of one table, each its own subtree", p.Name, o, c)
			}
		}
	}
	if w.MaxRows < 0 || w.MaxRows > HardMaxWalkRows {
		return fmt.Errorf("driver: snmp poll %q walk max_rows %d is outside 0 to %d", p.Name, w.MaxRows, HardMaxWalkRows)
	}
	if w.MaxRepetitions < 0 || w.MaxRepetitions > MaxWalkRepetitions {
		return fmt.Errorf("driver: snmp poll %q walk max_repetitions %d is outside 0 to %d", p.Name, w.MaxRepetitions, MaxWalkRepetitions)
	}
	for _, g := range p.Request.Get {
		if w.isColumn(g) {
			return fmt.Errorf("driver: snmp poll %q names %s both as a get and as a walk column; a column is read by the walk alone", p.Name, g)
		}
	}
	gets := map[string]bool{}
	for _, g := range p.Request.Get {
		gets[strings.TrimPrefix(g, ".")] = true
	}
	for _, em := range p.Emits {
		var column, scalar []string
		for _, ex := range em.extracts() {
			switch {
			case ex.OID == "":
			case w.isColumn(ex.OID):
				column = append(column, ex.OID)
			case gets[strings.TrimPrefix(ex.OID, ".")]:
				scalar = append(scalar, ex.OID)
			default:
				return fmt.Errorf("driver: snmp poll %q emit %q reads %s, neither a column of the walk nor an OID of the get", p.Name, em.label(), ex.OID)
			}
		}
		if len(column) > 0 && len(scalar) > 0 {
			return fmt.Errorf("driver: snmp poll %q emit %q reads the walk's column %s and the get's %s; an emit reads one read, a row of the walk or the get", p.Name, em.label(), column[0], scalar[0])
		}
		if len(column) > 0 {
			if _, instance, err := SplitEmitName(em.Name); err == nil && instance != "" {
				return fmt.Errorf("driver: snmp poll %q emit %q reads a column of the walk, which lands at its row's instance; drop the suffix", p.Name, em.Name)
			}
		}
	}
	if in := p.Instance; in != nil {
		if in.OID == "" || in.count() != 1 {
			return fmt.Errorf("driver: snmp poll %q instance reads a row's name by one oid, a column of the walk (instance: { oid: <column> })", p.Name)
		}
		if !w.isColumn(in.OID) {
			return fmt.Errorf("driver: snmp poll %q instance reads %s, which is not one of the walk's columns; a row is named by a column of the same row", p.Name, in.OID)
		}
	}
	return nil
}

// Walked is an snmp walk's answer (#2853): each walked column's values by
// row index (the OID suffix after the column), and, when the walk stopped at
// its row cap, the cap and the column it stopped in.
type Walked struct {
	Columns      map[string]map[string]string
	Capped       int
	CappedColumn string
}

// rows is every row index any column carries, in OID order.
func (w *Walked) rows() []string {
	seen := map[string]bool{}
	var out []string
	for _, cells := range w.Columns {
		for idx := range cells {
			if !seen[idx] {
				seen[idx] = true
				out = append(out, idx)
			}
		}
	}
	slices.SortFunc(out, CompareOIDs)
	return out
}

// CompareOIDs orders two dotted numeric OIDs (or OID suffixes) arc by arc, a
// prefix first, as an agent walks them.
func CompareOIDs(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, errx := strconv.ParseUint(as[i], 10, 64)
		y, erry := strconv.ParseUint(bs[i], 10, 64)
		if errx != nil || erry != nil {
			if c := strings.Compare(as[i], bs[i]); c != 0 {
				return c
			}
			continue
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return len(as) - len(bs)
}

// interpretWalk reads an snmp walk poll's answer as two reads (#2853): the
// get's scalars, when the get was read (Values set) or there is none, and the walk's rows,
// when the walk was read (Walked set). A read the fetch could not make is the
// collector's fault, so here it lands nothing and says nothing. Each row is
// one record of the column emits, named as a table's rows are (rowNames); a
// walk that reached the end of every column is a complete read and says
// which rows it saw, a capped one lands its rows and faults naming the cap.
func (fn *BakedFunction) interpretWalk(prefix string, p Payload, ts time.Time) ([]Emitted, []error) {
	w := fn.Request.Walk
	var out []Emitted
	var faults []error
	if p.Values != nil || len(fn.Request.Get) == 0 {
		// The scalar read: the get's answer, or, with no get, the emits
		// that read no OID (a constant log line), once per walk.
		e, rf := fn.interpretRecord(p, ts, 0, w.readsRow)
		out = append(out, e...)
		for _, ef := range rf.emits {
			faults = append(faults, fmt.Errorf("%s emit %q: %w", prefix, fn.Emits[ef.emit].label(), ef.err))
		}
	}
	if p.Walked == nil {
		return out, faults
	}
	idx := p.Walked.rows()
	payloads := make([]Payload, len(idx))
	labels := make([]rowLabel, len(idx))
	for i, ix := range idx {
		vals := make(map[string]string, len(p.Walked.Columns))
		for col, cells := range p.Walked.Columns {
			if v, ok := cells[ix]; ok {
				vals[strings.TrimPrefix(col, ".")] = v
			}
		}
		payloads[i] = Payload{Values: vals}
		labels[i].index = ix
		if fn.Instance != nil {
			labels[i].name, labels[i].err = rowName(*fn.Instance, payloads[i])
			labels[i].declared = true
		}
	}
	rows, rt := fn.interpretRows(payloads, ts, func(em BakedEmit) bool { return !w.readsRow(em) })
	rows, tf := fn.tableRead(prefix, walkRowsNoun, rows, labels, p.Walked.Capped == 0, ts)
	out = append(out, rows...)
	faults = append(faults, tf...)
	faults = append(faults, rt.faults(prefix, fn, len(idx), walkRowsNoun)...)
	if p.Walked.Capped > 0 {
		faults = append(faults, fmt.Errorf("%s walk of %s passed the cap of %d rows (max_rows): the %d rows read before it landed, and the walk says nothing of which rows exist", prefix, p.Walked.CappedColumn, p.Walked.Capped, len(idx)))
	}
	return out, faults
}
