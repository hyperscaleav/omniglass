package storage_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/accesspath"
)

// A line a service sends about a record follows the record's link to a system
// (#3772) as it does to a component: it waits under the record, goes to the
// system when linked, and comes back when the link is purged.
func TestALogLineFollowsItsRecordsLinkToASystem(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.system("sys-1", "")
	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)})
	at := time.Now().UTC().Add(-time.Minute)
	r.mentions("cloud", "d1", at)
	reads := func() string {
		t.Helper()
		storage.ExportWaitRecordValues(r.gw)
		sys, err := r.gw.ListSystemLogs(r.ctx, r.ids["sys-1"], storage.HistoryRange{Window: 24 * time.Hour}, 100, storage.LogFilter{}, all)
		r.must(err)
		own, err := r.gw.ListComponentLogs(r.ctx, "cloud", storage.HistoryRange{Window: 24 * time.Hour}, 100, storage.LogFilter{Unlinked: true})
		r.must(err)
		return fmt.Sprint(len(sys), " ", len(own))
	}
	if got := reads(); got != "0 1" {
		t.Errorf("unlinked: the system and the service read %s, want 0 1", got)
	}
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "system", Downstream: "sys-1", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
	r.must(err)
	// A line made by hand starts now: the one before stays with the record.
	later := time.Now().UTC()
	r.mentions("cloud", "d1", later)
	if got := reads(); got != "1 1" {
		t.Errorf("linked by hand: the system and the service read %s, want 1 1", got)
	}
	id := r.relationship("manages_relationship", "cloud", "d1")
	r.must(r.gw.EndRelationship(r.ctx, "", id, allRelScopes()))
	if got := reads(); got != "1 1" {
		t.Errorf("ended: the system and the service read %s, want the past where it was, 1 1", got)
	}
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	if got := reads(); got != "0 2" {
		t.Errorf("purged: the system and the service read %s, want 0 2", got)
	}
}

// A service's delete counts a system that holds only a line of its own, and
// takes the line.
func TestAServiceDeleteCountsASystemsLogLine(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.system("sys-1", "")
	r.sends("cloud", sent{"d0", "on", 1, r.hour(0)})
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "system", Downstream: "sys-1", Key: "ucc-device-id", Value: "d5"}, allRelScopes())
	r.must(err)
	r.mentions("cloud", "d5", r.hour(0))
	// Only the line is left to count it by.
	_, err = r.conn.Exec(r.ctx, `delete from event where system_id = $1`, r.ids["sys-1"])
	r.must(err)
	got, err := r.gw.PreviewDeleteComponent(r.ctx, "cloud", all, all, storage.Edits{Components: all, Systems: all})
	r.must(err)
	if got.Systems != 1 {
		t.Errorf("%+v lose history, want one system", got)
	}
	r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
	if n := r.count(`select count(*) from log_line where system_id = $1`, r.ids["sys-1"]); n != 0 {
		t.Errorf("sys-1 keeps %d lines of the deleted service", n)
	}
}

// Reading one system's lines searches the system's own index, however many
// lines other systems and components hold.
func TestASystemsLogLinesAreReadByTheirIndex(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.system("sys-1", "")
	r.system("sys-2", "")
	for _, q := range []string{
		`insert into log_line (system_id, upstream_component_id, source, message, received_at)
			select case when n % 100 = 0 then $1::uuid else $2::uuid end, $3::uuid, 'push', 'line', now() - n * interval '1 second' from generate_series(1, 20000) n`,
		`insert into log_line (component_id, source, message, received_at)
			select $3::uuid, 'push', 'line', now() - n * interval '1 second' from generate_series(1, 20000) n where $1::uuid <> $2::uuid`,
	} {
		_, err := r.conn.Exec(r.ctx, q, r.ids["sys-1"], r.ids["sys-2"], r.ids["cloud"])
		r.must(err)
	}
	_, err := r.conn.Exec(r.ctx, `analyze log_line`)
	r.must(err)
	plan, err := accesspath.Explain(r.ctx, r.conn, storage.ExportSystemLinesSQL(), r.ids["sys-1"])
	r.must(err)
	found := false
	for _, s := range plan.Scans("log_line") {
		if s.Node == "Seq Scan" {
			t.Errorf("a system's lines read the whole table: %s", plan)
		}
		found = found || (s.Index == "log_line_system_arrival_idx" && s.Cond != "")
	}
	if !found {
		t.Errorf("a system's lines are not found by log_line_system_arrival_idx: %s", plan)
	}
}
