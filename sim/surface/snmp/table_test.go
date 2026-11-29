package snmp

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/surface"
)

// A table (#2853) is the ifTable row pattern read when a request arrives: one
// OID per column per row, each the column's OID with the row's index as its
// suffix, so a row the state gains or loses is served or gone on the next
// request with nothing rebuilt.
func TestATableServesEachColumnAtEachRowItsStateHoldsNow(t *testing.T) {
	rows := []string{"1", "2", "3"}
	names := map[string]string{"1": "Gi1/0/1", "2": "Gi1/0/2", "3": "Gi1/0/3", "4": "Gi1/0/4"}
	tbl := Table{
		Path: "status.ports",
		Rows: func() []string { return rows },
		Columns: []Column{
			{OID: "1.3.6.1.2.1.31.1.1.1.1", Kind: surface.KindOctetString, Get: func(i string) any { return names[i] }},
			{OID: ".1.3.6.1.2.1.2.2.1.8", Kind: surface.KindInteger, Get: func(string) any { return 1 }},
		},
	}
	sub := tbl.Subtree()
	if sub.Path != "status.ports" {
		t.Fatalf("the subtree reads %q, want the table's path", sub.Path)
	}
	served := func() []string {
		var out []string
		for _, o := range sub.OIDs() {
			out = append(out, o.OID)
		}
		return out
	}
	want := []string{
		"1.3.6.1.2.1.31.1.1.1.1.1", "1.3.6.1.2.1.31.1.1.1.1.2", "1.3.6.1.2.1.31.1.1.1.1.3",
		"1.3.6.1.2.1.2.2.1.8.1", "1.3.6.1.2.1.2.2.1.8.2", "1.3.6.1.2.1.2.2.1.8.3",
	}
	if got := served(); !slices.Equal(got, want) {
		t.Fatalf("three rows serve %v, want %v", got, want)
	}
	if o := sub.OIDs()[1]; o.Kind != surface.KindOctetString || o.Get() != "Gi1/0/2" || o.Path != "status.ports" {
		t.Fatalf("row 2's name = %+v -> %v, want Gi1/0/2 read off the table's path", o, o.Get())
	}
	rows = []string{"1", "4"}
	if got := served(); len(got) != 4 || got[1] != "1.3.6.1.2.1.31.1.1.1.1.4" {
		t.Fatalf("after row 4 joined and rows 2 and 3 left the table serves %v", got)
	}
}
