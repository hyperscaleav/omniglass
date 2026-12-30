package storage_test

import (
	"context"
	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/connection"
	"slices"
	"testing"
)

// TestSetOutletHoldsWhatTheOutletFeedsOnlyWhenItCutsIt pins set-outlet on the
// shipped catalog (#2891): issued on a PDU attached through the shipped
// ferrite-pdu-api driver, state off is delivered disruptive, holding every
// endpoint of the codec fed from outlet 2 and not the PDU's own, and state on
// is delivered holding nothing. Both render the PDU's switch request with the
// outlet as a number and the state the param names, and each intends its state
// at the outlet's instance.
func TestSetOutletHoldsWhatTheOutletFeedsOnlyWhenItCutsIt(t *testing.T) {
	t.Parallel()
	f := newDepFixture(t)
	ctx := context.Background()
	for _, c := range []string{"pdu-so", "codec-so", "display-so"} {
		f.component(t, c)
	}
	attachFerritePDUAPI(t, f, "pdu-so")
	f.endpoint(t, "pdu-so", "icmp", false)
	codecAPI := f.endpoint(t, "codec-so", "http", false)
	codecBMC := f.endpoint(t, "codec-so", "icmp", true)
	f.endpoint(t, "display-so", "icmp", false)
	f.depend(t, "codec-so", "pdu-so", connection.KindPowerCord, "2")
	f.depend(t, "display-so", "pdu-so", connection.KindPowerCord, "3")

	for _, tc := range []struct {
		state string
		holds []string
	}{{"off", sorted(codecAPI, codecBMC)}, {"on", nil}} {
		cmd, err := f.gw.IssueCommand(ctx, f.actor, "component", "pdu-so", "set-outlet", "", nil, json.RawMessage(`{"outlet": 2, "state": "`+tc.state+`"}`))
		if err != nil {
			t.Fatalf("issue set-outlet %s: %v", tc.state, err)
		}
		if cmd.Instance != "2" {
			t.Errorf("set-outlet %s issued at instance %q, want 2", tc.state, cmd.Instance)
		}
		d := f.deliveryOf(t, cmd.ID)
		if tc.holds == nil && (d.Disruptive || d.HoldReason != "" || len(d.HoldEndpoints) != 0) {
			t.Errorf("set-outlet on delivery = %+v, want holding nothing", d)
		}
		if tc.holds != nil && (!d.Disruptive || d.QuietSeconds <= 0 || !slices.Equal(d.HoldEndpoints, tc.holds)) {
			t.Errorf("set-outlet off delivery = %+v, want disruptive holding the codec on outlet 2 %v", d, tc.holds)
		}
		var body map[string]any
		if d.Request == nil || d.Request.Path != "/api/outlets/state" || json.Unmarshal(d.Request.Body, &body) != nil ||
			body["outlet"] != float64(2) || body["state"] != tc.state {
			t.Errorf("set-outlet %s request = %+v, want POST /api/outlets/state {outlet: 2, state: %s}", tc.state, d.Request, tc.state)
		}
	}
}
