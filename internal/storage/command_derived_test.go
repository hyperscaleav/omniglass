package storage_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A component is offered the power cycle its power relationship allows, worded
// for the person who picks it (#3753, Epic #3634).
func TestAComponentIsOfferedTheCycleThroughWhatFeedsIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind                       powerKind
		label, noun, label2, instN string
	}{
		{pduPower, "Power cycle through pdu-1, outlet 3", "outlet", "Power Cycle", "3"},
		{poePower, "PoE cycle through switch-1, port ge2", "port", "PoE Cycle", "ge2"},
	} {
		t.Run(tc.kind.asked, func(t *testing.T) {
			t.Parallel()
			r := newPowerRig(t, tc.kind)
			r.listed(t, tc.kind.instance, r.now(t))
			got, err := r.gw.ListDerivedCommands(r.ctx, r.down, allRoute())
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 {
				t.Fatalf("derived commands = %+v, want one", got)
			}
			d := got[0]
			if d.CommandType != tc.kind.asked || d.Label != tc.label || d.Noun != tc.noun || d.Instance != tc.instN ||
				d.ViaID != r.up || !d.Allowed || d.Reason != "" || d.RelationshipID != r.rel {
				t.Errorf("derived command = %+v", d)
			}
		})
	}
}

func TestACycleIsNotOfferedWhereNothingFeedsTheComponent(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	r.exec(t, `update power_relationship set ended_at = now() where id = $1`, r.rel)
	got, err := r.gw.ListDerivedCommands(r.ctx, r.down, allRoute())
	if err != nil || len(got) != 0 {
		t.Errorf("an ended relationship offers %+v, %v; want nothing", got, err)
	}
}

// Without command:issue on the PDU the cycle is listed with the reason; a
// caller who cannot read the PDU is told nothing of it.
func TestACycleThroughAPDUTheCallerMayNotCommandIsExplained(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	r.listed(t, "3", r.now(t))
	all := scope.Set{All: true}
	got, err := r.gw.ListDerivedCommands(r.ctx, r.down, storage.CommandRouteScopes{ComponentRead: all})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Allowed || got[0].Reason != "You may not send commands to pdu-1." {
		t.Errorf("without command:issue on the PDU = %+v", got)
	}
	got, err = r.gw.ListDerivedCommands(r.ctx, r.down, storage.CommandRouteScopes{})
	if err != nil || len(got) != 0 {
		t.Errorf("a caller who cannot read the PDU is offered %+v, %v; want nothing", got, err)
	}
}

// The choice names what feeds the component by its label, as the console does
// everywhere, and by its name where it has none.
func TestACycleNamesWhatFeedsItByItsLabel(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	r.listed(t, "3", r.now(t))
	r.exec(t, `update component set label = 'Power Conditioner' where id = $1::uuid`, r.up)
	got, err := r.gw.ListDerivedCommands(r.ctx, r.down, allRoute())
	if err != nil || len(got) != 1 {
		t.Fatalf("ListDerivedCommands = %+v, %v", got, err)
	}
	if got[0].Label != "Power cycle through Power Conditioner, outlet 3" || got[0].ViaName != "pdu-1" {
		t.Errorf("derived command = %+v, want the label in the sentence and the name kept", got[0])
	}
}

// What the issue would refuse is what the list says before it is asked. Both
// read it from the same function, so each known refusal reads the same in
// both, and the list marks the cycle as one that cannot go.
func TestTheListSaysNoWhatTheIssueWouldRefuse(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(t *testing.T, r *powerRig)
		says  string
	}{
		"an outlet never reported": {func(t *testing.T, r *powerRig) {}, "never reported"},
		"an outlet that feeds another component": {func(t *testing.T, r *powerRig) {
			r.listed(t, "3", r.now(t))
			r.power(t, "pdu-1", "3", "codec-9", "")
		}, "also powers"},
		"more than one power supply": {func(t *testing.T, r *powerRig) {
			r.listed(t, "3", r.now(t))
			r.power(t, "pdu-2", "1", "display-1", "")
		}, "more than one power supply"},
		"a PDU with an outage alarm": {func(t *testing.T, r *powerRig) {
			r.listed(t, "3", r.now(t))
			r.exec(t, `insert into alarm (component_id, severity, message, dedup_key) values ($1, (select name from severity_level where health_effect = 'outage' order by rank limit 1), 'off', 'test')`, r.up)
		}, "open outage alarm"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newPowerRig(t, pduPower, "pdu-2", "codec-9")
			tc.setup(t, r)
			got, err := r.gw.ListDerivedCommands(r.ctx, r.down, allRoute())
			if err != nil || len(got) == 0 {
				t.Fatalf("ListDerivedCommands = %+v, %v", got, err)
			}
			refusal := r.refused(t, allRoute())
			for _, d := range got {
				if d.Allowed || d.Reason != refusal.Reason || !strings.Contains(d.Reason, tc.says) {
					t.Errorf("listed %+v, want not allowed with the issue's reason %q saying %q", d, refusal.Reason, tc.says)
				}
				if d.Reason[0] < 'A' || d.Reason[0] > 'Z' || strings.Contains(d.Reason, ";") {
					t.Errorf("reason %q is not plain short sentences with a capital", d.Reason)
				}
			}
		})
	}
}

func TestACycleThatCanGoIsListedAsAllowed(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	r.listed(t, "3", r.now(t))
	got, err := r.gw.ListDerivedCommands(r.ctx, r.down, allRoute())
	if err != nil || len(got) != 1 || !got[0].Allowed || got[0].Reason != "" {
		t.Errorf("a reported outlet that feeds only this component = %+v, %v; want allowed", got, err)
	}
}

// The shared-feed sentence uses labels, where there are some, in short sentences.
func TestTheSharedOutletReasonUsesLabels(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower, "codec-9", "bar-9")
	r.listed(t, "3", r.now(t))
	r.power(t, "pdu-1", "3", "codec-9", "")
	r.power(t, "pdu-1", "3", "bar-9", "")
	r.exec(t, `update component set label = 'Power Conditioner' where id = $1::uuid`, r.up)
	r.exec(t, `update component set label = 'Codec' where id = $1::uuid`, r.rooms["codec-9"])
	r.exec(t, `update component set label = 'Video Bar' where id = $1::uuid`, r.rooms["bar-9"])
	const want = "Outlet 3 of Power Conditioner also powers Codec and Video Bar. Cycling it would turn them off too. To turn them all off, switch the outlet from Power Conditioner's page. If a power relationship is out of date, end it."
	got, err := r.gw.ListDerivedCommands(r.ctx, r.down, allRoute())
	if err != nil || len(got) != 1 || got[0].Allowed || got[0].Reason != want {
		t.Errorf("listed %+v, %v; want not allowed saying %q", got, err, want)
	}
	if f := r.refused(t, allRoute()); f.Reason != want {
		t.Errorf("the issue refused with %q, want %q", f.Reason, want)
	}
	// A caller who may not read the others is told there are others.
	hidden, err := r.gw.ListDerivedCommands(r.ctx, r.down, storage.CommandRouteScopes{ComponentRead: scope.Set{IDs: []string{r.up, r.down}}, CommandIssue: scope.Set{All: true}})
	if err != nil || len(hidden) != 1 || !strings.Contains(hidden[0].Reason, "also powers something else you cannot see.") {
		t.Errorf("without reading the others = %+v, %v", hidden, err)
	}
}
