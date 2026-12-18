package storage_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A power cycle cuts the outlet or port, so it cuts everything on it (#3634).
// With a second component on the same outlet or port it is refused, and the
// refusal names the others the caller may read and says the way forward.

func canRead(ids ...string) storage.CommandRouteScopes {
	return storage.CommandRouteScopes{ComponentRead: scope.Set{IDs: ids}, CommandIssue: scope.Set{All: true}}
}

func TestACycleIsRefusedWhenAnotherComponentSharesTheOutletOrPort(t *testing.T) {
	t.Parallel()
	for _, k := range []powerKind{pduPower, poePower} {
		r := newPowerRig(t, k, "codec-9", "other-9", "ctl-unrelated")
		up := "pdu-1"
		if k.asked == "poe-cycle" {
			up = "switch-1"
		}
		r.listed(t, k.instance, r.now(t))
		r.power(t, up, k.instance, "codec-9", "")
		r.power(t, up, k.instance, "other-9", "")
		// A different outlet or port feeds nothing in the way.
		r.power(t, up, "99", "ctl-unrelated", "")

		both := r.refused(t, canRead(r.up, r.down, r.rooms["codec-9"], r.rooms["other-9"]))
		if both.Forbidden || !strings.Contains(both.Reason, "codec-9") || !strings.Contains(both.Reason, "other-9") ||
			strings.Contains(both.Reason, "something else you cannot see") {
			t.Errorf("%s with two readable sharers = %+v, want both named and nothing hidden", k.asked, both)
		}
		part := r.refused(t, canRead(r.up, r.down, r.rooms["codec-9"]))
		if !strings.Contains(part.Reason, "codec-9") || strings.Contains(part.Reason, "other-9") || !strings.Contains(part.Reason, "something else you cannot see") {
			t.Errorf("%s with one readable sharer = %+v, want codec-9 named and the rest hidden", k.asked, part)
		}
		none := r.refused(t, canRead(r.up, r.down))
		if strings.Contains(none.Reason, "codec-9") || strings.Contains(none.Reason, "other-9") || !strings.Contains(none.Reason, "something else you cannot see") {
			t.Errorf("%s with no readable sharer = %+v, want only that something else is there", k.asked, none)
		}
		for _, f := range []*storage.CommandRouteRefusal{both, part, none} {
			if !strings.Contains(f.Reason, "page") || !strings.Contains(f.Reason, "out of date") {
				t.Errorf("%s: the refusal %q does not say the way forward (switch it from the feeding component's page, or end an old relationship)", k.asked, f.Reason)
			}
		}
		if n := r.count(t, `select count(*) from command where target_id = $1`, r.down); n != 0 {
			t.Errorf("%s: %d commands were issued, want none", k.asked, n)
		}

		// Ending the shared relationships is the way forward for the component.
		r.exec(t, `update power_relationship set ended_at = now() where upstream_component_id = $1 and upstream_instance = $2 and downstream_component_id <> $3`, r.up, k.instance, r.down)
		if _, err := r.try(allRoute()); err != nil {
			t.Errorf("%s after the others left the %s = %v, want it sent", k.asked, k.instance, err)
		}
	}
}

// What was alone on the outlet when the cycle was issued may not be when it is
// claimed for delivery: a relationship added in between stops it there, with
// a reason on the command, and no hold.
func TestACycleIsNotSentOnceSomethingElseSharesTheOutlet(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower, "codec-9")
	r.listed(t, "3", r.now(t))
	cmd := r.cycle(t)
	r.power(t, "pdu-1", "3", "codec-9", "")
	if d := r.pull(t, "outpost-a"); len(d) != 0 {
		t.Fatalf("the PDU's outpost pulled %+v, want nothing: codec-9 shares the outlet", d)
	}
	var status, reason string
	if err := r.conn.QueryRow(r.ctx, `select status, coalesce(reason, '') from command where id = $1`, cmd.ID).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !strings.Contains(reason, "shares") {
		t.Errorf("the command is %q with reason %q, want failed and a reason that says it shares its power", status, reason)
	}
	if n := r.count(t, `select count(*) from command_hold where command_id = $1`, cmd.ID); n != 0 {
		t.Errorf("%d holds were written for a cycle that was never sent", n)
	}
	if n := r.count(t, `select count(*) from event where component_id = $1 and source = 'command'`, r.down); n != 2 {
		t.Errorf("the display's timeline holds %d command events, want issued and failed", n)
	}
}

// A cycle with the outlet to itself is still sent, whatever else the PDU feeds.
func TestACycleOfWhatHasTheOutletAloneIsStillSent(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower, "codec-9")
	r.listed(t, "3", r.now(t))
	r.power(t, "pdu-1", "4", "codec-9", "")
	cmd := r.cycle(t)
	if d := r.pull(t, "outpost-a"); len(d) != 1 || d[0].ID != cmd.ID {
		t.Fatalf("the PDU's outpost pulled %+v, want the cycle", d)
	}
}

// What feeds a component may not be able to do the cycle that was asked: a
// camera on a PoE port cannot be cycled as if on a PDU, and the other way.
// It is refused at once, in one sentence that names no upstream.
func TestACycleWhatFeedsItCannotDoIsRefused(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		build func(t *testing.T) *powerRig
		ask   string
	}{
		{"power-cycle on a camera fed by a PoE port", func(t *testing.T) *powerRig {
			r := newPowerRig(t, poePower, "pdu-1")
			r.attach(t, "pdu-1", "outpost-a", "pdu-1-api", pduPower.api)
			r.listed(t, "ge2", r.now(t))
			return r
		}, "power-cycle"},
		{"poe-cycle on a display fed by a PDU", func(t *testing.T) *powerRig {
			r := newPowerRig(t, pduPower, "switch-1")
			r.attach(t, "switch-1", "outpost-a", "switch-1-api", poePower.api)
			r.listed(t, "3", r.now(t))
			return r
		}, "poe-cycle"},
		{"poe-cycle on a display fed by two PDUs", func(t *testing.T) *powerRig {
			r := newPowerRig(t, pduPower, "switch-1", "pdu-2")
			r.attach(t, "switch-1", "outpost-a", "switch-1-api", poePower.api)
			r.attach(t, "pdu-2", "outpost-a", "pdu-2-api", pduPower.api)
			r.power(t, "pdu-2", "1", "display-1", "")
			return r
		}, "poe-cycle"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { cannotDo(t, c.build, c.ask) })
	}
}

func cannotDo(t *testing.T, build func(t *testing.T) *powerRig, ask string) {
	c := struct{ name, ask string }{t.Name(), ask}
	{
		r := build(t)
		r.powerKind.asked = c.ask
		f := r.refused(t, allRoute())
		if f.Forbidden || !strings.Contains(f.Reason, "cannot") || !strings.Contains(f.Reason, c.ask) {
			t.Errorf("%s = %+v, want a conflict that says what feeds it cannot do %s", c.name, f, c.ask)
		}
		for _, name := range []string{"pdu-1", "pdu-2", "switch-1", "ge2", "outlet"} {
			if strings.Contains(f.Reason, name) {
				t.Errorf("%s: the refusal %q names %q, which the caller may not be able to read", c.name, f.Reason, name)
			}
		}
		if strings.Contains(f.Reason, "add its power relationship") {
			t.Errorf("%s: the refusal %q says nothing feeds it, but something does", c.name, f.Reason)
		}
		if n := r.count(t, `select count(*) from command where target_id = $1 or component_id = $1`, r.down); n != 0 {
			t.Errorf("%s: %d commands were issued, want none", c.name, n)
		}
	}
}
