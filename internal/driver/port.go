package driver

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/expression"
)

// Ports (#3808, the port model of #3804): a port is a row of a poll whose
// driver declares the rows are ports. Its name is the row's instance (ge2,
// 3), its type the physical side (rj45, iec-outlet) and its protocols the
// logical side (network, poe, ac_power). Everything the device reports under
// that instance belongs to the port. A poll whose rows are not ports but
// belong to one (an LLDP neighbor named by its own index) says how to find
// its port, as an expression over the row. No driver lists a port by hand,
// so one driver serves every model of a family.

// PortDecl says each row of a poll is a port of Type carrying Protocols.
type PortDecl struct {
	// Type is the port type, from the connection catalog (rj45, iec-outlet).
	Type string `json:"type"`
	// Protocols are what the port carries, each one that fits Type.
	Protocols []string `json:"protocols"`
}

// PortOfDecl says which port each row of a poll belongs to: the port whose
// Lookup value (a key a port poll of the same driver emits) equals Key,
// an expression over the row (its instance, the instance's dotted parts,
// its values by key as text).
type PortOfDecl struct {
	Lookup string `json:"lookup"`
	Key    string `json:"key"`
}

// PortKeyInput is what a port_of key reads about one row.
type PortKeyInput struct {
	Instance string            `expr:"instance" doc:"the row's instance, as its table names it (0.3.1)"`
	Parts    []string          `expr:"parts" doc:"the row's instance split at its dots (for 0.3.1, parts[1] is 3)"`
	Values   map[string]string `expr:"values" doc:"the row's values by key, as text (values['fdb-port'])"`
}

// PortKeySite is the expression site a port_of key compiles at.
const PortKeySite = "port_of"

var portKeyEnv = expression.MustEnv[PortKeyInput](expression.String,
	expression.WithBuiltins(expression.CriteriaBuiltins()...), expression.WithSite(PortKeySite))

// PortKeyEnv is the port_of site's environment.
func PortKeyEnv() expression.Env { return portKeyEnv }

// PortKey is a compiled port_of key.
type PortKey struct {
	Source  string
	program *expression.Program
}

// CompilePortKey compiles a port_of key: text, over a row.
func CompilePortKey(src string) (*PortKey, error) {
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("the key is empty")
	}
	p, err := expression.Compile(src, portKeyEnv)
	if err != nil {
		return nil, err
	}
	return &PortKey{Source: src, program: p}, nil
}

// Of is the key over one row: its instance and its values by key, as text.
// A key the row cannot give (parts[1] of an instance with no dot) is an
// error, and the row then belongs to no port. Pure.
func (k *PortKey) Of(instance string, values map[string]string) (string, error) {
	if values == nil {
		values = map[string]string{}
	}
	out, err := k.program.Run(PortKeyInput{Instance: instance, Parts: strings.Split(instance, "."), Values: values})
	if err != nil {
		return "", err
	}
	s, _ := out.(string)
	return s, nil
}

// The keys switch discovery (ADR-2875) reads a neighbor or forwarding row
// by: the LLDP neighbor's system name, chassis id and port id, and the
// forwarding table's port. Discovery reads such a row only on the port its
// poll's port_of finds, so a poll emitting one must declare port_of.
const (
	KeyLLDPNeighborName      = "lldp-neighbor-name"
	KeyLLDPNeighborChassisID = "lldp-neighbor-chassis-id"
	KeyLLDPNeighborPortID    = "lldp-neighbor-port-id"
	KeyFDBPort               = "fdb-port"
)

// portOfKeys are the keys a poll may emit only with a port_of.
var portOfKeys = []string{KeyLLDPNeighborName, KeyLLDPNeighborChassisID, KeyLLDPNeighborPortID, KeyFDBPort}

// validatePort holds one poll's port declarations to their shape: a port
// or a port_of only on a poll that reads a table, never both, a port's type
// and protocols from the catalog, a port_of's lookup and key both given and
// its key compiling, and a port_of on every poll emitting a key switch
// discovery reads by port. Pure.
func validatePort(p Poll) error {
	if p.PortOf == nil {
		for _, e := range p.Emits {
			if bare, _, err := SplitEmitName(e.Name); err == nil && slices.Contains(portOfKeys, bare) {
				return fmt.Errorf("driver: poll %q emits %s and declares no port_of: switch discovery reads that key only on the port a row belongs to, so declare port_of (lookup port-index, key parts[1] or values['fdb-port'])", p.Name, bare)
			}
		}
	}
	if p.Port == nil && p.PortOf == nil {
		return nil
	}
	if !p.ReadsTable() {
		return fmt.Errorf("driver: poll %q declares a port and reads no table: a port is a row of a table, so declare it on a walk or on records with no record_key", p.Name)
	}
	if p.Port != nil && p.PortOf != nil {
		return fmt.Errorf("driver: poll %q both declares its rows are ports and maps them to a port: declare one", p.Name)
	}
	if d := p.Port; d != nil {
		if err := connection.CheckPort(d.Type, d.Protocols); err != nil {
			return fmt.Errorf("driver: poll %q port: %w", p.Name, err)
		}
	}
	if d := p.PortOf; d != nil {
		if d.Lookup == "" {
			return fmt.Errorf("driver: poll %q port_of names no lookup: the key a port reports that the row's key is matched to (port-index)", p.Name)
		}
		if d.Key == "" {
			return fmt.Errorf("driver: poll %q port_of names no key: an expression over the row giving the lookup's value (parts[1])", p.Name)
		}
		if _, err := CompilePortKey(d.Key); err != nil {
			return fmt.Errorf("driver: poll %q port_of key: %w", p.Name, err)
		}
	}
	return nil
}

// validatePortLookups holds each port_of's lookup to a key a poll of the
// same driver declaring ports emits, so every mapped row has ports to be
// matched against. Pure.
func validatePortLookups(polls []Poll) error {
	reported := map[string]bool{}
	for _, p := range polls {
		if p.Port == nil {
			continue
		}
		for _, e := range p.Emits {
			if bare, _, err := SplitEmitName(e.Name); err == nil {
				reported[bare] = true
			}
		}
	}
	for _, p := range polls {
		if p.PortOf != nil && !reported[p.PortOf.Lookup] {
			return fmt.Errorf("driver: poll %q port_of lookup %q is not a key a poll declaring ports emits: name the port's own key the row's key matches (port-index)", p.Name, p.PortOf.Lookup)
		}
	}
	return nil
}
