// Package connection is the connection catalog (#3808, #3634): the port
// types a component's ports may be (RJ45, IEC outlet) and the protocols a
// port carries (network, PoE, AC power), each protocol with the fact word a
// rule reads about a port carrying it (link, power) and the key the port
// reports that fact under. The catalog is embedded YAML the boot seed writes
// into port_type; the driver spec reads the same rows to check a poll's port
// declaration. It also holds what a connection between two components can be
// (#3752): each kind, what it is made of, and the protocols it carries, each
// with the way it flows and the end that provides it. Pure: no I/O beyond the embedded file.
package connection

import (
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed catalog.yaml
var catalogYAML []byte

// The fact words (#3808): what a port says about a protocol it carries.
// Rules and the walk of later slices read a port's facts by these words.
const (
	// FactLink is whether a port's link is up (network).
	FactLink = "link"
	// FactPower is whether power flows out of a port (AC power, PoE).
	FactPower = "power"
)

// Facts is every fact word, in the order the docs list them.
var Facts = []string{FactLink, FactPower}

// PortType is one port type: the physical side of a port.
type PortType struct {
	Name      string   `yaml:"name" json:"name"`
	Label     string   `yaml:"label" json:"label"`
	Protocols []string `yaml:"protocols" json:"protocols"`
}

// The protocols the code names. Each is a row of the catalog.
const (
	ProtocolACPower      = "ac_power"
	ProtocolAudio        = "audio"
	ProtocolHost         = "host"
	ProtocolNetwork      = "network"
	ProtocolPoE          = "poe"
	ProtocolRS232Control = "rs232_control"
	ProtocolVideo        = "video"
)

// The kinds of connection today's links are stored as. Each is a row of the
// catalog.
const (
	KindHDMICable    = "hdmi-cable"
	KindNetworkLink  = "network-link"
	KindPowerCord    = "power-cord"
	KindRS232Control = "rs232-control"
	KindSpeakerWire  = "speaker-wire"
)

// What happens to a component that takes down what depends on it. It is also
// the reason an outpost is given for holding an endpoint.
const (
	// Power is the port a protocol comes from (an outlet) losing power.
	Power = "power"
	// Reboot is the component itself restarting.
	Reboot = "reboot"
)

// The ends of a connection, as a provider.
const (
	EndFrom = "from"
	EndTo   = "to"
	// EndNone is a protocol the connection only carries: neither end depends
	// on the other for it.
	EndNone = "none"
)

var (
	directions = []string{"forward", "reverse", "both"}
	providers  = []string{EndFrom, EndTo, EndNone}
	takesDown  = []string{Power, Reboot}
)

// Protocol is one protocol: the logical side of a port, what it carries. Fact
// and FactKey are empty for one no port reports on. TakesDown is what
// happens to its provider that takes the other end down, empty for none.
type Protocol struct {
	Name      string `yaml:"name" json:"name"`
	Label     string `yaml:"label" json:"label"`
	Fact      string `yaml:"fact" json:"fact"`
	FactKey   string `yaml:"fact_key" json:"fact_key"`
	TakesDown string `yaml:"takes_down" json:"takes_down"`
	// The words for each end, which the console's forms read.
	Source      string `yaml:"source" json:"source"`
	Reaches     string `yaml:"reaches" json:"reaches"`
	PluggedInto string `yaml:"plugged_into" json:"plugged_into"`
}

// Medium is what a connection is made of.
type Medium struct {
	Name  string `yaml:"name" json:"name"`
	Label string `yaml:"label" json:"label"`
}

// Carried is one protocol a connection carries: the way it flows, and the end
// that provides it. The other end depends on that one, never the reverse.
type Carried struct {
	Protocol  string `yaml:"protocol" json:"protocol"`
	Direction string `yaml:"direction" json:"direction"`
	Provider  string `yaml:"provider" json:"provider"`
}

// Kind is one kind of connection: a ready-made cable or link. Its verbs say
// how each end reads, and PortWord what a person calls the port it comes from.
type Kind struct {
	Name           string    `yaml:"name" json:"name"`
	Label          string    `yaml:"label" json:"label"`
	UpstreamVerb   string    `yaml:"upstream_verb" json:"upstream_verb"`
	DownstreamVerb string    `yaml:"downstream_verb" json:"downstream_verb"`
	PortWord       string    `yaml:"port_word" json:"port_word"`
	PortRequired   bool      `yaml:"port_required" json:"port_required"`
	Medium         string    `yaml:"medium" json:"medium"`
	ReachedThrough bool      `yaml:"reached_through" json:"reached_through"`
	Carries        []Carried `yaml:"carries" json:"carries"`
}

// Catalog is the parsed catalog.
type Catalog struct {
	PortTypes []PortType `yaml:"port_types" json:"port_types"`
	Protocols []Protocol `yaml:"protocols" json:"protocols"`
	Media     []Medium   `yaml:"media" json:"media"`
	Kinds     []Kind     `yaml:"kinds" json:"kinds"`
}

var (
	loadOnce sync.Once
	loaded   Catalog
	loadErr  error
)

// shipped is the embedded catalog, parsed and validated once. It panics on
// a malformed embedded file: the binary would ship a broken catalog, which a
// test catches first.
func shipped() Catalog {
	loadOnce.Do(func() { loaded, loadErr = Parse(catalogYAML) })
	if loadErr != nil {
		panic(loadErr)
	}
	return loaded
}

// PortTypes is the shipped port types, by name.
func PortTypes() []PortType { return slices.Clone(shipped().PortTypes) }

// Protocols is the shipped protocols, by name.
func Protocols() []Protocol { return slices.Clone(shipped().Protocols) }

// Media is the shipped media, by name.
func Media() []Medium { return slices.Clone(shipped().Media) }

// Kinds is the shipped kinds of connection, by name.
func Kinds() []Kind { return slices.Clone(shipped().Kinds) }

// KindByName is the shipped kind of connection of that name.
func KindByName(name string) (Kind, bool) {
	i := slices.IndexFunc(shipped().Kinds, func(k Kind) bool { return k.Name == name })
	if i < 0 {
		return Kind{}, false
	}
	return shipped().Kinds[i], true
}

// TakenDownBy is the protocols whose other end goes down with what happens
// (Power, Reboot) to the end that provides them, by name.
func TakenDownBy(what string) []string {
	var out []string
	for _, p := range shipped().Protocols {
		if p.TakesDown == what {
			out = append(out, p.Name)
		}
	}
	return out
}

// PortTypeByName is the shipped port type of that name.
func PortTypeByName(name string) (PortType, bool) {
	i := slices.IndexFunc(shipped().PortTypes, func(t PortType) bool { return t.Name == name })
	if i < 0 {
		return PortType{}, false
	}
	return shipped().PortTypes[i], true
}

// ProtocolByName is the shipped protocol of that name.
func ProtocolByName(name string) (Protocol, bool) {
	i := slices.IndexFunc(shipped().Protocols, func(p Protocol) bool { return p.Name == name })
	if i < 0 {
		return Protocol{}, false
	}
	return shipped().Protocols[i], true
}

// CheckPort holds a port declaration to the catalog: a port type it holds,
// and at least one protocol, each one the catalog holds, that fits the type,
// listed once.
func CheckPort(portType string, protocols []string) error {
	t, ok := PortTypeByName(portType)
	if !ok {
		return fmt.Errorf("port type %q is not one the catalog holds (%s)", portType, strings.Join(portTypeNames(), ", "))
	}
	if len(protocols) == 0 {
		return fmt.Errorf("the port carries no protocol: name what it carries (%s)", strings.Join(t.Protocols, ", "))
	}
	seen := map[string]bool{}
	for _, p := range protocols {
		if _, ok := ProtocolByName(p); !ok {
			return fmt.Errorf("protocol %q is not one the catalog holds (%s)", p, strings.Join(protocolNames(), ", "))
		}
		if !slices.Contains(t.Protocols, p) {
			return fmt.Errorf("protocol %q does not fit port type %s, which carries %s", p, t.Label, strings.Join(t.Protocols, ", "))
		}
		if seen[p] {
			return fmt.Errorf("the port lists protocol %q twice", p)
		}
		seen[p] = true
	}
	return nil
}

func portTypeNames() []string {
	var out []string
	for _, t := range shipped().PortTypes {
		out = append(out, t.Name)
	}
	return out
}

// protocolNames is the protocols a port may carry.
func protocolNames() []string {
	var out []string
	for _, t := range shipped().PortTypes {
		out = append(out, t.Protocols...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

var (
	portTypeName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	protocolName = regexp.MustCompile(`^[a-z0-9]+(_[a-z0-9]+)*$`)
)

// Parse decodes a catalog document and validates every row: names of their
// shape, listed once, each with a label, each port type carrying at least
// one protocol the document holds, each protocol a known fact and its key.
func Parse(raw []byte) (Catalog, error) {
	var c Catalog
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Catalog{}, fmt.Errorf("connection: parse catalog: %w", err)
	}
	protocols := map[string]Protocol{}
	for _, p := range c.Protocols {
		switch {
		case !protocolName.MatchString(p.Name):
			return Catalog{}, fmt.Errorf("connection: protocol %q is not lower-case words joined by _", p.Name)
		case protocols[p.Name].Name != "":
			return Catalog{}, fmt.Errorf("connection: protocol %q is listed twice", p.Name)
		case p.Label == "":
			return Catalog{}, fmt.Errorf("connection: protocol %q has no label", p.Name)
		case (p.Fact == "") != (p.FactKey == ""):
			return Catalog{}, fmt.Errorf("connection: protocol %q fact %q, fact_key %q: name both or neither", p.Name, p.Fact, p.FactKey)
		case p.Fact != "" && !slices.Contains(Facts, p.Fact):
			return Catalog{}, fmt.Errorf("connection: protocol %q fact %q; want one of %s", p.Name, p.Fact, strings.Join(Facts, ", "))
		case p.TakesDown != "" && !slices.Contains(takesDown, p.TakesDown):
			return Catalog{}, fmt.Errorf("connection: protocol %q takes_down %q; want one of %s", p.Name, p.TakesDown, strings.Join(takesDown, ", "))
		}
		protocols[p.Name] = p
	}
	types := map[string]bool{}
	for _, t := range c.PortTypes {
		switch {
		case !portTypeName.MatchString(t.Name):
			return Catalog{}, fmt.Errorf("connection: port type %q is not lower-case words joined by -", t.Name)
		case types[t.Name]:
			return Catalog{}, fmt.Errorf("connection: port type %q is listed twice", t.Name)
		case t.Label == "":
			return Catalog{}, fmt.Errorf("connection: port type %q has no label", t.Name)
		case len(t.Protocols) == 0:
			return Catalog{}, fmt.Errorf("connection: port type %q carries no protocol", t.Name)
		}
		for _, p := range t.Protocols {
			switch known := protocols[p]; {
			case known.Name == "":
				return Catalog{}, fmt.Errorf("connection: port type %q carries %q, which is not a protocol of the catalog", t.Name, p)
			case known.Fact == "":
				return Catalog{}, fmt.Errorf("connection: port type %q carries %q, which no port reports on", t.Name, p)
			}
		}
		types[t.Name] = true
	}
	if err := checkKinds(c, protocols); err != nil {
		return Catalog{}, err
	}
	slices.SortFunc(c.Media, func(a, b Medium) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(c.Kinds, func(a, b Kind) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(c.PortTypes, func(a, b PortType) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(c.Protocols, func(a, b Protocol) int { return strings.Compare(a.Name, b.Name) })
	return c, nil
}

// checkKinds holds each medium and each kind of connection to the document:
// names of their shape, listed once, each with a label, each kind made of a
// medium it holds and carrying at least one protocol it holds, each once, with
// a direction and a provider the code knows.
func checkKinds(c Catalog, protocols map[string]Protocol) error {
	media := map[string]bool{}
	for _, m := range c.Media {
		switch {
		case !portTypeName.MatchString(m.Name):
			return fmt.Errorf("connection: medium %q is not lower-case words joined by -", m.Name)
		case media[m.Name]:
			return fmt.Errorf("connection: medium %q is listed twice", m.Name)
		case m.Label == "":
			return fmt.Errorf("connection: medium %q has no label", m.Name)
		}
		media[m.Name] = true
	}
	kinds := map[string]bool{}
	for _, k := range c.Kinds {
		switch {
		case !portTypeName.MatchString(k.Name):
			return fmt.Errorf("connection: kind %q is not lower-case words joined by -", k.Name)
		case kinds[k.Name]:
			return fmt.Errorf("connection: kind %q is listed twice", k.Name)
		case k.Label == "":
			return fmt.Errorf("connection: kind %q has no label", k.Name)
		case !media[k.Medium]:
			return fmt.Errorf("connection: kind %q is made of %q, which is not a medium of the catalog", k.Name, k.Medium)
		case len(k.Carries) == 0:
			return fmt.Errorf("connection: kind %q carries nothing", k.Name)
		case k.UpstreamVerb == "" || k.DownstreamVerb == "" || k.PortWord == "":
			return fmt.Errorf("connection: kind %q needs both verbs and a port_word", k.Name)
		}
		seen := map[string]bool{}
		for _, p := range k.Carries {
			switch {
			case protocols[p.Protocol].Name == "":
				return fmt.Errorf("connection: kind %q carries %q, which is not a protocol of the catalog", k.Name, p.Protocol)
			case seen[p.Protocol]:
				return fmt.Errorf("connection: kind %q carries %q twice", k.Name, p.Protocol)
			case !slices.Contains(directions, p.Direction):
				return fmt.Errorf("connection: kind %q carries %q %q; want one of %s", k.Name, p.Protocol, p.Direction, strings.Join(directions, ", "))
			case !slices.Contains(providers, p.Provider):
				return fmt.Errorf("connection: kind %q has %q provided by %q; want one of %s", k.Name, p.Protocol, p.Provider, strings.Join(providers, ", "))
			}
			seen[p.Protocol] = true
		}
		kinds[k.Name] = true
	}
	return nil
}
