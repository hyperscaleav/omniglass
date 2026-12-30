package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A settled command says what it observed and when (#4242). A property is
// stored only when it changes, so for a value a read found unchanged, the
// stored row's time is when the value last changed, which may be before the
// command was sent. The command shows the time of the read instead.

// observedAt sweeps, then reads the status and observed time of command id.
func observedAt(t *testing.T, gw *storage.PG, dsn string, id int64) (string, time.Time) {
	t.Helper()
	ctx := context.Background()
	if err := gw.SweepCommandSettlements(ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	var at *time.Time
	if err := connectDSN(t, dsn).QueryRow(ctx, `select status, observed_at from command where id = $1`, id).Scan(&status, &at); err != nil {
		t.Fatal(err)
	}
	if at == nil {
		return status, time.Time{}
	}
	return status, *at
}

func wantObserved(t *testing.T, status, wantStatus string, at, want time.Time) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("status = %s, want %s", status, wantStatus)
	}
	if !at.Equal(want) {
		t.Fatalf("observed_at = %s, want %s (%s off)", at.UTC(), want.UTC(), at.Sub(want))
	}
}

// longAgo is when the unchanged value was first read, to the microsecond the
// database keeps.
func longAgo() time.Time { return time.Now().Add(-time.Hour).Truncate(time.Microsecond) }

// read stamps a complete read that saw instance: arrived at at, and taken by
// the outpost, on its own clock, a second before. It returns the outpost's time.
func read(t *testing.T, rig interface {
	confirm(*testing.T, string, time.Time)
	exec(*testing.T, string, ...any)
}, instance string, at time.Time) time.Time {
	t.Helper()
	rig.confirm(t, instance, at)
	taken := at.Add(-time.Second)
	rig.exec(t, `update table_instance set last_outpost_read_at = $2 where instance = $1`, instance, taken)
	return taken
}

func TestAnUnchangedOutletShowsTheTimeOfTheReadThatSettledIt(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	before := longAgo()
	r.confirm(t, "2", before)
	r.observe(t, "2", "on", before)
	id, issued := r.issue(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 20*time.Second)
	taken := read(t, r, "2", issued.Add(5*time.Second))

	status, at := observedAt(t, r.gw, r.dsn, id)
	wantObserved(t, status, "settled", at, taken)
}

func TestAnUnchangedSwitchPortShowsTheTimeOfTheReadThatSettledIt(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	before := longAgo()
	r.confirm(t, "ge2", before)
	r.observe(t, "ge2", "on", before)
	id, issued := r.issue(t, `{"port": "ge2", "state": "on"}`, 20*time.Second)
	taken := read(t, r, "ge2", issued.Add(5*time.Second))

	status, at := observedAt(t, r.gw, r.dsn, id)
	wantObserved(t, status, "settled", at, taken)
}

// A value that changed keeps the time it changed, however many reads found it
// unchanged since.
func TestAChangedOutletKeepsTheTimeOfTheNewValue(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	before := longAgo()
	r.confirm(t, "2", before)
	r.observe(t, "2", "off", before)
	id, issued := r.issue(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 20*time.Second)
	r.observe(t, "2", "on", issued.Add(2*time.Second))
	read(t, r, "2", issued.Add(8*time.Second))

	status, at := observedAt(t, r.gw, r.dsn, id)
	wantObserved(t, status, "settled", at, issued.Add(2*time.Second))
}

// The outlet stayed off through an on: the command ends on the reading that
// matches nothing it asked, shown at the last read that found it.
func TestAnOutletThatNeverChangedShowsTheTimeOfTheLastRead(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	before := longAgo()
	r.confirm(t, "2", before)
	r.observe(t, "2", "off", before)
	id, issued := r.issue(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 100*time.Second)
	taken := read(t, r, "2", issued.Add(30*time.Second))
	// The outpost took it, so the reading is evidence against it.
	r.exec(t, `update command set dispatched_at = executed_at where id = $1`, id)

	status, at := observedAt(t, r.gw, r.dsn, id)
	wantObserved(t, status, "failed", at, taken)
}

// With no read since it was sent, a command that times out shows the old
// reading at its old time: no later read found it.
func TestACommandWithNoReadSinceKeepsTheOldTime(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	before := longAgo()
	r.confirm(t, "2", before)
	r.observe(t, "2", "on", before)
	id, _ := r.issue(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 100*time.Second)

	status, at := observedAt(t, r.gw, r.dsn, id)
	wantObserved(t, status, "timed-out", at, before)
}

// land lands one reading as ingest does: an unchanged value adds no row, and
// its series is stamped observed.
func land(t *testing.T, gw *storage.PG, w storage.KeyWriter, ev storage.PropertySampleWrite) {
	t.Helper()
	res, err := gw.LandBatch(context.Background(), storage.IngestBatch{Writer: w, Properties: []storage.PropertySampleWrite{ev}})
	if err != nil || len(res.Refused) != 0 {
		t.Fatalf("land %s: refused %v, %v", ev.Key, res.Refused, err)
	}
}

// push lands video-input on the display, on an instance its sender names.
func (r *settleRig) push(t *testing.T, instance, value string) {
	t.Helper()
	land(t, r.gw, storage.PushWriter(), storage.PropertySampleWrite{OwnerKind: "component", OwnerID: "display",
		Key: "video-input", Instance: instance, Value: value, Source: "push"})
}

// poll lands video-input from the rig's endpoint.
func (r *settleRig) poll(t *testing.T, value string) {
	t.Helper()
	land(t, r.gw, storage.OutpostWriter("switcher", "tcp"), storage.PropertySampleWrite{OwnerKind: "component", OwnerID: "switcher",
		Key: "video-input", Value: value, Source: "tcp"})
}

// stamped ages what the rig's observations have written by an hour.
func (r *settleRig) age(t *testing.T) {
	t.Helper()
	mustExec(t, r.conn, `update property set ts = ts - interval '1 hour' where provenance = 'observed'`)
	mustExec(t, r.conn, `update property_observed set observed_at = observed_at - interval '1 hour'`)
}

// reportRun stamps command id as run now, so a reading that lands from here on
// may settle it.
func (r *settleRig) reportRun(t *testing.T, id int64) {
	t.Helper()
	mustExec(t, r.conn, `update command set executed_at = now() where id = $1`, id)
}

// expire moves command id back past its settle window.
func (r *settleRig) expire(t *testing.T, id int64) {
	t.Helper()
	mustExec(t, r.conn, `update command set ts = ts - interval '1 minute' where id = $1`, id)
	mustExec(t, r.conn, `update property set ts = ts - interval '1 minute' where command_id = $1`, id)
}

func (r *settleRig) times(t *testing.T, instance string) (row, read time.Time) {
	t.Helper()
	if err := r.conn.QueryRow(r.ctx, `select p.ts, o.observed_at from property p
		join property_observed o on o.property_type_id = p.property_type_id and o.instance = p.instance and o.provenance = p.provenance
		where p.provenance = 'observed' and p.instance = $1 order by p.id desc limit 1`, instance).Scan(&row, &read); err != nil {
		t.Fatal(err)
	}
	return row, read
}

// A value no table confirms has no arrival the server recorded, so it keeps the
// time it was last changed, whatever a later read's clock says.
func TestAnUnchangedValueWithNoTableKeepsItsTime(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ ask, status string }{
		"the value asked for": {"hdmi1", "settled"},
		"neither":             {"hdmi3", "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newSettleRig(t, "")
			r.ownerLevelDisplay(t)
			r.push(t, "rx-1", "hdmi1")
			r.age(t)
			id := r.issueOwnerLevel(t, tc.ask)
			r.reportRun(t, id)
			r.push(t, "rx-1", "hdmi1")
			r.expire(t, id)
			row, _ := r.times(t, "rx-1")

			status, at := observedAt(t, r.gw, r.conn.Config().ConnString(), id)
			wantObserved(t, status, tc.status, at, row)
		})
	}
}

// The endpoint's own value, on the series the command was queued for.
func TestAnUnchangedEndpointValueKeepsItsTime(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	r.poll(t, "hdmi1")
	r.age(t)
	id := r.issueQueued(t, "hdmi1")
	r.reportRun(t, id)
	r.poll(t, "hdmi1")
	r.expire(t, id)
	row, _ := r.times(t, "")

	status, at := observedAt(t, r.gw, r.conn.Config().ConnString(), id)
	wantObserved(t, status, "settled", at, row)
}

// A reply that settles a command records no observed value or time.
func TestACommandSettledByItsReplyShowsNoObservedTime(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	id := r.issueAndDispatch(t, "hdmi2")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT hdmi2"); err != nil {
		t.Fatal(err)
	}
	status, at := observedAt(t, r.gw, r.conn.Config().ConnString(), id)
	wantObserved(t, status, "settled", at, time.Time{})
}

// A value that comes through a managing component is confirmed by no table
// read of the component's own, so it keeps its time too.
func TestAnUnchangedManagedValueKeepsItsTime(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	mute := func() {
		t.Helper()
		res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
			Writer: storage.FanoutWriter(r.ucc), Relationships: []string{r.rel}, Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.codec,
				Key: "mute", Value: "true", Source: "ucc-cloud/feed", TS: r.dbNow(t),
				Record: &storage.RecordRef{IdentityKey: storage.IdentityKey{Key: "ucc-room-id", Value: "D-1"}}}}}})
		if err != nil || len(res.Refused) != 0 {
			t.Fatalf("land the platform's mute: refused %v, %v", res.Refused, err)
		}
	}
	mute()
	r.exec(t, `update property set ts = ts - interval '1 hour' where provenance = 'observed'`)
	r.exec(t, `update property_observed set observed_at = observed_at - interval '1 hour'`)
	cmd := r.mustIssue(t, "set-device-mute", `"true"`, "")
	r.pull(t, "outpost-a")
	r.exec(t, `update command set executed_at = now() where id = $1`, cmd.ID)
	mute()
	r.exec(t, `update command set ts = ts - interval '1 minute' where id = $1`, cmd.ID)
	r.exec(t, `update property set ts = ts - interval '1 minute' where command_id = $1`, cmd.ID)
	var row time.Time
	if err := r.conn.QueryRow(r.ctx, `select ts from property where component_id = $1::uuid and provenance = 'observed' and source = 'ucc-cloud/feed'
		order by id desc limit 1`, r.codec).Scan(&row); err != nil {
		t.Fatal(err)
	}

	if n := r.count(t, `select count(*) from property where component_id = $1::uuid and provenance = 'observed' and source = 'ucc-cloud/feed'`, r.codec); n != 1 {
		t.Fatalf("the unchanged value landed %d rows, want one", n)
	}
	status, at := observedAt(t, r.gw, r.conn.Config().ConnString(), cmd.ID)
	wantObserved(t, status, "settled", at, row)
}

// An outpost's clock may run behind the database's, dating a change before the
// command that made it. It changed all the same, so it keeps its own time: the
// database's order of the rows says which side of the command it is on.
func TestAChangeFromASlowOutpostClockKeepsItsOwnTime(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	before := longAgo()
	r.confirm(t, "2", before)
	r.observe(t, "2", "off", before)
	id, issued := r.issue(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 20*time.Second)
	r.observe(t, "2", "on", issued.Add(-8*time.Second))
	read(t, r, "2", issued.Add(8*time.Second))

	status, at := observedAt(t, r.gw, r.dsn, id)
	wantObserved(t, status, "settled", at, issued.Add(-8*time.Second))
}

// An outpost's clock may run ahead of the database's, dating a read taken
// before the command as if after it. Whether a read came after the command is
// the server's to say, never a comparison of the two clocks, and no time shown
// is later than the server can vouch for.

var aheadBy = []time.Duration{10 * time.Second, 2 * time.Minute}

// settledAt reads when command id was settled.
func settledAt(t *testing.T, dsn string, id int64) time.Time {
	t.Helper()
	var at time.Time
	if err := connectDSN(t, dsn).QueryRow(context.Background(), `select settled_at from command where id = $1`, id).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

// aheadOutlet is outlet 2 read on, age before now, by an outpost d ahead, and
// then not again until the test says so. The command is issued 20 s ago.
func aheadOutlet(t *testing.T, ask string, age, d time.Duration) (r *gateRig, id int64, issued, arrived time.Time) {
	t.Helper()
	r = newGateRig(t)
	arrived = time.Now().Add(-age).Truncate(time.Microsecond)
	row := arrived.Add(d)
	r.observe(t, "2", "on", row)
	r.confirm(t, "2", arrived)
	r.exec(t, `update table_instance set last_outpost_read_at = $1 where instance = '2'`, row)
	id, issued = r.issue(t, "set-outlet", `{"outlet": 2, "state": "`+ask+`"}`, 20*time.Second)
	return r, id, issued, arrived
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func TestAnOutpostAheadWithNoReadSinceShowsNoLaterTime(t *testing.T) {
	t.Parallel()
	for _, d := range aheadBy {
		t.Run(d.String(), func(t *testing.T) {
			t.Parallel()
			r, id, _, arrived := aheadOutlet(t, "on", 117*time.Second, d)
			r.exec(t, `update command set ts = ts - interval '80 seconds' where id = $1`, id)
			r.exec(t, `update property set ts = ts - interval '80 seconds' where command_id = $1`, id)

			status, at := observedAt(t, r.gw, r.dsn, id)
			// The command was issued 100 s ago. A lead too small to date the
			// old value after that leaves its own time, as before.
			want := arrived
			if own := arrived.Add(d); own.Before(time.Now().Add(-100 * time.Second)) {
				want = own
			}
			wantObserved(t, status, "timed-out", at, want)
		})
	}
}

func TestAnOutpostAheadShowsAReadSinceIssueNoLaterThanItArrived(t *testing.T) {
	t.Parallel()
	for _, d := range aheadBy {
		t.Run(d.String(), func(t *testing.T) {
			t.Parallel()
			r, id, issued, _ := aheadOutlet(t, "on", 37*time.Second, d)
			arrived := issued.Add(5 * time.Second)
			r.confirm(t, "2", arrived)
			r.exec(t, `update table_instance set last_outpost_read_at = $1 where instance = '2'`, arrived.Add(d))

			status, at := observedAt(t, r.gw, r.dsn, id)
			wantObserved(t, status, "settled", at, arrived)
		})
	}
}

// A change the command made is dated by a clock ahead: it is shown no later
// than the command settled.
func TestAChangeFromAFastOutpostClockIsNotShownAfterTheSettle(t *testing.T) {
	t.Parallel()
	for _, d := range aheadBy {
		t.Run(d.String(), func(t *testing.T) {
			t.Parallel()
			r := newGateRig(t)
			before := longAgo()
			r.confirm(t, "2", before)
			r.observe(t, "2", "off", before)
			id, issued := r.issue(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 5*time.Second)
			r.observe(t, "2", "on", issued.Add(2*time.Second+d))
			read(t, r, "2", issued.Add(3*time.Second))

			status, at := observedAt(t, r.gw, r.dsn, id)
			wantObserved(t, status, "settled", at, earlier(issued.Add(2*time.Second+d), settledAt(t, r.dsn, id)))
		})
	}
}

// A plain value has no arrival the server recorded, so with a read since issue
// or without one it keeps the old time, never later than the command's issue.
// With no read since, the old value settles nothing, however new its clock
// makes it look (#4335).
func TestAPlainValueFromAFastOutpostClockKeepsTheOldTime(t *testing.T) {
	t.Parallel()
	for _, d := range aheadBy {
		for _, since := range []bool{false, true} {
			agrees := "timed-out"
			if since {
				agrees = "settled"
			}
			for ask, status := range map[string]string{"hdmi1": agrees, "hdmi3": "failed"} {
				t.Run(fmt.Sprintf("%s/read-since=%v/%s", d, since, status), func(t *testing.T) {
					t.Parallel()
					r := newSettleRig(t, "")
					r.ownerLevelDisplay(t)
					r.push(t, "rx-1", "hdmi1")
					move := fmt.Sprintf("%d seconds", int((d - 17*time.Second).Seconds()))
					mustExec(t, r.conn, `update property set ts = ts + $1::interval where provenance = 'observed'`, move)
					mustExec(t, r.conn, `update property_observed set observed_at = observed_at + $1::interval`, move)
					id := r.issueOwnerLevel(t, ask)
					r.reportRun(t, id)
					if since {
						r.push(t, "rx-1", "hdmi1")
					}
					var issued time.Time
					if err := r.conn.QueryRow(r.ctx, `select ts from command where id = $1`, id).Scan(&issued); err != nil {
						t.Fatal(err)
					}
					r.expire(t, id)
					row, _ := r.times(t, "rx-1")
					// The read settles it as it lands; any other is judged once
					// expire has aged it a minute.
					if status != "settled" {
						issued = issued.Add(-time.Minute)
					}

					got, at := observedAt(t, r.gw, r.conn.Config().ConnString(), id)
					wantObserved(t, got, status, at, earlier(row, issued))
				})
			}
		}
	}
}

// Two endpoints of one component read the same outlet and disagree: the time
// shown is a read of the endpoint whose value is shown.
func TestTheTimeComesFromTheEndpointThatSaidTheValue(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	before := longAgo()
	r.exec(t, `update driver set spec = jsonb_set(spec, '{polls}', (select spec->'polls' from driver where name = 'ferrite-pdu-snmp'))
		where name = 'ferrite-pdu-api'`)
	var api string
	if err := connectDSN(t, r.dsn).QueryRow(context.Background(),
		`select id::text from endpoint where component = $1::uuid and id <> $2::uuid`, r.comp, r.endpoint).Scan(&api); err != nil {
		t.Fatal(err)
	}
	r.confirm(t, "2", before)
	r.observe(t, "2", "off", before)
	id, issued := r.issue(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 100*time.Second)
	r.exec(t, `update command set dispatched_at = executed_at where id = $1`, id)
	// The API endpoint, which once said on, reads the outlet after the issue.
	r.exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		values ($1, 'component', $2::uuid, (select id from property_type where name = 'outlet-state'), '2', to_jsonb('on'::text), 'observed', 'http')`,
		before.Add(-time.Minute), r.comp)
	r.exec(t, `insert into table_read (endpoint_id, function_name, read_at) values ($1::uuid, 'outlets', $2)`, api, issued.Add(30*time.Second))
	r.exec(t, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at, last_outpost_read_at) values ($1::uuid, 'outlets', '2', $2, $2)`,
		api, issued.Add(30*time.Second))

	status, at := observedAt(t, r.gw, r.dsn, id)
	wantObserved(t, status, "failed", at, before)
}

// A command type with no settle delay settles on any read after its run, and an
// unchanged table value it settles on was still read again since.
func TestAnUnchangedTableValueWithNoSettleDelayShowsTheTimeOfTheLaterRead(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	before := longAgo()
	r.confirm(t, "2", before)
	r.observe(t, "2", "on", before)
	r.exec(t, `update command_type set settle_after_seconds = null where name = 'set-outlet'`)
	id, _ := r.issue(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 60*time.Second)
	r.exec(t, `update command set dispatched_at = executed_at where id = $1`, id)
	taken := time.Now().Add(-5 * time.Second).Truncate(time.Microsecond)
	r.walk(t, "2", "on", taken)

	status, at := observedAt(t, r.gw, r.dsn, id)
	wantObserved(t, status, "settled", at, taken)
}
