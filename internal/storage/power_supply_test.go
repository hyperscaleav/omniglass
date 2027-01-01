package storage

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// Each reason a component cannot be power cycled (#3753), in the order a
// person is told them.
func TestSupplyRefusal(t *testing.T) {
	t.Parallel()
	outlet := PowerSupply{CommandType: CommandPowerCycle, Feeder: "rack-pdu", Port: "4", State: "on"}
	with := func(change func(*PowerSupply)) []PowerSupply {
		s := outlet
		change(&s)
		return []PowerSupply{s}
	}
	for _, c := range []struct {
		name string
		in   supplyState
		want string
	}{
		{"nothing feeds it", supplyState{}, "no power connection says what feeds this component"},
		{"two supplies", supplyState{supplies: []PowerSupply{outlet, outlet}},
			"this component has more than one power connection, so cycling one would not turn it off"},
		{"ready", supplyState{supplies: []PowerSupply{outlet}, asked: CommandPowerCycle, canSwitch: true}, ""},
		{"wrong command", supplyState{supplies: []PowerSupply{outlet}, asked: CommandPoECycle},
			"outlet 4 on rack-pdu feeds this component, so send power-cycle"},
		{"feeder down", supplyState{supplies: []PowerSupply{outlet}, asked: CommandPowerCycle, feederDown: true},
			"rack-pdu is down, so it cannot switch outlet 4"},
		{"gone", supplyState{supplies: []PowerSupply{outlet}, asked: CommandPowerCycle, gone: true},
			"outlet 4 on rack-pdu is gone: the last read did not find it"},
		{"never reported", supplyState{supplies: with(func(s *PowerSupply) { s.State = "" }), asked: CommandPowerCycle, neverReported: true},
			"rack-pdu has never reported outlet 4"},
		{"off", supplyState{supplies: with(func(s *PowerSupply) { s.State = "off" }), asked: CommandPowerCycle},
			"outlet 4 on rack-pdu is off, so a cycle would only turn it on"},
		{"not on", supplyState{supplies: with(func(s *PowerSupply) { s.State = "" }), asked: CommandPowerCycle},
			"rack-pdu has not reported outlet 4 as on"},
		{"idle port", supplyState{supplies: []PowerSupply{{CommandType: CommandPoECycle, Feeder: "rack-switch", Port: "ge5", State: "on", idle: true}}, asked: CommandPoECycle, canSwitch: true},
			"port ge5 on rack-switch gives no power, so a cycle would do nothing"},
		{"an outlet set-outlet cannot name", supplyState{supplies: with(func(s *PowerSupply) { s.Port = "07" }), asked: CommandPowerCycle, canSwitch: true},
			"rack-pdu has no outlet number set-outlet can name, so it cannot switch outlet 07"},
		{"shared", supplyState{supplies: with(func(s *PowerSupply) { s.shared = true }), asked: CommandPowerCycle, canSwitch: true},
			"outlet 4 on rack-pdu also feeds something else, so a cycle would cut that too"},
		{"no driver", supplyState{supplies: []PowerSupply{outlet}, asked: CommandPowerCycle},
			"rack-pdu cannot switch outlet 4: no driver on it has that command"},
		{"closed feeder", supplyState{supplies: with(func(s *PowerSupply) { s.State, s.FeederHidden = "off", true }), asked: CommandPowerCycle},
			"the outlet on rack-pdu is off, so a cycle would only turn it on"},
	} {
		if got := supplyRefusal(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSupplyParams(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ command, port, want string }{
		{CommandPowerCycle, "4", `{"outlet":4,"state":"reboot"}`},
		{CommandPowerCycle, "A1", `{"outlet":"A1","state":"reboot"}`},
		{CommandPoECycle, "ge3", `{"port":"ge3","state":"cycle"}`},
		// Not written as a whole number is written, so not sent as one.
		{CommandPowerCycle, "07", `{"outlet":"07","state":"reboot"}`},
		{CommandPowerCycle, "+4", `{"outlet":"+4","state":"reboot"}`},
	} {
		got, err := supplyParams(supplyCarriers[c.command], c.port)
		if err != nil || string(got) != c.want {
			t.Errorf("supplyParams(%s, %s) = %s, %v, want %s", c.command, c.port, got, err, c.want)
		}
	}
}

// A power cycle settles on the outlet's reading, whatever the PDU's driver
// says of its reply.
func TestSupplyBindingNeverSettlesByReply(t *testing.T) {
	t.Parallel()
	sp := &driver.Spec{Commands: []driver.CommandBinding{{CommandType: "set-outlet",
		Settle: &driver.Settle{From: driver.SettleFromResponse}}}}
	b := supplyBinding(sp, CommandPowerCycle)
	if b == nil || b.Settle != nil {
		t.Errorf("binding = %+v, want set-outlet with no reply settle", b)
	}
	if sp.Commands[0].Settle == nil {
		t.Error("the driver's own binding was changed")
	}
}
