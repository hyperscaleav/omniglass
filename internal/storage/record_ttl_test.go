package storage_test

import (
	"testing"
	"time"
)

// The time to live of a record a service stopped reporting (#3773): the timed
// pass takes it off the unmatched list however quiet the service is, lets go of
// one that keeps nothing, and leaves stored history to its own retention.

const recordTTL = 7 * 24 * time.Hour

// quiet puts back when each named record, or every one, was last heard, past
// the time to live.
func (r *matchRig) quiet(values ...string) {
	r.t.Helper()
	if len(values) == 0 {
		values = nil
	}
	past := (recordTTL + 25*time.Hour).String()
	_, err := r.conn.Exec(r.ctx, `update service_record set heard_at = now() - $1::interval where $2::text[] is null or value = any($2)`, past, values)
	r.must(err)
	_, err = r.conn.Exec(r.ctx, `update unmatched_record set last_heard_at = now() - $1::interval where $2::text[] is null or value = any($2)`, past, values)
	r.must(err)
}

// expire runs the pass to its end, limit rows at once.
func (r *matchRig) expire(limit int) {
	r.t.Helper()
	for {
		n, err := r.gw.PruneUnmatchedRecords(r.ctx, time.Now().Add(-recordTTL), limit)
		r.must(err)
		if n > int64(limit) {
			r.t.Fatalf("one part took %d rows, want at most %d", n, limit)
		}
		if n < int64(limit) {
			return
		}
	}
}

func (r *matchRig) has(value string) bool {
	r.t.Helper()
	return r.count(`select count(*) from service_record where value = $1`, value) == 1
}

func (r *matchRig) listed(value string) bool {
	r.t.Helper()
	return r.count(`select count(*) from unmatched_record where value = $1`, value) == 1
}

// A service that stops sending entirely loses its unmatched records, and what
// they sent stays. A record a link names, or ever named, stays.
func TestAQuietServicesUnmatchedRecordsGoAfterTheirTimeToLive(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.landValues("12.5", "1.0")
	r.sends("cloud", sent{"d1", "on", 1, r.day0.Add(-time.Hour)})
	r.hears("cloud", "ucc-device-id", "silent", "serial-number=SN2")
	r.hears("cloud", "ucc-device-id", "linked", "serial-number=SN3")
	r.hand("linked", "codec-1")
	r.hears("cloud", "ucc-device-id", "ended", "serial-number=SN4")
	r.hand("ended", "codec-2")
	r.end("ended", "codec-2")
	r.hears("cloud", "ucc-device-id", "ended", "serial-number=SN4")
	history := func() int {
		return r.count(`select (select count(*) from metric m join metric_series s on s.id = m.series_id join service_record x on x.id = s.record_id where x.value = 'd1')
			+ (select count(*) from property p join service_record x on x.id = p.record_id where x.value = 'd1')`)
	}
	sent := history()
	if sent == 0 || r.keptValues() == 0 {
		t.Fatalf("d1 stored %d rows and %d values to read, want some of each", sent, r.keptValues())
	}
	r.quiet()
	r.expire(100)
	for _, v := range []string{"d1", "silent", "ended"} {
		if r.listed(v) {
			t.Errorf("%s is still on the unmatched list", v)
		}
	}
	if !r.has("d1") || history() != sent {
		t.Errorf("d1 kept %v with %d rows, want its record and all %d rows", r.has("d1"), history(), sent)
	}
	if n := r.keptValues(); n != 0 {
		t.Errorf("%d values kept to read for a record off the list, want none", n)
	}
	if r.has("silent") {
		t.Error("a record with nothing stored was kept")
	}
	if !r.has("linked") || !r.has("ended") {
		t.Errorf("linked kept %v, once linked kept %v, want both", r.has("linked"), r.has("ended"))
	}
}

// A record heard again while the pass runs stays: what a landing holds is
// passed over.
func TestARecordHeardAgainAsItExpiresStays(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.hears("cloud", "ucc-device-id", "again", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "gone", "serial-number=SN2")
	r.quiet()
	lands, err := r.conn.Begin(r.ctx)
	r.must(err)
	_, err = lands.Exec(r.ctx, `update unmatched_record set last_heard_at = now() where value = 'again'`)
	r.must(err)
	_, err = lands.Exec(r.ctx, `update service_record set heard_at = now() where value = 'again'`)
	r.must(err)
	r.expire(100)
	r.must(lands.Commit(r.ctx))
	if !r.has("again") || !r.listed("again") {
		t.Errorf("the record heard as the pass ran: kept %v, listed %v, want both", r.has("again"), r.listed("again"))
	}
	if r.has("gone") || r.listed("gone") {
		t.Errorf("the silent one: kept %v, listed %v, want neither", r.has("gone"), r.listed("gone"))
	}
}

// Each part of a pass is bounded, over the list and the records both, and the
// parts together take everything.
func TestUnmatchedRecordsExpireInBoundedParts(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, v := range []string{"a", "b", "c", "d", "e"} {
		r.hears("cloud", "ucc-device-id", v, "serial-number="+v)
	}
	r.quiet()
	r.expire(3)
	if n := r.count(`select (select count(*) from service_record) + (select count(*) from unmatched_record)`); n != 0 {
		t.Errorf("%d rows left, want none", n)
	}
}

// The list shows what the setting keeps, and no older.
func TestTheUnmatchedListFollowsItsSetting(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	_, err := r.conn.Exec(r.ctx, `update unmatched_record set last_heard_at = now() - interval '10 days'`)
	r.must(err)
	listed := func() int {
		us, err := r.gw.ListUnmatchedRecords(r.ctx, "cloud", all, all)
		r.must(err)
		return len(us)
	}
	if n := listed(); n != 0 {
		t.Errorf("%d listed at the default, want none", n)
	}
	_, err = r.gw.MergePatchSettingBinding(r.ctx, "", "platform", "retention", map[string]any{"unmatched_record_days": float64(30)})
	r.must(err)
	if n := listed(); n != 1 {
		t.Errorf("%d listed at 30 days, want 1", n)
	}
}
