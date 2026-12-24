package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestInsertLogLines round-trips the raw-log lane (ADR-0066): log lines are
// untyped arrival owned by a component (#589), read back newest-first, with
// severity/facility (the retention/routing axes) and the freeform attributes and
// labels preserved. A line whose owner does not exist violates the component FK.
func TestInsertLogLines(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}

	now := time.Now().UTC()
	err = gw.InsertLogLines(ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: "disp-1", Source: "syslog", Severity: "info", Facility: "kern", Message: "link state changed to up", TS: now.Add(-2 * time.Minute)},
		{OwnerKind: "component", OwnerID: "disp-1", Source: "syslog", Severity: "err", Facility: "daemon", Message: "codec unreachable", Attributes: []byte(`{"code":504}`), Labels: []byte(`{"class":"firmware"}`), CorrelationID: "sess-9", TS: now},
	})
	if err != nil {
		t.Fatalf("insert log lines: %v", err)
	}

	got, err := gw.ListComponentLogs(ctx, "disp-1", storage.Trailing(time.Hour), 10, storage.LogFilter{})
	if err != nil {
		t.Fatalf("list logs: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("list logs: want 2, got %d", len(got))
	}
	// Newest first: the err/daemon line with its structured attributes and
	// labels, its severity on the canonical set (#1145).
	n := got[0]
	if n.Message != "codec unreachable" || n.Severity != "error" || n.Facility != "daemon" ||
		n.Source != "syslog" || n.CorrelationID != "sess-9" ||
		string(n.Attributes) != `{"code": 504}` || string(n.Labels) != `{"class": "firmware"}` {
		t.Fatalf("newest log: unexpected row %+v", n)
	}
	if got[1].Message != "link state changed to up" || got[1].Severity != "info" {
		t.Fatalf("oldest log: want info 'link state changed to up', got %+v", got[1])
	}

	// The window counts back over arrival (#1145): both lines arrived just
	// now, so a one-minute window holds both, though one claims a time two
	// minutes old, and the newer arrival reads first.
	windowed, err := gw.ListComponentLogs(ctx, "disp-1", storage.Trailing(time.Minute), 10, storage.LogFilter{})
	if err != nil {
		t.Fatalf("list windowed logs: %v", err)
	}
	if len(windowed) != 2 || windowed[0].Message != "codec unreachable" {
		t.Fatalf("windowed logs: want both lines, the later arrival first, got %+v", windowed)
	}

	// An owner component that does not exist violates the component FK.
	if err := gw.InsertLogLines(ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: "ghost", Message: "x", TS: now},
	}); err == nil {
		t.Fatal("insert with unknown owner: want error, got nil")
	}
}

// TestInsertOutpostLogs round-trips the self-log lane (ADR-0066) on its own table:
// an outpost's log lines land in outpost_log keyed to the outpost's user_id (#589
// split them out of log_line), read back newest-first by ListOutpostLogs, with
// empty severity/facility coalesced to "". An outpost's line never surfaces on a
// component's log read: the tables are disjoint by construction.
func TestInsertOutpostLogs(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-1"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}

	now := time.Now().UTC()
	if err := gw.InsertOutpostLogs(ctx, []storage.OutpostLogWrite{
		{Outpost: "edge-1", Source: "outpost", Message: "connected to bus", TS: now.Add(-time.Minute)},
		{Outpost: "edge-1", Source: "outpost", Severity: "info", Facility: "collection", Message: "worklist pulled", Attributes: []byte(`{"tasks":2}`), TS: now},
	}); err != nil {
		t.Fatalf("insert outpost logs: %v", err)
	}

	got, err := gw.ListOutpostLogs(ctx, "edge-1", storage.Trailing(time.Hour), 10)
	if err != nil {
		t.Fatalf("list outpost logs: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("list outpost logs: want 2, got %d", len(got))
	}
	if got[0].Message != "worklist pulled" || got[0].Facility != "collection" ||
		string(got[0].Attributes) != `{"tasks": 2}` {
		t.Fatalf("newest outpost log: unexpected row %+v", got[0])
	}
	// The line with no severity/facility coalesces those columns to "".
	if got[1].Message != "connected to bus" || got[1].Severity != "" || got[1].Facility != "" {
		t.Fatalf("oldest outpost log: want empty severity/facility, got %+v", got[1])
	}

	// An outpost's line does not surface on a component log read: a fresh component
	// sees nothing.
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-x"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	compLogs, err := gw.ListComponentLogs(ctx, "disp-x", storage.Trailing(time.Hour), 10, storage.LogFilter{})
	if err != nil {
		t.Fatalf("list component logs: %v", err)
	}
	if len(compLogs) != 0 {
		t.Fatalf("component log read leaked outpost lines: %+v", compLogs)
	}

	// An outpost that does not exist is a named error, not an FK violation.
	if err := gw.InsertOutpostLogs(ctx, []storage.OutpostLogWrite{
		{Outpost: "ghost-outpost", Message: "x", TS: now},
	}); err == nil {
		t.Fatal("insert with unknown outpost: want error, got nil")
	}
}

// The system-scoped log read (#793): the members' raw lines merged newest
// first, each naming the component that wrote it. Mirrors ListSystemEvents.
func TestListSystemLogs(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}

	all := scope.Set{All: true}
	sys, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room-b"}, all, all, all)
	if err != nil {
		t.Fatalf("create system: %v", err)
	}
	for _, n := range []string{"disp-9", "stray-9"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all); err != nil {
			t.Fatalf("create %s: %v", n, err)
		}
	}
	if err := gw.AddMember(ctx, "", "room-b", "disp-9", all, all, all, all); err != nil {
		t.Fatalf("add member: %v", err)
	}
	now := time.Now().UTC()
	if err := gw.InsertLogLines(ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: "disp-9", Message: "link up", Severity: "info", TS: now.Add(-1 * time.Minute)},
		{OwnerKind: "component", OwnerID: "stray-9", Message: "not ours", Severity: "info", TS: now},
	}); err != nil {
		t.Fatalf("insert logs: %v", err)
	}

	got, err := gw.ListSystemLogs(ctx, sys.ID, storage.Trailing(time.Hour), 10, storage.LogFilter{}, all)
	if err != nil {
		t.Fatalf("list system logs: %v", err)
	}
	if len(got) != 1 || got[0].Message != "link up" || got[0].Component != "disp-9" {
		t.Fatalf("got %+v, want only the member's line, named", got)
	}
}

// A system's log sources name only the channels of members the caller's
// component:read admits, as its lines do (#3040): a member outside it does
// not leak its channel names through the source filter's choices.
func TestListSystemLogSourcesKeepsToComponentRead(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	sys, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room-src"}, all, all, all)
	if err != nil {
		t.Fatalf("create system: %v", err)
	}
	ids := map[string]string{}
	for _, n := range []string{"seen-9", "hidden-9"} {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all)
		if err != nil {
			t.Fatalf("create %s: %v", n, err)
		}
		ids[n] = c.ID
		if err := gw.AddMember(ctx, "", "room-src", n, all, all, all, all); err != nil {
			t.Fatalf("add member %s: %v", n, err)
		}
	}
	now := time.Now().UTC()
	if err := gw.InsertLogLines(ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: "seen-9", Source: "syslog", Message: "link up", TS: now.Add(-time.Minute)},
		{OwnerKind: "component", OwnerID: "hidden-9", Source: "secret-channel", Message: "not yours", TS: now.Add(-time.Minute)},
	}); err != nil {
		t.Fatalf("insert logs: %v", err)
	}
	everyone, err := gw.ListSystemLogSources(ctx, sys.ID, storage.Trailing(time.Hour), all)
	if err != nil {
		t.Fatalf("list sources: %v", err)
	}
	if strings.Join(everyone, ",") != "secret-channel,syslog" {
		t.Fatalf("all scope: got %v, want both members' channels", everyone)
	}
	only := scope.Set{Resource: "component", IDs: []string{ids["seen-9"]}}
	got, err := gw.ListSystemLogSources(ctx, sys.ID, storage.Trailing(time.Hour), only)
	if err != nil {
		t.Fatalf("list scoped sources: %v", err)
	}
	if strings.Join(got, ",") != "syslog" {
		t.Fatalf("scoped: got %v, want only the admitted member's channel", got)
	}
}

// TestEveryLogLineWriteSharesTheTableTheCapsAndTheFilters (#1145): the
// gateway holds every log_line write to RFC 5424's canonical severity (an
// alias mapped, an unknown word kept as severity_raw) and to the caps, stamps
// its receipt, and the reads filter by a severity threshold and a source,
// listing the window's sources whatever the filter.
func TestEveryLogLineWriteSharesTheTableTheCapsAndTheFilters(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-9"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	now := time.Now().UTC()
	long := strings.Repeat("x", 40<<10)
	if err := gw.InsertLogLines(ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: "panel-9", Source: "nvp", Severity: "WARN", Message: "backlight driver reset", TS: now.Add(-4 * time.Minute)},
		{OwnerKind: "component", OwnerID: "panel-9", Source: "nvp", Severity: "loud", Message: "a stray word", TS: now.Add(-3 * time.Minute)},
		{OwnerKind: "component", OwnerID: "panel-9", Source: "syslog", Severity: "crit", Message: "fan stalled", TS: now.Add(-2 * time.Minute)},
		{OwnerKind: "component", OwnerID: "panel-9", Source: "syslog", Severity: "info", Message: long, TS: now.Add(-time.Minute)},
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := gw.ListComponentLogs(ctx, "panel-9", storage.Trailing(time.Hour), 10, storage.LogFilter{})
	if err != nil || len(got) != 4 {
		t.Fatalf("list = %d %v", len(got), err)
	}
	byMsg := map[string]storage.LogLine{}
	for _, l := range got {
		if len(l.Message) > 64 {
			byMsg["long"] = l
			continue
		}
		byMsg[l.Message] = l
	}
	if byMsg["backlight driver reset"].Severity != "warning" || byMsg["fan stalled"].Severity != "critical" {
		t.Fatalf("aliases = %q / %q", byMsg["backlight driver reset"].Severity, byMsg["fan stalled"].Severity)
	}
	stray := byMsg["a stray word"]
	if stray.Severity != "" || !strings.Contains(string(stray.Attributes), `"severity_raw": "loud"`) {
		t.Fatalf("an unknown word = %q %s", stray.Severity, stray.Attributes)
	}
	if l := byMsg["long"]; len(l.Message) != 16<<10 || !strings.Contains(string(l.Attributes), `"truncated": true`) {
		t.Fatalf("a 40 KiB line = %d bytes %s", len(l.Message), l.Attributes)
	}
	for _, l := range got {
		if l.ReceivedAt == nil || time.Since(*l.ReceivedAt) > time.Minute {
			t.Fatalf("received_at = %v, want the database's receipt", l.ReceivedAt)
		}
	}

	warnUp, err := gw.ListComponentLogs(ctx, "panel-9", storage.Trailing(time.Hour), 10, storage.LogFilter{Severity: "warning"})
	if err != nil || len(warnUp) != 2 {
		t.Fatalf("warning and worse = %+v %v, want the warning and the critical line", warnUp, err)
	}
	nvp, err := gw.ListComponentLogs(ctx, "panel-9", storage.Trailing(time.Hour), 10, storage.LogFilter{Source: "nvp"})
	if err != nil || len(nvp) != 2 {
		t.Fatalf("source nvp = %d %v, want 2", len(nvp), err)
	}
	both, err := gw.ListComponentLogs(ctx, "panel-9", storage.Trailing(time.Hour), 10, storage.LogFilter{Severity: "error", Source: "syslog"})
	if err != nil || len(both) != 1 || both[0].Message != "fan stalled" {
		t.Fatalf("error and worse from syslog = %+v %v", both, err)
	}
	if _, err := gw.ListComponentLogs(ctx, "panel-9", storage.Trailing(time.Hour), 10, storage.LogFilter{Severity: "warn"}); !errors.Is(err, storage.ErrUnknownSeverity) {
		t.Fatalf("an alias as a filter = %v, want ErrUnknownSeverity (the filter takes the canonical word)", err)
	}
	sources, err := gw.ListComponentLogSources(ctx, "panel-9", storage.Trailing(time.Hour), false)
	if err != nil || strings.Join(sources, ",") != "nvp,syslog" {
		t.Fatalf("sources = %v %v", sources, err)
	}
}

// TestALogLineWithANulOrAnOldClockStillLands (adversarial review of #1145,
// findings 2 and 7): a NUL in any field is replaced rather than failing the
// insert (and the batch with it), and a line whose own time is far in the
// past (a component whose clock reset) still reads in the last 24 hours,
// since the reads window and order on its arrival.
func TestALogLineWithANulOrAnOldClockStillLands(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-nul"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	if err := gw.InsertLogLines(ctx, []storage.LogLineWrite{{
		OwnerKind: "component", OwnerID: "panel-nul", Instance: "tel\x00net", Source: "tel\x00net", Facility: "pa\x00nel",
		Message: "\x00EVT SCENE presentation\r\x00", Attributes: []byte(`{"raw":"a\u0000b"}`),
		TS: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
	}}); err != nil {
		t.Fatalf("a line carrying NUL failed its insert: %v", err)
	}
	got, err := gw.ListComponentLogs(ctx, "panel-nul", storage.Trailing(24*time.Hour), 10, storage.LogFilter{})
	if err != nil || len(got) != 1 {
		t.Fatalf("a line from a reset clock in the 24h read = %d %v, want it there by its arrival", len(got), err)
	}
	l := got[0]
	for _, field := range []string{l.Message, l.Facility, l.Source, l.Instance, string(l.Attributes)} {
		if strings.ContainsRune(field, 0) || strings.Contains(field, `\u0000`) {
			t.Fatalf("a NUL reached the stored line: %+v %s", l, l.Attributes)
		}
	}
	if l.TS.UTC().Year() != 2000 || l.ReceivedAt == nil || time.Since(*l.ReceivedAt) > time.Minute {
		t.Fatalf("ts %v received %v, want the line's own time kept beside its arrival", l.TS, l.ReceivedAt)
	}
}
