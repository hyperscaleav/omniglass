package storage_test

import (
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
			r.exec(t, `update component set label = ''`)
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
	r.exec(t, `update component set label = ''`)
	all := scope.Set{All: true}
	got, err := r.gw.ListDerivedCommands(r.ctx, r.down, storage.CommandRouteScopes{ComponentRead: all})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Allowed || got[0].Reason != "you may not send commands to pdu-1" {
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
	r.exec(t, `update component set label = 'Power Conditioner' where id = $1::uuid`, r.up)
	got, err := r.gw.ListDerivedCommands(r.ctx, r.down, allRoute())
	if err != nil || len(got) != 1 {
		t.Fatalf("ListDerivedCommands = %+v, %v", got, err)
	}
	if got[0].Label != "Power cycle through Power Conditioner, outlet 3" || got[0].ViaName != "pdu-1" {
		t.Errorf("derived command = %+v, want the label in the sentence and the name kept", got[0])
	}
}
