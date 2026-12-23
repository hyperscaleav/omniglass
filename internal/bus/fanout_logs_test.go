package bus

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// logsHeld is every log line, as component, message and the managing component it came
// through ("-" for none), sorted.
func (f *fanIngest) logsHeld(t *testing.T) []string {
	t.Helper()
	// A line under a room record is shown by the record's value: its key's
	// id is no part of what these tests read.
	rows, err := f.conn.Query(f.ctx, `select c.name, l.message, coalesce(o.name, '-'),
			replace(l.instance, (select id::text from property_type where name = 'ucc-room-id') || ':', '')
		from log_line l join component c on c.id = l.component_id left join component o on o.id = l.upstream_component_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c, m, o, i string
		if err := rows.Scan(&c, &m, &o, &i); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|[%s]", c, m, o, i))
	}
	sort.Strings(out)
	return out
}

// codecFixture adds a component the managing component reports on, by record zr-c.
func (f *fanIngest) withCodec(t *testing.T) {
	t.Helper()
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "codec-1"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	f.manage(t, "meetings-cloud", "zr-c", "component", "codec-1")
}

// TestALogLineLandsOnItsRecordsComponentOnce is #3739's landing, as #3820
// stores it: a log line naming a record lands once, on the managing component
// under the record, on both arrivals, and the component the record is about
// reads it, naming the managing component it came through. Any other line is
// the managing component's own and shows on its Logs: one about a system or an
// unmatched record, which no other page reads, one naming no record, and one
// naming an invalid one. A batch of log lines alone lands too.
func TestALogLineLandsOnItsRecordsComponentOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	line := func(msg string, id *ogv1.Identity) *ogv1.LogLine {
		return &ogv1.LogLine{Message: msg, Severity: "info", Identity: id, Source: "rooms-feed"}
	}
	zrC := &ogv1.Identity{Key: "ucc-room-id", Value: "zr-c"}
	lines := func() []*ogv1.LogLine {
		return []*ogv1.LogLine{
			line("on the codec", zrC),
			line("about nothing", nil),
			line("unmatched record", room("zr-x")),
			line("invalid record", &ogv1.Identity{Key: "ucc-room-id"}),
			line("about a system", room("zr-a")),
		}
	}
	want := []string{
		"meetings-cloud|about a system|-|[]",
		"meetings-cloud|about nothing|-|[]",
		"meetings-cloud|invalid record|-|[]",
		"meetings-cloud|on the codec|-|[zr-c]",
		"meetings-cloud|unmatched record|-|[]",
	}
	for _, lane := range []string{"webhook", "outpost"} {
		f := newFanIngest(t)
		f.withCodec(t)
		var subject string
		var ev *ogv1.TelemetryBatch
		if lane == "webhook" {
			subject, ev = f.webhookLane(&ogv1.TelemetryBatch{Logs: lines()})
		} else {
			subject, ev = f.outpostLane(&ogv1.TelemetryBatch{TaskLogs: lines()})
		}
		f.deliver(t, subject, ev, "")
		got := f.logsHeld(t)
		// The task lane stamps its endpoint as the line's instance on the
		// managing component's own lines; a line under a record names the
		// record.
		if lane == "outpost" {
			for i := range got {
				got[i] = strings.Replace(got[i], "|[http]", "|[]", 1)
			}
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: log lines =\n%s\nwant\n%s", lane, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		// The codec reads its line, naming the managing component it came
		// through.
		codec, err := f.gw.ListComponentLogs(f.ctx, "codec-1", storage.Trailing(time.Hour), 10, storage.LogFilter{})
		if err != nil || len(codec) != 1 || codec[0].Message != "on the codec" || codec[0].UpstreamID != f.managedBy || codec[0].Instance != "" {
			t.Errorf("%s: codec-1 reads %+v (%v), want its one line, through meetings-cloud, at no instance", lane, codec, err)
		}
		// Every other line shows on the managing component's own Logs, and the
		// codec's does not.
		own, err := f.gw.ListComponentLogs(f.ctx, "meetings-cloud", storage.Trailing(time.Hour), 10, storage.LogFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var shown []string
		for _, l := range own {
			shown = append(shown, l.Message)
		}
		sort.Strings(shown)
		if want := "about a system, about nothing, invalid record, unmatched record"; strings.Join(shown, ", ") != want {
			t.Errorf("%s: meetings-cloud's Logs show %q, want %q", lane, strings.Join(shown, ", "), want)
		}
		// The unmatched record is heard, so it shows among the managing component's unmatched records.
		if n := f.count(t, `select count(*) from unmatched_record where upstream_component_id = $1`, f.managedBy); n != 1 {
			t.Errorf("%s: %d unmatched records, want the one the unmatched line named", lane, n)
		}
		// A redelivery of the same batch lands nothing twice.
		f.deliver(t, subject, ev, "fan-1")
		if n := len(f.logsHeld(t)); n != len(want) {
			t.Errorf("%s: %d lines after a redelivery, want %d", lane, n, len(want))
		}
	}
}

// TestALogLineFollowsTheRelationshipEnd: a line naming a record whose
// relationship ended is the managing component's own, since no component reads
// it, and the component the record described before does not (#3820).
func TestALogLineFollowsTheRelationshipEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "codec-1"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	rel := f.manage(t, "meetings-cloud", "zr-c", "component", "codec-1")
	f.end(t, rel)
	subject, ev := f.webhookLane(&ogv1.TelemetryBatch{Logs: []*ogv1.LogLine{{Message: "late", Identity: &ogv1.Identity{Key: "ucc-room-id", Value: "zr-c"}}}})
	f.deliver(t, subject, ev, "")
	if got := f.logsHeld(t); len(got) != 1 || got[0] != "meetings-cloud|late|-|[]" {
		t.Errorf("log lines = %v, want the one on the managing component, as its own", got)
	}
	if codec, err := f.gw.ListComponentLogs(f.ctx, "codec-1", storage.Trailing(time.Hour), 10, storage.LogFilter{}); err != nil || len(codec) != 0 {
		t.Errorf("codec-1 reads %+v (%v), want no line: the record no longer described it", codec, err)
	}
}

// TestARecordsLinesStayOffItsServiceOnceItsComponentGoes: a record linked
// before the service first named it, and that sends nothing but log lines, is
// noted as a record by those lines alone (#3820). Deleting the component takes
// the relationship, and the lines do not turn into the service's own.
func TestARecordsLinesStayOffItsServiceOnceItsComponentGoes(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	f.withCodec(t)
	all := scope.Set{All: true}
	subject, ev := f.webhookLane(&ogv1.TelemetryBatch{Logs: []*ogv1.LogLine{
		{Message: "about the codec", Identity: &ogv1.Identity{Key: "ucc-room-id", Value: "zr-c"}}, {Message: "about itself"}}})
	f.deliver(t, subject, ev, "")
	if n := f.count(t, `select count(*) from kept_record where service_id = $1 and value = 'zr-c'`, f.managedBy); n != 1 {
		t.Errorf("%d kept records for zr-c, want the one its line notes", n)
	}
	if err := f.gw.DeleteComponent(f.ctx, "", "codec-1", all, all); err != nil {
		t.Fatal(err)
	}
	own, err := f.gw.ListComponentLogs(f.ctx, "meetings-cloud", storage.Trailing(time.Hour), 10, storage.LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 1 || own[0].Message != "about itself" {
		t.Errorf("meetings-cloud's Logs show %+v once the codec is gone, want only its own line", own)
	}
}
