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

// logsHeld is every log line, as what it is about, message and the managing component it came
// through ("-" for none), sorted.
func (f *fanIngest) logsHeld(t *testing.T) []string {
	t.Helper()
	rows, err := f.conn.Query(f.ctx, `select coalesce(c.name, 'system ' || y.name, 'record ' || r.value), l.message, coalesce(o.name, '-'), l.instance
		from log_line l left join component c on c.id = l.component_id left join component o on o.id = l.upstream_component_id
		left join system y on y.id = l.system_id left join service_record r on r.id = l.record_id`)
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

// TestALogLineLandsOnItsRecordsComponentOnce is #3739's landing: a log line
// naming a record lands once on the component or system the record is about, naming
// the managing component it came through, on both arrivals (#3772). A line
// naming no record and an invalid one stay on the managing component; an
// unmatched one is kept under its record. A batch of log lines alone lands too.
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
		"codec-1|on the codec|meetings-cloud|[]",
		"meetings-cloud|about nothing|-|[]",
		"meetings-cloud|invalid record|-|[]",
		"record zr-x|unmatched record|meetings-cloud|[]",
		"system room-a|about a system|meetings-cloud|[]",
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
		// managing component's own lines; the placed line names none.
		if lane == "outpost" {
			for i := range got {
				got[i] = strings.Replace(got[i], "|[http]", "|[]", 1)
			}
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: log lines =\n%s\nwant\n%s", lane, strings.Join(got, "\n"), strings.Join(want, "\n"))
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

// TestALogLineFollowsTheRelationshipEnd: a relationship that ended places
// nothing, so a line naming its record is about the record alone (#3820). The
// managing component's own Logs page shows it.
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
	if got := f.logsHeld(t); len(got) != 1 || got[0] != "record zr-c|late|meetings-cloud|[]" {
		t.Errorf("log lines = %v, want the one about the record", got)
	}
	page, err := f.gw.ListComponentLogs(f.ctx, "meetings-cloud", storage.HistoryRange{Window: time.Hour}, 10, storage.LogFilter{Unlinked: true})
	if err != nil || len(page) != 1 || page[0].Message != "late" {
		t.Errorf("the managing component's page = %+v (%v), want the line", page, err)
	}
}
