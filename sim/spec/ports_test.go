package spec

import (
	"slices"
	"strings"
	"testing"
)

// A component with no declaration of its own is powered while every feed
// into it delivers, so one fed both ways goes dark when either is cut, and
// answers while powered with its cables in (#3831). The engine reads a feed
// that is not there as delivering.
func TestTheDefaultsPowerWhatEveryFeedDelivers(t *testing.T) {
	for _, c := range []struct {
		in   PowerInput
		want bool
	}{
		{PowerInput{Outlet: true, PoE: true}, true},
		{PowerInput{Fed: true, Outlet: true, PoE: true}, true},
		{PowerInput{Fed: true, Outlet: false, PoE: true}, false},
		{PowerInput{Fed: true, Outlet: true, PoE: false}, false},
	} {
		got, err := EvalPowered(Ports{}.PoweredExpr(), c.in)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("powered(%+v) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, c := range []struct {
		in   AnswerInput
		want bool
	}{
		{AnswerInput{Powered: true, Cable: true}, true},
		{AnswerInput{Powered: true}, false},
		{AnswerInput{Cable: true}, false},
	} {
		got, err := EvalAnswers(Ports{}.AnswersExpr(), c.in)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("answers(%+v) = %v, want %v", c.in, got, c.want)
		}
	}
}

// What an expression reads of other values is what the engine orders it by:
// its own component's power, its far end's, its feeds (#3831).
func TestReadsNameWhatAValueDependsOn(t *testing.T) {
	for _, c := range []struct {
		source string
		port   bool
		want   []string
	}{
		{`powered && input.cable == "in" && peer.answers`, true, []string{ReadsPeerAnswers, ReadsPowered}},
		{`input.poe == "on"`, true, []string{}},
		{`peer.powered || peer["answers"]`, true, []string{ReadsPeerAnswers, ReadsPeerPowered}},
		{DefaultPowered, false, []string{ReadsFeeds}},
		{`cable`, false, []string{}},
	} {
		read := PoweredReads
		if c.port {
			read = PortReads
		}
		got, err := read(c.source)
		if err != nil {
			t.Fatalf("%s: %v", c.source, err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s reads %v, want %v", c.source, got, c.want)
		}
	}
}

// A declaration the engine could not work out is refused when the family is
// built, naming what is wrong (#3831).
func TestPortsRefuseWhatTheEngineCannotWorkOut(t *testing.T) {
	state := map[string]any{"p": map[string]any{"cable": "in", "link": "up", "peer": ""}}
	ok := Port{Name: "ge1", Type: "rj45", Protocols: []string{"network"}, Peer: "p.peer",
		Inputs: map[string]string{"cable": "p.cable"},
		Values: []PortValue{{Name: "link", Expr: `powered && input.cable == "in"`, Holds: []FaultPin{{Path: "p.link", Value: "down"}}}}}
	if err := validatePorts("f", state, Ports{List: []Port{ok}}); err != nil {
		t.Fatalf("a sound declaration is refused: %v", err)
	}
	with := func(f func(p *Port)) Ports {
		p := ok
		p.Values = slices.Clone(ok.Values)
		f(&p)
		return Ports{List: []Port{p}}
	}
	for _, c := range []struct {
		name  string
		ports Ports
		says  string
	}{
		{"power reads itself", Ports{Powered: "powered"}, "power"},
		{"no name", with(func(p *Port) { p.Name = "" }), "no name"},
		{"twice", Ports{List: []Port{ok, ok}}, "twice"},
		{"unknown type", with(func(p *Port) { p.Type = "coax" }), "not a port type"},
		{"protocol its type lacks", with(func(p *Port) { p.Protocols = []string{"ac_power"} }), "carries no ac_power"},
		{"value its protocols lack", with(func(p *Port) { p.Values[0].Name = "power" }), "carries none of"},
		{"unknown value", with(func(p *Port) { p.Values[0].Name = "speed" }), "link or power"},
		{"bad expression", with(func(p *Port) { p.Values[0].Expr = "nobody" }), "link"},
		{"input not in state", with(func(p *Port) { p.Inputs = map[string]string{"cable": "p.gone"} }), "does not hold"},
		{"peer not in state", with(func(p *Port) { p.Peer = "p.gone" }), "peer"},
		{"hold not in state", with(func(p *Port) { p.Values[0].Holds = []FaultPin{{Path: "p.gone", Value: "x"}} }), "does not hold"},
		{"hold on an input", with(func(p *Port) { p.Values[0].Holds = []FaultPin{{Path: "p.cable", Value: "x"}} }), "its own inputs"},
	} {
		err := validatePorts("f", state, c.ports)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: err = %v, want one saying %q", c.name, err, c.says)
		}
	}
}
