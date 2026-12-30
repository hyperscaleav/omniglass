package connection

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestTheShippedCatalogHasTheFirstPortTypesAndProtocols(t *testing.T) {
	var types []string
	for _, pt := range PortTypes() {
		types = append(types, pt.Name)
	}
	for _, want := range []string{"iec-outlet", "rj45", "sfp"} {
		if !slices.Contains(types, want) {
			t.Errorf("port types %v lack %s", types, want)
		}
	}
	rj45, ok := PortTypeByName("rj45")
	if !ok || rj45.Label != "RJ45" || !slices.Equal(rj45.Protocols, []string{"network", "poe"}) {
		t.Fatalf("rj45 = %+v, %v", rj45, ok)
	}
	for _, c := range []struct{ name, label, fact, key string }{
		{"network", "Network", FactLink, "link-state"},
		{"poe", "PoE", FactPower, "port-poe-power"},
		{"ac_power", "AC power", FactPower, "outlet-state"},
	} {
		p, ok := ProtocolByName(c.name)
		if !ok || p.Label != c.label || p.Fact != c.fact || p.FactKey != c.key {
			t.Errorf("protocol %s = %+v, %v; want label %q, fact %q on %q", c.name, p, ok, c.label, c.fact, c.key)
		}
	}
}

func TestACatalogRowTheCodeCannotHonorIsRefused(t *testing.T) {
	for _, c := range []struct{ name, doc, want string }{
		{"unknown protocol", "port_types:\n  - { name: rj45, label: RJ45, protocols: [telepathy] }\nprotocols: []\n", "telepathy"},
		{"no protocols", "port_types:\n  - { name: rj45, label: RJ45, protocols: [] }\nprotocols: []\n", "carries no protocol"},
		{"no label", "port_types:\n  - { name: rj45, protocols: [network] }\nprotocols:\n  - { name: network, label: Network, fact: link, fact_key: link-state }\n", "label"},
		{"bad name", "port_types:\n  - { name: RJ 45, label: RJ45, protocols: [network] }\nprotocols:\n  - { name: network, label: Network, fact: link, fact_key: link-state }\n", "lower-case"},
		{"twice", "port_types:\n  - { name: rj45, label: RJ45, protocols: [network] }\n  - { name: rj45, label: RJ45, protocols: [network] }\nprotocols:\n  - { name: network, label: Network, fact: link, fact_key: link-state }\n", "twice"},
		{"unknown fact", "port_types: []\nprotocols:\n  - { name: network, label: Network, fact: mood, fact_key: link-state }\n", "mood"},
		{"unknown field", "port_types: []\nprotocols: []\nmediums: []\n", "mediums"},
		{"fact with no key", "protocols:\n  - { name: network, label: Network, fact: link }\n", "both or neither"},
		{"port of a protocol no port reports on", "port_types:\n  - { name: hdmi, label: HDMI, protocols: [video] }\nprotocols:\n  - { name: video, label: Video }\n", "no port reports on"},
		{"unknown command", "protocols:\n  - { name: network, label: Network, takes_down: hammer }\n", "hammer"},
		{"unknown medium", "kinds:\n  - { name: a-cable, label: A, medium: string, carries: [] }\n", "string"},
		{"kind that carries nothing", "media:\n  - { name: tin, label: Tin }\nkinds:\n  - { name: a-cable, label: A, medium: tin }\n", "carries nothing"},
		{"kind with no verbs", strings.Replace(kindDoc("video", "forward", "from"), "upstream_verb: on, ", "", 1), "both verbs"},
		{"kind of an unknown protocol", kindDoc("smoke", "forward", "from"), "smoke"},
		{"unknown direction", kindDoc("video", "sideways", "from"), "sideways"},
		{"unknown provider", kindDoc("video", "forward", "middle"), "middle"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.doc))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Parse = %v, want an error naming %q", err, c.want)
			}
		})
	}
}

func kindDoc(protocol, direction, provider string) string {
	return "protocols:\n  - { name: video, label: Video }\nmedia:\n  - { name: tin, label: Tin }\nkinds:\n" +
		"  - { name: a-cable, label: A, upstream_verb: on, downstream_verb: on, port_word: port, medium: tin, carries: [{ protocol: " + protocol + ", direction: " + direction + ", provider: " + provider + " }] }\n"
}

func TestEachKindOfConnectionSaysWhatItCarriesAndWhoProvidesIt(t *testing.T) {
	want := map[string]string{
		"hdmi-cable":    "hdmi audio:forward:from video:forward:from",
		"network-link":  "cat6 reached network:both:from",
		"power-cord":    "power-cord ac_power:forward:from",
		"rs232-control": "rs232 rs232_control:both:from",
		"speaker-wire":  "speaker-wire audio:forward:from",
	}
	for _, k := range Kinds() {
		got := k.Medium
		if k.ReachedThrough {
			got += " reached"
		}
		for _, c := range k.Carries {
			got += " " + c.Protocol + ":" + c.Direction + ":" + c.Provider
		}
		if got != want[k.Name] {
			t.Errorf("%s = %q, want %q", k.Name, got, want[k.Name])
		}
		delete(want, k.Name)
	}
	if len(want) > 0 {
		t.Errorf("kinds not in the catalog: %v", want)
	}
	if _, ok := KindByName("string-and-tins"); ok {
		t.Error("a kind the catalog lacks was found")
	}
}

// A power command on an outlet takes down what the outlet feeds, and a reboot
// takes down what runs on the component. Losing the network, or a picture,
// takes nothing down.
func TestWhichCommandTakesTheOtherEndDown(t *testing.T) {
	if got := TakenDownBy(Power); !slices.Equal(got, []string{"ac_power"}) {
		t.Errorf("losing power takes down along %v, want ac_power", got)
	}
	if got := TakenDownBy(Reboot); !slices.Equal(got, []string{"host"}) {
		t.Errorf("a reboot takes down along %v, want host", got)
	}
}

// Each kind says how it reads from either end, and what its port is called.
func TestEachKindSaysHowItReads(t *testing.T) {
	for name, want := range map[string]string{
		"power-cord": "powers/powered by/outlet/true", "network-link": "connected to/connected to/port/false",
	} {
		k, _ := KindByName(name)
		if got := k.UpstreamVerb + "/" + k.DownstreamVerb + "/" + k.PortWord + "/" + strconv.FormatBool(k.PortRequired); got != want {
			t.Errorf("%s reads %q, want %q", name, got, want)
		}
	}
}

func TestAPortTypeSaysWhichProtocolsFitIt(t *testing.T) {
	if err := CheckPort("rj45", []string{"network", "poe"}); err != nil {
		t.Fatalf("rj45 carrying network and PoE: %v", err)
	}
	for _, c := range []struct {
		typ       string
		protocols []string
		want      string
	}{
		{"usb-z", []string{"network"}, `port type "usb-z" is not one the catalog holds`},
		{"rj45", nil, "carries no protocol"},
		{"rj45", []string{"ac_power"}, `"ac_power" does not fit port type RJ45`},
		{"rj45", []string{"network", "network"}, `"network" twice`},
		{"iec-outlet", []string{"warp"}, `protocol "warp" is not one the catalog holds (ac_power, network, poe)`},
	} {
		err := CheckPort(c.typ, c.protocols)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("CheckPort(%s, %v) = %v, want %q", c.typ, c.protocols, err, c.want)
		}
	}
}
