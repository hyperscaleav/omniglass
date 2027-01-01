package connection

import (
	"strings"
	"testing"
)

// The console's correlation rule form has no words of its own for a connection
// (#3759): every protocol says what is at each end of it, and a protocol a port
// reports on says how the port an end is plugged into reads.
func TestEveryProtocolHasItsFormWords(t *testing.T) {
	for _, p := range Protocols() {
		if p.Source == "" || p.Reaches == "" {
			t.Errorf("protocol %q: source %q, reaches %q", p.Name, p.Source, p.Reaches)
		}
		if (p.FactKey != "") != (p.PluggedInto != "") {
			t.Errorf("protocol %q: fact_key %q, plugged_into %q: one needs the other", p.Name, p.FactKey, p.PluggedInto)
		}
	}
	ts := string(WordsTS())
	for _, want := range []string{"PROTOCOL_ENDS", `ac_power: { source: "a power source", reaches: "a device it powers"`, `factKey: "link-state", pluggedInto: "the switch port it is plugged into"`} {
		if !strings.Contains(ts, want) {
			t.Errorf("the console's words lack %q", want)
		}
	}
}
