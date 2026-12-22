// Package connection is the connection catalog (#3808, #3634): the port
// types a component's ports may be (RJ45, IEC outlet) and the protocols a
// port carries (network, PoE, AC power), each protocol with the fact word a
// rule reads about a port carrying it (link, power) and the key the port
// reports that fact under. The catalog is embedded YAML the boot seed writes
// into port_type; the driver spec reads the same rows to check a poll's port
// declaration. Pure: no I/O beyond the embedded file.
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

// Protocol is one protocol: the logical side of a port, what it carries.
type Protocol struct {
	Name    string `yaml:"name" json:"name"`
	Label   string `yaml:"label" json:"label"`
	Fact    string `yaml:"fact" json:"fact"`
	FactKey string `yaml:"fact_key" json:"fact_key"`
}

// Catalog is the parsed catalog.
type Catalog struct {
	PortTypes []PortType `yaml:"port_types" json:"port_types"`
	Protocols []Protocol `yaml:"protocols" json:"protocols"`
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

func protocolNames() []string {
	var out []string
	for _, p := range shipped().Protocols {
		out = append(out, p.Name)
	}
	return out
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
	protocols := map[string]bool{}
	for _, p := range c.Protocols {
		switch {
		case !protocolName.MatchString(p.Name):
			return Catalog{}, fmt.Errorf("connection: protocol %q is not lower-case words joined by _", p.Name)
		case protocols[p.Name]:
			return Catalog{}, fmt.Errorf("connection: protocol %q is listed twice", p.Name)
		case p.Label == "":
			return Catalog{}, fmt.Errorf("connection: protocol %q has no label", p.Name)
		case !slices.Contains(Facts, p.Fact):
			return Catalog{}, fmt.Errorf("connection: protocol %q fact %q; want one of %s", p.Name, p.Fact, strings.Join(Facts, ", "))
		case p.FactKey == "":
			return Catalog{}, fmt.Errorf("connection: protocol %q names no key its fact is reported under", p.Name)
		}
		protocols[p.Name] = true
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
			if !protocols[p] {
				return Catalog{}, fmt.Errorf("connection: port type %q carries %q, which is not a protocol of the catalog", t.Name, p)
			}
		}
		types[t.Name] = true
	}
	slices.SortFunc(c.PortTypes, func(a, b PortType) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(c.Protocols, func(a, b Protocol) int { return strings.Compare(a.Name, b.Name) })
	return c, nil
}
