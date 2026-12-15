package main

import "testing"

func TestCompareOnlyLabelsSayWhereTheReportsCameFrom(t *testing.T) {
	cases := []struct {
		ref, side string
		set       bool
		want      string
	}{
		{"origin/main", "base", false, "base (from saved reports)"},
		{"HEAD", "head", false, "head (from saved reports)"},
		{"v1.4.0", "base", true, "v1.4.0"},
	}
	for _, c := range cases {
		if got := reportLabel(c.ref, c.side, c.set); got != c.want {
			t.Errorf("reportLabel(%q, %q, %v) = %q, want %q", c.ref, c.side, c.set, got, c.want)
		}
	}
}
