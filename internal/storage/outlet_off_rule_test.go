package storage_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The shipped outlet rule (#4175): an outlet that reads off with a power cord
// on it raises one alarm on the PDU, about that outlet, and that alarm is the
// cause of the component on the other end of the cord.

type offRig struct {
	*corrFixture
	conn *pgx.Conn
}

// newOffRig is the correlation fixture with server-1 as a PDU: display-1 on
// outlet 3, display-2 on outlet 4, and nothing on outlet 5. Every alarm pages,
// so an Average outlet alarm does too.
func newOffRig(t *testing.T) *offRig {
	t.Helper()
	f := newCorrFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	r := &offRig{corrFixture: f, conn: conn}
	r.plug(t, "display-1", "3")
	r.plug(t, "display-2", "4")
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page-all", On: []string{"raised"}, When: "true", Targets: []string{"ops-chat"}}, f.all); err != nil {
		t.Fatal(err)
	}
	return r
}

const pdu = "server-1"

func (r *offRig) plug(t *testing.T, comp, outlet string) {
	t.Helper()
	if _, err := storagetest.Connect(r.ctx, r.gw, "", comp, storagetest.Link{Upstream: pdu, Kind: connection.KindPowerCord, Port: outlet}, r.all); err != nil {
		t.Fatal(err)
	}
}

func (r *offRig) outlet(t *testing.T, n, state string) {
	t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: pdu,
		Key: "outlet-state", Instance: n, Value: state, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}

// elapse runs the sweep as if every pending streak had lasted its sustain.
func (r *offRig) elapse(t *testing.T) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, `update component_event_rule_state set since = since - interval '20 seconds'`); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// off reads an outlet off for the whole sustain.
func (r *offRig) off(t *testing.T, n string) {
	t.Helper()
	r.outlet(t, n, "off")
	r.elapse(t)
}

// outletAlarms is the open alarms the outlet rule raised on the PDU.
func (r *offRig) outletAlarms(t *testing.T) []storage.Alarm {
	t.Helper()
	as, err := r.gw.ListAlarms(r.ctx, pdu, storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var out []storage.Alarm
	for _, a := range as {
		if a.RaisedByRule != nil && *a.RaisedByRule == "outlet-off" {
			out = append(out, a)
		}
	}
	return out
}

func (r *offRig) oneOutletAlarm(t *testing.T, outlet string) storage.Alarm {
	t.Helper()
	as := r.outletAlarms(t)
	if len(as) != 1 || as[0].Instance() != outlet {
		t.Fatalf("outlet alarms = %+v, want one about outlet %s", as, outlet)
	}
	return as[0]
}

// live is how many notifications of the alarms were not suppressed.
func (r *offRig) live(t *testing.T, ids ...string) int {
	t.Helper()
	n := 0
	for _, id := range ids {
		for _, row := range r.rows(t, id) {
			if row.Status != storage.NotificationSuppressed {
				n++
			}
		}
	}
	return n
}

func (r *offRig) up(t *testing.T, comp string) {
	t.Helper()
	readsReachable(t, r.ctx, r.gw, comp, "up")
}

func TestAnOutletSwitchedOffIsTheCauseOfWhatItFeeds(t *testing.T) {
	t.Parallel()
	r := newOffRig(t)
	r.off(t, "3")
	outlet := r.oneOutletAlarm(t, "3")
	if outlet.Severity != "average" {
		t.Errorf("severity = %q, want average", outlet.Severity)
	}
	display := r.down(t, "display-1")
	if a := r.alarm(t, "display-1", display.ID); a.RootAlarmID != outlet.ID {
		t.Fatalf("display-1 = root %q, want the outlet alarm %s", a.RootAlarmID, outlet.ID)
	}
	if n := r.live(t, display.ID); n != 0 {
		t.Errorf("display-1 wrote %d live notifications, want none: the outlet's alarm tells people", n)
	}
	// Only the component on that outlet: display-2 fails by itself.
	other := r.down(t, "display-2")
	if a := r.alarm(t, "display-2", other.ID); a.RootAlarmID != "" {
		t.Errorf("display-2, on outlet 4, = root %q, want none", a.RootAlarmID)
	}
	r.outlet(t, "3", "on")
	r.up(t, "display-1")
	if got := r.outletAlarms(t); len(got) != 0 {
		t.Errorf("outlet 3 on again left %+v open", got)
	}
	if a := r.alarm(t, "display-1", display.ID); a.ClearedAt == nil {
		t.Errorf("display-1 answering again left its alarm open")
	}
}

// The PDU is walked less often than the display is probed, so the display's
// alarm can open first.
func TestAnOutletAlarmNoticedAfterTheDisplayStillTakesIt(t *testing.T) {
	t.Parallel()
	r := newOffRig(t)
	display := r.down(t, "display-1")
	r.off(t, "3")
	outlet := r.oneOutletAlarm(t, "3")
	if a := r.alarm(t, "display-1", display.ID); a.RootAlarmID != outlet.ID {
		t.Errorf("display-1 = root %q, want the outlet alarm %s", a.RootAlarmID, outlet.ID)
	}
}

// The display is plugged into a switch port too, which goes dark with it: the
// outlet is still the cause, and the port hangs under it.
func TestTheOutletBeatsTheSwitchPortThatWentDarkWithIt(t *testing.T) {
	t.Parallel()
	for name, outletLast := range map[string]bool{"the outlet noticed first": false, "the outlet noticed last": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newOffRig(t)
			if err := storagetest.Disconnect(r.ctx, r.gw, "", "display-1", connection.KindNetworkLink, "switch-1", r.all); err != nil {
				t.Fatal(err)
			}
			if _, err := storagetest.Connect(r.ctx, r.gw, "", "display-1", storagetest.Link{Upstream: "switch-1", Kind: connection.KindNetworkLink, Port: "ge1"}, r.all); err != nil {
				t.Fatal(err)
			}
			if !outletLast {
				r.off(t, "3")
			}
			if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switch-1",
				Key: storage.PortLinkKey, Instance: "ge1", Value: "down", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
			r.elapse(t)
			display := r.down(t, "display-1")
			if outletLast {
				r.off(t, "3")
			}
			if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
				t.Fatal(err)
			}
			outlet := r.oneOutletAlarm(t, "3")
			port := r.raisedBy(t, "switch-1", storage.PortLinkRule)
			if a := r.alarm(t, "display-1", display.ID); a.RootAlarmID != outlet.ID {
				t.Errorf("display-1 = root %q, want the outlet alarm %s (port alarm %s)", a.RootAlarmID, outlet.ID, port.ID)
			}
			if a := r.alarm(t, "switch-1", port.ID); a.RootAlarmID != outlet.ID {
				t.Errorf("the port = root %q, want the outlet alarm %s", a.RootAlarmID, outlet.ID)
			}
		})
	}
}

func TestAnEmptyOutletSwitchedOffRaisesNothing(t *testing.T) {
	t.Parallel()
	r := newOffRig(t)
	r.off(t, "5")
	if got := r.outletAlarms(t); len(got) != 0 {
		t.Errorf("outlet 5, with nothing on it, raised %+v", got)
	}
}

// A cable made on an outlet that is already off, and one taken away while its
// alarm is open, run the rule again: no further reading comes while it holds.
func TestAPowerCordMadeOrTakenAwayChecksTheOutletAgain(t *testing.T) {
	t.Parallel()
	r := newOffRig(t)
	r.off(t, "5")
	r.plug(t, "decoder-1", "5")
	r.elapse(t)
	r.oneOutletAlarm(t, "5")
	if err := storagetest.Disconnect(r.ctx, r.gw, "", "decoder-1", connection.KindPowerCord, pdu, r.all); err != nil {
		t.Fatal(err)
	}
	if got := r.outletAlarms(t); len(got) != 0 {
		t.Errorf("with nothing on outlet 5 any more, %+v stay open", got)
	}
}

// A display with two supplies whose spare outlet was switched off, and which
// fails 90 days later, failed by itself.
func TestASpareOutletLeftOffExplainsNothingLater(t *testing.T) {
	t.Parallel()
	r := newOffRig(t)
	// Two supplies, each into an input of its own.
	if err := storagetest.Disconnect(r.ctx, r.gw, "", "display-1", connection.KindPowerCord, pdu, r.all); err != nil {
		t.Fatal(err)
	}
	for outlet, input := range map[string]string{"3": "psu1", "5": "psu2"} {
		if _, _, err := r.gw.ExportWriteConnection(r.ctx, "", storage.ExportConnection{Kind: connection.KindPowerCord,
			From: r.comps[pdu], FromPort: outlet, To: r.comps["display-1"], ToPort: input, By: "hand"}); err != nil {
			t.Fatal(err)
		}
	}
	r.off(t, "5")
	spare := r.oneOutletAlarm(t, "5")
	if _, err := r.conn.Exec(r.ctx, `update alarm set raised_at = raised_at - interval '90 days', event_at = event_at - interval '90 days' where id = $1`, spare.ID); err != nil {
		t.Fatal(err)
	}
	display := r.down(t, "display-1")
	if a := r.alarm(t, "display-1", display.ID); a.RootAlarmID != "" {
		t.Errorf("display-1 = root %q, want none: the outlet went off 90 days ago", a.RootAlarmID)
	}
	if n := r.live(t, display.ID); n == 0 || n != len(r.rows(t, display.ID)) {
		t.Errorf("display-1 wrote %d live notifications of %d, want them all: people are told", n, len(r.rows(t, display.ID)))
	}
}

// A component that reports a battery keeps running on a dead outlet until the
// battery is flat, so it is grouped only once it was read at 10% or less, and
// then for a day.
func TestAnOutletExplainsABatteryComponentOnlyOnceItsBatteryRanOut(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		charge  float64
		after   time.Duration
		grouped bool
	}{
		"flat, three hours later":   {0.04, 3 * time.Hour, true},
		"at the line, a minute on":  {0.10, time.Minute, true},
		"flat, 25 hours later":      {0.04, 25 * time.Hour, false},
		"charged, a minute on":      {0.80, time.Minute, false},
		"above the line, a minute":  {0.11, time.Minute, false},
		"flat, within ten minutes":  {0.04, 5 * time.Minute, true},
		"charged, within ten again": {0.50, 5 * time.Minute, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newOffRig(t)
			r.off(t, "3")
			outlet := r.oneOutletAlarm(t, "3")
			if _, err := r.conn.Exec(r.ctx, `update alarm set raised_at = raised_at - make_interval(secs => $2), event_at = event_at - make_interval(secs => $2) where id = $1`,
				outlet.ID, c.after.Seconds()); err != nil {
				t.Fatal(err)
			}
			if err := insertMetrics(r.ctx, r.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "display-1",
				Key: "battery-charge", Value: c.charge, TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
			display := r.down(t, "display-1")
			want := ""
			if c.grouped {
				want = outlet.ID
			}
			if a := r.alarm(t, "display-1", display.ID); a.RootAlarmID != want {
				t.Errorf("display-1 = root %q, want %q", a.RootAlarmID, want)
			}
		})
	}
}

// A component with no battery gets ten minutes.
func TestAnOutletExplainsAComponentOnMainsForTenMinutes(t *testing.T) {
	t.Parallel()
	r := newOffRig(t)
	r.off(t, "3")
	outlet := r.oneOutletAlarm(t, "3")
	if _, err := r.conn.Exec(r.ctx, `update alarm set raised_at = raised_at - interval '11 minutes', event_at = event_at - interval '11 minutes' where id = $1`, outlet.ID); err != nil {
		t.Fatal(err)
	}
	display := r.down(t, "display-1")
	if a := r.alarm(t, "display-1", display.ID); a.RootAlarmID != "" {
		t.Errorf("display-1 = root %q, want none after 11 minutes", a.RootAlarmID)
	}
}

// A power cycle sent from Omniglass raises nothing while it is held, however it
// was sent; a plain switch off raises at once, and so does an outlet still off
// once the hold is past.
func TestAPowerCycleHoldsTheOutletAlarm(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, r *offRig, commandType, state string) {
		t.Helper()
		switch commandType {
		case "set-outlet":
			if _, err := r.conn.Exec(r.ctx, `insert into command (owner_kind, component_id, command_type_id, instance, params, status, dispatched_at)
				values ('component', $1::uuid, (select id from command_type where name = 'set-outlet'), '3',
					jsonb_build_object('outlet', 3, 'state', $2::text), 'issued', now())`, r.comps[pdu], state); err != nil {
				t.Fatal(err)
			}
		case "power-cycle":
			if _, err := r.conn.Exec(r.ctx, `insert into command (owner_kind, component_id, command_type_id, instance, params, status, dispatched_at,
					relationship_type, relationship_id, target_kind, target_id, target_instance, via_component_id)
				values ('component', $1::uuid, (select id from command_type where name = 'power-cycle'), '3', '{"outlet": 3}', 'issued', now(),
					'connection', gen_random_uuid(), 'component', $1::uuid, '3', $2::uuid)`, r.comps["display-1"], r.comps[pdu]); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, c := range map[string]struct {
		sends [][2]string // command type, state
		held  bool
	}{
		"set-outlet reboot":       {[][2]string{{"set-outlet", "reboot"}}, true},
		"power-cycle":             {[][2]string{{"power-cycle", ""}}, true},
		"set-outlet off":          {[][2]string{{"set-outlet", "off"}}, false},
		"a reboot, then off":      {[][2]string{{"set-outlet", "reboot"}, {"set-outlet", "off"}}, false},
		"a power cycle, then off": {[][2]string{{"power-cycle", ""}, {"set-outlet", "off"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newOffRig(t)
			for _, s := range c.sends {
				send(t, r, s[0], s[1])
			}
			r.off(t, "3")
			if got := len(r.outletAlarms(t)); (got == 0) != c.held {
				t.Fatalf("held = %v: %d outlet alarms", c.held, got)
			}
			if !c.held {
				return
			}
			// Past the type's 300 s hold with the outlet still off, it fires.
			if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(6*time.Minute)); err != nil {
				t.Fatal(err)
			}
			r.oneOutletAlarm(t, "3")
		})
	}
}

// A fleet whose one battery reporter has two packs still starts: the shipped
// rules are not held to naming a pack, and they link nothing to a component
// that has several.
func TestTheShippedOutletRulesSeedBesideATwoPackBattery(t *testing.T) {
	t.Parallel()
	r := newOffRig(t)
	for _, pack := range []string{"1", "2"} {
		if err := insertMetrics(r.ctx, r.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "display-1",
			Key: "battery-charge", Instance: pack, Value: 0.05, TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := seed.Run(r.ctx, r.gw); err != nil {
		t.Fatalf("the next start: %v", err)
	}
	r.off(t, "3")
	r.oneOutletAlarm(t, "3")
	display := r.down(t, "display-1")
	if a := r.alarm(t, "display-1", display.ID); a.RootAlarmID != "" {
		t.Errorf("display-1 = root %q, want none: no rule says which pack ran flat", a.RootAlarmID)
	}
}
