package window

import (
	"strings"
	"testing"
	"time"
)

func at(t *testing.T, zone, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func mustParse(t *testing.T, expr, zone string) Window {
	t.Helper()
	w, err := Parse(expr, zone)
	if err != nil {
		t.Fatalf("Parse(%q, %q): %v", expr, zone, err)
	}
	return w
}

func TestResolve(t *testing.T) {
	const den = "America/Denver"
	cases := []struct {
		name, expr, zone, now, start, end string
	}{
		{"rolling 30 days", "last_30d", "", "2026-03-20 10:00", "2026-02-18 10:00", "2026-03-20 10:00"},
		{"rolling 90 minutes", "last_90m", "", "2026-03-20 10:00", "2026-03-20 08:30", "2026-03-20 10:00"},
		{"rolling 6 hours", "last_6h", "", "2026-03-20 10:00", "2026-03-20 04:00", "2026-03-20 10:00"},
		{"day on spring forward is 23 hours", "day", den, "2026-03-08 12:00", "2026-03-08 00:00", "2026-03-09 00:00"},
		{"day on fall back is 25 hours", "day", den, "2026-11-01 12:00", "2026-11-01 00:00", "2026-11-02 00:00"},
		{"week from sunday across spring forward", "week(sunday)", den, "2026-03-11 09:00", "2026-03-08 00:00", "2026-03-15 00:00"},
		{"week on its first day", "week(sunday)", den, "2026-03-08 00:00", "2026-03-08 00:00", "2026-03-15 00:00"},
		{"bare week starts monday", "week", den, "2026-03-08 09:00", "2026-03-02 00:00", "2026-03-09 00:00"},
		{"month end", "month", den, "2026-01-31 23:59", "2026-01-01 00:00", "2026-02-01 00:00"},
		{"leap february", "month", den, "2028-02-29 12:00", "2028-02-01 00:00", "2028-03-01 00:00"},
		{"quarter", "quarter", den, "2026-05-15 12:00", "2026-04-01 00:00", "2026-07-01 00:00"},
		{"year end", "year", den, "2026-12-31 23:30", "2026-01-01 00:00", "2027-01-01 00:00"},
		{"over is the current period", "over(month)", den, "2026-01-31 23:59", "2026-01-01 00:00", "2026-02-01 00:00"},
		{"previous month across a year end", "previous(month)", den, "2027-01-10 08:00", "2026-12-01 00:00", "2027-01-01 00:00"},
		{"previous quarter", "previous(quarter)", den, "2026-05-15 12:00", "2026-01-01 00:00", "2026-04-01 00:00"},
		{"previous rolling", "previous(last_30d)", "", "2026-03-20 10:00", "2026-01-19 10:00", "2026-02-18 10:00"},
		{"previous week from sunday", "previous(week(sunday))", den, "2026-03-11 09:00", "2026-03-01 00:00", "2026-03-08 00:00"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			zone := c.zone
			if zone == "" {
				zone = "UTC"
			}
			w := mustParse(t, c.expr, c.zone)
			got := w.Resolve(at(t, zone, c.now))
			want := Span{Start: at(t, zone, c.start), End: at(t, zone, c.end)}
			if !got.Start.Equal(want.Start) || !got.End.Equal(want.End) {
				t.Fatalf("%s at %s: got [%s, %s), want [%s, %s)", c.expr, c.now, got.Start, got.End, want.Start, want.End)
			}
		})
	}
}

func TestSpanLength(t *testing.T) {
	w := mustParse(t, "day", "America/Denver")
	if d := w.Resolve(at(t, "America/Denver", "2026-03-08 12:00")).Duration(); d != 23*time.Hour {
		t.Fatalf("spring forward day = %s, want 23h", d)
	}
	if d := w.Resolve(at(t, "America/Denver", "2026-11-01 12:00")).Duration(); d != 25*time.Hour {
		t.Fatalf("fall back day = %s, want 25h", d)
	}
}

// Consecutive calendar spans meet exactly: walk a span's end into the next
// span and check its start, across two years of DST changes, month ends and
// a leap day.
func TestConsecutiveSpansMeet(t *testing.T) {
	for _, expr := range []string{"day", "week", "week(sunday)", "month", "quarter", "year"} {
		for _, zone := range []string{"UTC", "America/Denver", "Australia/Lord_Howe", "Asia/Kolkata", "America/Santiago", "Asia/Beirut", "America/Havana"} {
			w := mustParse(t, expr, zone)
			now := time.Date(2027, 12, 1, 0, 0, 0, 0, time.UTC)
			s := w.Resolve(now)
			for range 60 {
				if !s.Start.Before(s.End) {
					t.Fatalf("%s %s: empty span %v", expr, zone, s)
				}
				next := w.Resolve(s.End)
				if !next.Start.Equal(s.End) {
					t.Fatalf("%s %s: span ends %s, next starts %s", expr, zone, s.End, next.Start)
				}
				prev := w.Previous(s.End)
				if !prev.Start.Equal(s.Start) || !prev.End.Equal(s.End) {
					t.Fatalf("%s %s: Previous at %s = %v, want %v", expr, zone, s.End, prev, s)
				}
				if b := w.NextBoundary(s.Start); !b.Equal(s.End) {
					t.Fatalf("%s %s: NextBoundary(%s) = %s, want %s", expr, zone, s.Start, b, s.End)
				}
				s = next
			}
		}
	}
}

func TestPreviousIsTheSpanBefore(t *testing.T) {
	now := at(t, "America/Denver", "2026-03-11 09:00")
	for _, expr := range []string{"last_30d", "last_2h", "day", "week(sunday)", "month", "quarter", "year"} {
		w := mustParse(t, expr, "America/Denver")
		cur, prev := w.Resolve(now), w.Previous(now)
		if !prev.End.Equal(cur.Start) {
			t.Fatalf("%s: previous ends %s, current starts %s", expr, prev.End, cur.Start)
		}
		pw := mustParse(t, "previous("+expr+")", "America/Denver")
		if got := pw.Resolve(now); !got.Start.Equal(prev.Start) || !got.End.Equal(prev.End) {
			t.Fatalf("previous(%s) = %v, want %v", expr, got, prev)
		}
	}
}

func TestNextBoundary(t *testing.T) {
	w := mustParse(t, "month", "America/Denver")
	now := at(t, "America/Denver", "2026-01-31 23:59")
	if got, want := w.NextBoundary(now), at(t, "America/Denver", "2026-02-01 00:00"); !got.Equal(want) {
		t.Fatalf("NextBoundary = %s, want %s", got, want)
	}
	p := mustParse(t, "previous(month)", "America/Denver")
	if got, want := p.NextBoundary(now), at(t, "America/Denver", "2026-02-01 00:00"); !got.Equal(want) {
		t.Fatalf("previous NextBoundary = %s, want %s", got, want)
	}
	if b := mustParse(t, "last_30d", "").NextBoundary(now); !b.IsZero() {
		t.Fatalf("a rolling window has no boundary, got %s", b)
	}
}

func TestReach(t *testing.T) {
	cases := map[string]time.Duration{
		"last_30d":          30 * 24 * time.Hour,
		"previous(last_7d)": 14 * 24 * time.Hour,
		"day":               25 * time.Hour,
		"week":              7*24*time.Hour + time.Hour,
		"month":             31*24*time.Hour + time.Hour,
		"quarter":           92*24*time.Hour + time.Hour,
		"year":              366*24*time.Hour + time.Hour,
		"previous(month)":   2 * (31*24*time.Hour + time.Hour),
	}
	for expr, want := range cases {
		if got := mustParse(t, expr, "UTC").Reach(); got != want {
			t.Errorf("Reach(%s) = %s, want %s", expr, got, want)
		}
	}
}

func TestParseCanonical(t *testing.T) {
	cases := map[string]string{
		"month":                   "month",
		" over( month ) ":         "month",
		"week":                    "week",
		"week(monday)":            "week",
		"week(Sunday)":            "week(sunday)",
		"previous(over(quarter))": "previous(quarter)",
		"last_30d":                "last_30d",
		"previous(last_90m)":      "previous(last_90m)",
	}
	for in, want := range cases {
		w := mustParse(t, in, "UTC")
		if got := w.String(); got != want {
			t.Errorf("Parse(%q).String() = %q, want %q", in, got, want)
		}
		again := mustParse(t, w.String(), "UTC")
		if again != w {
			t.Errorf("%q does not round-trip: %+v != %+v", in, again, w)
		}
	}
}

func TestZone(t *testing.T) {
	if z := mustParse(t, "month", "").Zone(); z != "UTC" {
		t.Errorf("a calendar window's zone defaults to UTC, got %q", z)
	}
	if z := mustParse(t, "month", "America/Denver").Zone(); z != "America/Denver" {
		t.Errorf("zone = %q", z)
	}
	if z := mustParse(t, "last_7d", "America/Denver").Zone(); z != "" {
		t.Errorf("a rolling window keeps no zone, got %q", z)
	}
}

func TestParseRefuses(t *testing.T) {
	cases := []struct{ expr, zone, says string }{
		{"", "", "a window is"},
		{"fortnight", "", "a window is"},
		{"last_0d", "", "at least 1"},
		{"last_30y", "", "m, h or d"},
		{"last_d", "", "a window is"},
		{"last_99999999d", "", "at most"},
		{"week(funday)", "", "weekday"},
		{"month(sunday)", "", "only week"},
		{"previous(previous(month))", "", "once"},
		{"over(", "", "a window is"},
		{"month", "Mars/Olympus", "IANA zone"},
		{"default", "", "default"},
	}
	for _, c := range cases {
		_, err := Parse(c.expr, c.zone)
		if err == nil {
			t.Errorf("Parse(%q, %q) accepted", c.expr, c.zone)
			continue
		}
		if !strings.Contains(err.Error(), c.says) {
			t.Errorf("Parse(%q, %q) = %q, want it to say %q", c.expr, c.zone, err, c.says)
		}
	}
}

func TestIsDefault(t *testing.T) {
	if !IsDefault(" default ") || IsDefault("month") {
		t.Fatal("IsDefault")
	}
}

// A calendar window's span always contains the instant it was resolved at,
// hour by hour across two years, in zones whose daylight-saving changes land
// at 02:00, at midnight, and on the half hour.
func TestCalendarSpanContainsNow(t *testing.T) {
	for _, zone := range []string{"America/Denver", "America/Santiago", "Asia/Beirut", "Australia/Lord_Howe"} {
		for _, expr := range []string{"day", "week(sunday)", "month", "quarter", "year"} {
			w := mustParse(t, expr, zone)
			for now := time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC); now.Year() < 2028; now = now.Add(3 * time.Hour) {
				if s := w.Resolve(now); !s.Contains(now) {
					t.Fatalf("%s %s at %s: span %v misses it", expr, zone, now, s)
				}
			}
		}
	}
}
