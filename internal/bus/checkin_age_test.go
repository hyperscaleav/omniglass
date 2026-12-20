package bus

import (
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The check-in age (#1625) is the server's account of how long each claimed
// outpost has been silent: the time since its last heartbeat, or since its claim
// before its first, written on its platform component every checkinAgeEvery.

func TestCheckinAgesReadTheTimeSinceEachOutpostSpoke(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	got := checkinAges([]storage.OutpostCheckin{
		{Outpost: "a", ComponentID: "ca", Since: now.Add(-45 * time.Second), Now: now},
		{Outpost: "b", ComponentID: "cb", Since: now.Add(-1500 * time.Millisecond), Now: now},
		{Outpost: "c", ComponentID: "cc", Since: now.Add(2 * time.Second), Now: now}, // a stamp a little ahead
	})
	want := []storage.PlatformMetric{
		{ComponentID: "ca", Key: writerclass.CheckinAge, Value: 45, TS: now},
		{ComponentID: "cb", Key: writerclass.CheckinAge, Value: 1.5, TS: now},
		{ComponentID: "cc", Key: writerclass.CheckinAge, Value: 0, TS: now},
	}
	if !slices.Equal(got, want) {
		t.Errorf("checkin ages = %+v, want %+v", got, want)
	}
	if got := checkinAges(nil); len(got) != 0 {
		t.Errorf("checkin ages of no outposts = %+v, want none", got)
	}
}

// TestCheckinAgeIgnoresAServerClockOffTheDatabases pins #3738 with the skew the
// issue names: the database's clock two minutes ahead of or behind the server's.
// An outpost that spoke 10 seconds ago by the database's clock reads 10 either
// way, stamped at the database's time, never the server's (which read 130 or 0).
func TestCheckinAgeIgnoresAServerClockOffTheDatabases(t *testing.T) {
	t.Parallel()
	for _, skew := range []time.Duration{2 * time.Minute, -2 * time.Minute} {
		db := time.Now().Add(skew)
		got := checkinAges([]storage.OutpostCheckin{{Outpost: "a", ComponentID: "ca", Since: db.Add(-10 * time.Second), Now: db}})
		want := storage.PlatformMetric{ComponentID: "ca", Key: writerclass.CheckinAge, Value: 10, TS: db}
		if len(got) != 1 || got[0] != want {
			t.Errorf("database clock %s off the server's: checkin ages = %+v, want [%+v]", skew, got, want)
		}
	}
}

// TestCheckinAgeGrowsWhileTheOutpostIsSilent writes outpost-a's check-in age on
// two passes with no heartbeat between: the second reads the first plus the
// time between them, the series an outpost-silent rule reads.
func TestCheckinAgeGrowsWhileTheOutpostIsSilent(t *testing.T) {
	f := newTickFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	for _, silent := range []int{10, 40} {
		if _, err := conn.Exec(f.ctx, `update outpost set enrolled_at = now() - interval '1 hour',
			last_heartbeat_at = now() - make_interval(secs => $1) where name = 'outpost-a'`, silent); err != nil {
			t.Fatal(err)
		}
		if err := f.srv.recordCheckinAges(f.ctx); err != nil {
			t.Fatalf("record checkin ages after %ds: %v", silent, err)
		}
	}

	rows, err := conn.Query(f.ctx, `select m.value from `+storagetest.MetricRows+` m
		join metric_type t on t.id = m.metric_type_id
		join outpost n on n.platform_component_id = m.component_id
		where n.name = 'outpost-a' and t.name = $1 order by m.ts`, writerclass.CheckinAge)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[float64])
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] < 9 || got[0] > 20 || got[1] < 39 || got[1] > 50 {
		t.Errorf("outpost-a checkin-age series = %v, want about [10 40]: the age grows while no heartbeat arrives", got)
	}
	// outpost-b, never claimed, has no silence to measure.
	var others int
	if err := conn.QueryRow(f.ctx, `select count(*) from `+storagetest.MetricRows+` m
		join outpost n on n.platform_component_id = m.component_id where n.name = 'outpost-b'`).Scan(&others); err != nil {
		t.Fatal(err)
	}
	if others != 0 {
		t.Errorf("outpost-b rows = %d, want none: it was never claimed", others)
	}
}

// The release skew (#3421) is the server's account of whether an outpost's
// release works with its own: 0 the same, 1 a patch apart, 2 needs an upgrade.
func TestReleaseSkewReadsTheOneCompatibilityRule(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		server, outpost string
		want            float64
	}{
		{"v0.2.0", "v0.2.0", 0},
		{"v0.2.0", "0.2.0", 0},
		{"v0.2.3", "v0.2.0", 1},
		{"v0.2.0", "v0.3.0", 2},
		{"v0.2.0", "v0.1.9", 2},
		{"5e65a1ca8", "5e65a1ca8", 0},
		{"v0.2.0", "5e65a1ca8", 2},
	} {
		if got := releaseSkew(c.server, c.outpost); got != c.want {
			t.Errorf("releaseSkew(%q, %q) = %v, want %v", c.server, c.outpost, got, c.want)
		}
	}
}

func TestReleaseSkewsSkipAnOutpostThatNamesNoVersionOrNeverSpoke(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	got := releaseSkews("v0.2.0", []storage.OutpostCheckin{
		{Outpost: "a", ComponentID: "ca", Release: "v0.3.0", Heard: true, Now: now},
		{Outpost: "b", ComponentID: "cb", Release: "v0.3.0", Heard: false, Now: now}, // never checked in
		{Outpost: "c", ComponentID: "cc", Release: "", Heard: true, Now: now},        // names no version
		{Outpost: "d", ComponentID: "cd", Release: "v0.2.1", Heard: true, Now: now},
	})
	want := []storage.PlatformMetric{
		{ComponentID: "ca", Key: writerclass.ReleaseSkew, Value: 2, TS: now},
		{ComponentID: "cd", Key: writerclass.ReleaseSkew, Value: 1, TS: now},
	}
	if !slices.Equal(got, want) {
		t.Errorf("release skews = %+v, want %+v", got, want)
	}
}

// TestReleaseSkewRaisesAndClearsTheSeededRules runs the real check-in pass
// against a real database: an incompatible outpost raises "Outpost upgrade
// required" within one pass and reporting a compatible release clears it; a
// patch apart raises "Outpost version differs", and the same version neither.
func TestReleaseSkewRaisesAndClearsTheSeededRules(t *testing.T) {
	f := newTickFixture(t)
	f.srv.release = "v0.2.3"
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	beat := func(outpost, release string) {
		t.Helper()
		if _, err := conn.Exec(f.ctx, `update outpost set enrolled_at = coalesce(enrolled_at, now()),
			last_heartbeat_at = now(), release_version = nullif($2, '') where name = $1`, outpost, release); err != nil {
			t.Fatal(err)
		}
	}
	open := func(outpost, rule string) int {
		t.Helper()
		if err := f.srv.recordCheckinAges(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err := f.gw.SweepEventRules(f.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		alarms, err := f.gw.ListAlarms(f.ctx, outpost, storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, a := range alarms {
			if a.RaisedByRule != nil && *a.RaisedByRule == rule {
				if rule == "outpost-upgrade-required" && a.Severity != "high" || rule == "outpost-version-differs" && a.Severity != "warning" {
					t.Errorf("%s raised at %q", rule, a.Severity)
				}
				n++
			}
		}
		return n
	}

	beat("outpost-a", "v0.3.0") // needs an upgrade
	beat("outpost-b", "v0.2.3") // the server's own version
	if n := open("outpost-a", "outpost-upgrade-required"); n != 1 {
		t.Fatalf("an incompatible outpost has %d upgrade-required alarms, want 1", n)
	}
	if n := open("outpost-a", "outpost-version-differs"); n != 0 {
		t.Errorf("an incompatible outpost has %d version-differs alarms, want 0", n)
	}
	for _, rule := range []string{"outpost-upgrade-required", "outpost-version-differs"} {
		if n := open("outpost-b", rule); n != 0 {
			t.Errorf("an outpost on the server's version has %d %s alarms, want 0", n, rule)
		}
	}

	beat("outpost-a", "v0.2.0") // upgraded, but a patch apart
	if n := open("outpost-a", "outpost-upgrade-required"); n != 0 {
		t.Errorf("after the upgrade %d upgrade-required alarms stay open, want 0", n)
	}
	if n := open("outpost-a", "outpost-version-differs"); n != 1 {
		t.Fatalf("a patch-apart outpost has %d version-differs alarms, want 1", n)
	}
	// A patch-apart outpost that falls out of step (the server moved a minor
	// version) needs an upgrade: the warning gives way to the high alarm
	// rather than staying open beside it.
	beat("outpost-a", "v0.1.9")
	if n := open("outpost-a", "outpost-upgrade-required"); n != 1 {
		t.Errorf("an outpost that fell out of step has %d upgrade-required alarms, want 1", n)
	}
	if n := open("outpost-a", "outpost-version-differs"); n != 0 {
		t.Errorf("an outpost that needs an upgrade keeps %d version-differs alarms open, want 0", n)
	}
	beat("outpost-a", "v0.2.3")
	for _, rule := range []string{"outpost-upgrade-required", "outpost-version-differs"} {
		if n := open("outpost-a", rule); n != 0 {
			t.Errorf("matching versions leave %d %s alarms open, want 0", n, rule)
		}
	}
}

// TestCheckinAgeIsReadOnTheDatabasesClock: an outpost that spoke 10 seconds ago
// reads about 10 seconds old (#3738). The pass takes no time from the server, so
// a server clock minutes off the database's cannot move the age. (Before the fix
// the server passed its own time, and a clock two minutes off read 120 or 0.)
func TestCheckinAgeIsReadOnTheDatabasesClock(t *testing.T) {
	f := newTickFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, `update outpost set enrolled_at = now() - interval '1 hour',
		last_heartbeat_at = now() - interval '10 seconds' where name = 'outpost-a'`); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.recordCheckinAges(f.ctx); err != nil {
		t.Fatal(err)
	}
	var age float64
	var ts time.Time
	if err := conn.QueryRow(f.ctx, `select m.value, m.ts from `+storagetest.MetricRows+` m
		join metric_type t on t.id = m.metric_type_id
		join outpost n on n.platform_component_id = m.component_id
		where n.name = 'outpost-a' and t.name = $1`, writerclass.CheckinAge).Scan(&age, &ts); err != nil {
		t.Fatal(err)
	}
	if age < 9 || age > 20 {
		t.Errorf("checkin-age = %v, want about 10", age)
	}
	if d := time.Since(ts); d < -time.Minute || d > time.Minute {
		t.Errorf("sample time %s is not near now", ts)
	}
}
