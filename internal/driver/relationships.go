package driver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// A driver declares the relationships its component takes part in (#3624):
// provides, the types its component can be the upstream of (a UCC platform
// observes systems on the records it lists), and uses, the types its
// component expects as a downstream (a display powered by a PDU). Each
// entry names a type of the relationship type catalog, and each field is
// held to that type's row: a driver can name the types the catalog holds,
// observation and management (#3633).

// Provide is one relationship type a driver's component can be the upstream of.
type Provide struct {
	// Type is a relationship type of the catalog, such as observation.
	Type string `json:"type"`
	// Serves is what a service's record is for: meeting, booking or
	// recording. Only on a type that routes values.
	Serves string `json:"serves,omitempty"`
	// Instances is the row noun the relationship is on, one of the type's
	// upstream instances (records for an observation).
	Instances string `json:"instances,omitempty"`
	// For is the kind of downstream, when the type allows more than one.
	For string `json:"for,omitempty"`
	// Values are the keys the relationship carries, its state keys for root
	// grouping.
	Values []string `json:"values,omitempty"`
	// State names which of Values says off, and the values that mean off.
	State *ProvideState `json:"state,omitempty"`
	// RecordKey names the property a record is matched by, and whether the
	// driver vouches it is unique. Required on records.
	RecordKey *RecordKey `json:"record_key,omitempty"`
	// ExpectEvery is how often anything (a record or a keepalive) must arrive
	// from a pushed service; RecordEvery how often each record must.
	ExpectEvery string `json:"expect_every,omitempty"`
	RecordEvery string `json:"record_every,omitempty"`
	// Operations are the commands this component can send another one it
	// manages, by the command type asked of that component (reboot), and
	// DeclaredValueWrites the ones that set a value on it, by the property or
	// metric they set (volume). Each names one of this driver's own commands.
	// Management and power: a power operation is the command that cycles the
	// component an outlet or port feeds (power-cycle).
	Operations          map[string]ManagedCommand `json:"operations,omitempty"`
	DeclaredValueWrites map[string]ManagedCommand `json:"declared_value_writes,omitempty"`
	// RebootDropsPower says that when this component reboots, what it powers
	// (a switch's PoE ports) loses power too. Power only.
	RebootDropsPower bool `json:"reboot_drops_power,omitempty"`
}

// InstancePlaceholder is the argument value that becomes the relationship's
// upstream instance: the record, or the port, the managed component is on.
const InstancePlaceholder = "$instance"

// ManagedCommand is one of a driver's own commands as it is sent for a
// component it manages: the command type, and the params that go with it
// beside it in the same object, such as {"command": "device-reboot",
// "record": "$instance"}.
type ManagedCommand struct {
	Command string
	Args    map[string]json.RawMessage
}

// UnmarshalJSON reads the command and takes every other field as a param.
func (m *ManagedCommand) UnmarshalJSON(raw []byte) error {
	args := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &args); err != nil {
		return err
	}
	if c, ok := args["command"]; ok {
		if err := json.Unmarshal(c, &m.Command); err != nil {
			return fmt.Errorf("command: %w", err)
		}
		delete(args, "command")
	}
	m.Args = args
	return nil
}

// MarshalJSON writes the object UnmarshalJSON reads.
func (m ManagedCommand) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(m.Args)+1)
	for k, v := range m.Args {
		out[k] = v
	}
	out["command"] = m.Command
	return json.Marshal(out)
}

// ArgsFor is the params this command carries for one instance, the
// placeholder filled in.
func (m ManagedCommand) ArgsFor(instance string) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(m.Args))
	for k, v := range m.Args {
		if text, ok := argText(v); ok && text == InstancePlaceholder {
			v, _ = json.Marshal(instance)
		}
		out[k] = v
	}
	return out
}

func argText(raw json.RawMessage) (string, bool) {
	var s string
	err := json.Unmarshal(raw, &s)
	return s, err == nil
}

// Managed is how this driver sends a command type to a component it manages:
// its own command and that command's binding. recordKey is the key of the
// management relationship (empty on a port), which picks the provides entry.
// The command is the entry's operation for the type or, for a type that sets
// target, its declared value write of that key. Both nil when the driver has
// neither.
func (s *Spec) Managed(recordKey, commandType, target string) (*ManagedCommand, *CommandBinding) {
	return s.Routed(relationship.TypeManagement, recordKey, commandType, target)
}

// Routed is how this driver sends a command type through a relationship of
// one type (management, or power for an outlet or port that feeds the
// component): see Managed. recordKey is empty for a type with no records.
func (s *Spec) Routed(relType, recordKey, commandType, target string) (*ManagedCommand, *CommandBinding) {
	for _, p := range s.Provides {
		key := ""
		if p.RecordKey != nil {
			key = p.RecordKey.Key
		}
		if p.Type != relType || key != recordKey {
			continue
		}
		m, ok := p.Operations[commandType]
		if !ok && target != "" {
			m, ok = p.DeclaredValueWrites[target]
		}
		if !ok {
			continue
		}
		for i := range s.Commands {
			if s.Commands[i].CommandType == m.Command {
				return &m, &s.Commands[i]
			}
		}
	}
	return nil, nil
}

// RoutedProvide is the provides entry of one relationship type and record
// key, nil when the driver has none: what the upstream reports to say its
// instance is off, and the row noun it uses.
func (s *Spec) RoutedProvide(relType, recordKey string) *Provide {
	for i := range s.Provides {
		p := &s.Provides[i]
		key := ""
		if p.RecordKey != nil {
			key = p.RecordKey.Key
		}
		if p.Type == relType && key == recordKey {
			return p
		}
	}
	return nil
}

// RebootDropsPower is whether a reboot of this component takes the power of
// what it feeds, as a PoE switch's does.
func (s *Spec) RebootDropsPower() bool {
	for _, p := range s.Provides {
		if p.Type == relationship.TypePower && p.RebootDropsPower {
			return true
		}
	}
	return false
}

// ProvideState is the one value of a provided relationship that says the
// upstream's instance is off.
type ProvideState struct {
	Key string   `json:"key"`
	Off []string `json:"off"`
}

// RecordKey is the property a record is matched by.
type RecordKey struct {
	Key    string `json:"key"`
	Unique bool   `json:"unique,omitempty"`
}

// Use is one relationship type a driver's component expects as a downstream.
type Use struct {
	Type string `json:"type"`
	// Quorum is how many of the component's relationships of this type
	// must be up, for a type that allows a quorum.
	Quorum *int `json:"quorum,omitempty"`
	// DownstreamInstances is the row noun a relationship lands on, one of the
	// type's downstream instances.
	DownstreamInstances string `json:"downstream_instances,omitempty"`
	// RedundancyRule names the rule that raises "redundancy lost" on one
	// instance of a quorum.
	RedundancyRule string `json:"redundancy_rule,omitempty"`
	// State and Selected name the component's own keys the relationship is
	// read through: the state on the selected input, and which is selected.
	State    string `json:"state,omitempty"`
	Selected string `json:"selected,omitempty"`
}

// The serves kinds a record may fill a slot as.
var servesKinds = []string{"meeting", "booking", "recording"}

// validateRelationships holds provides and uses to the relationship type
// catalog: a type this binary builds, the instances, ends and quorum its row
// allows, and, with a Catalog, keys the catalogs hold.
func (s *Spec) validateRelationships(cat Catalog) error {
	seen := map[string]bool{}
	for i, p := range s.Provides {
		t, ok := relationship.ByName(p.Type)
		if !ok {
			return fmt.Errorf("driver: provides %d names relationship type %q, which this binary does not build (it builds %v)", i, p.Type, relationship.Names())
		}
		where := fmt.Sprintf("provides %s", p.Type)
		if p.Instances == "" && len(t.UpstreamInstances) > 0 {
			return fmt.Errorf("driver: %s names no instances; want one of %v", where, t.UpstreamInstances)
		}
		if p.Instances != "" && !t.HasUpstreamInstance(p.Instances) {
			return fmt.Errorf("driver: %s instances %q; want one of %v", where, p.Instances, t.UpstreamInstances)
		}
		switch {
		case p.For == "" && len(t.DownstreamKinds) > 1:
			return fmt.Errorf("driver: %s names no for; want one of %v", where, t.DownstreamKinds)
		case p.For != "" && !t.AllowsEnd("downstream", p.For):
			return fmt.Errorf("driver: %s for %q; want one of %v", where, p.For, t.DownstreamKinds)
		}
		if p.Serves != "" {
			if !t.Has(relationship.BehaviorRoutesValues) {
				return fmt.Errorf("driver: %s serves %q, but a %s relationship carries no records to serve with", where, p.Serves, t.Name)
			}
			if !slices.Contains(servesKinds, p.Serves) {
				return fmt.Errorf("driver: %s serves %q; want one of %v", where, p.Serves, servesKinds)
			}
		}
		values := map[string]bool{}
		for _, v := range p.Values {
			if values[v] {
				return fmt.Errorf("driver: %s lists value %q twice", where, v)
			}
			values[v] = true
			if cat != nil {
				if _, ok := cat.LaneOf(v); !ok {
					return fmt.Errorf("driver: %s value %q is in no catalog", where, v)
				}
			}
		}
		if p.State != nil {
			if !values[p.State.Key] {
				return fmt.Errorf("driver: %s state key %q is not one of its values %v", where, p.State.Key, p.Values)
			}
			if len(p.State.Off) == 0 {
				return fmt.Errorf("driver: %s state %q names no value that means off", where, p.State.Key)
			}
		}
		records := p.Instances == "records"
		switch {
		case records && (p.RecordKey == nil || p.RecordKey.Key == ""):
			return fmt.Errorf("driver: %s on records names no record_key: a record is matched by its key", where)
		case !records && p.RecordKey != nil:
			return fmt.Errorf("driver: %s names a record_key, but it is on %q, not records", where, p.Instances)
		case records && cat != nil:
			if lane, ok := cat.LaneOf(p.RecordKey.Key); !ok || lane != "property" {
				return fmt.Errorf("driver: %s record_key %q is not a registered property type", where, p.RecordKey.Key)
			}
		}
		for name, every := range map[string]string{"expect_every": p.ExpectEvery, "record_every": p.RecordEvery} {
			if every == "" {
				continue
			}
			if !records {
				return fmt.Errorf("driver: %s %s applies to records only", where, name)
			}
			d, err := time.ParseDuration(every)
			if err != nil || d <= 0 {
				return fmt.Errorf("driver: %s %s %q is not a duration above zero", where, name, every)
			}
			if name == "expect_every" && d < MinExpectEvery {
				return fmt.Errorf("driver: %s expect_every %q is under 30s, the shortest quiet the server can time: it checks every 15 seconds, so say 30s or more", where, every)
			}
		}
		if err := s.validateManaged(where, t, p, cat); err != nil {
			return err
		}
		key := p.Type + "/" + p.For
		if p.RecordKey != nil {
			key += "/" + p.RecordKey.Key
		}
		if seen[key] {
			return fmt.Errorf("driver: %s for %s is declared twice", where, p.For)
		}
		seen[key] = true
	}
	used := map[string]bool{}
	for i, u := range s.Uses {
		t, ok := relationship.ByName(u.Type)
		if !ok {
			return fmt.Errorf("driver: uses %d names relationship type %q, which this binary does not build (it builds %v)", i, u.Type, relationship.Names())
		}
		where := fmt.Sprintf("uses %s", u.Type)
		if used[u.Type] {
			return fmt.Errorf("driver: %s is declared twice", where)
		}
		used[u.Type] = true
		if u.Quorum != nil {
			if !t.QuorumAllowed {
				return fmt.Errorf("driver: %s names a quorum, but a %s relationship takes no quorum", where, t.Name)
			}
			if *u.Quorum < 1 {
				return fmt.Errorf("driver: %s quorum %d; want one or more", where, *u.Quorum)
			}
		}
		if u.RedundancyRule != "" && u.Quorum == nil {
			return fmt.Errorf("driver: %s names a redundancy_rule with no quorum", where)
		}
		if u.DownstreamInstances != "" && !slices.Contains(t.DownstreamInstances, u.DownstreamInstances) {
			return fmt.Errorf("driver: %s downstream_instances %q; want one of %v", where, u.DownstreamInstances, t.DownstreamInstances)
		}
		if cat != nil {
			for _, k := range []string{u.State, u.Selected} {
				if k == "" {
					continue
				}
				if _, ok := cat.LaneOf(k); !ok {
					return fmt.Errorf("driver: %s key %q is in no catalog", where, k)
				}
			}
		}
	}
	return nil
}

// validateManaged holds a provides entry's operations and declared value
// writes to its type, to the driver's own commands and to the catalogs.
func (s *Spec) validateManaged(where string, t relationship.Type, p Provide, cat Catalog) error {
	if p.RebootDropsPower && p.Type != relationship.TypePower {
		return fmt.Errorf("driver: %s names reboot_drops_power, which only a power relationship has", where)
	}
	if len(p.Operations) > 0 && !t.Has(relationship.BehaviorRoutesCommands) {
		return fmt.Errorf("driver: %s names operations, but a %s relationship passes no commands on", where, t.Name)
	}
	if len(p.DeclaredValueWrites) > 0 && !t.Has(relationship.BehaviorRoutesDeclaredValues) {
		return fmt.Errorf("driver: %s names declared_value_writes, but a %s relationship passes no declared values on", where, t.Name)
	}
	if t.Has(relationship.BehaviorRoutesCommands) && len(p.Operations)+len(p.DeclaredValueWrites) == 0 {
		return fmt.Errorf("driver: %s names no operations and no declared_value_writes, so nothing can be sent through it", where)
	}
	for _, name := range slices.Sorted(maps.Keys(p.Operations)) {
		if cat != nil && !cat.CommandTypeExists(name) {
			return fmt.Errorf("driver: %s operation %q is not a command type", where, name)
		}
		if err := s.validateManagedCommand(fmt.Sprintf("%s operation %q", where, name), p.Operations[name]); err != nil {
			return err
		}
	}
	for _, key := range slices.Sorted(maps.Keys(p.DeclaredValueWrites)) {
		at, m := fmt.Sprintf("%s declared_value_writes %q", where, key), p.DeclaredValueWrites[key]
		if err := s.validateManagedCommand(at, m); err != nil {
			return err
		}
		if cat == nil {
			continue
		}
		if lane, ok := cat.LaneOf(key); !ok || (lane != "property" && lane != "metric") {
			return fmt.Errorf("driver: %s is in no catalog of properties or metrics", at)
		}
		// The value is confirmed by reading what the command sets, so the two
		// must be one key.
		if target := cat.CommandTarget(m.Command); target != key {
			return fmt.Errorf("driver: %s is sent by command %q, which sets %q", at, m.Command, target)
		}
	}
	return nil
}

func (s *Spec) validateManagedCommand(at string, m ManagedCommand) error {
	if m.Command == "" {
		return fmt.Errorf("driver: %s names no command", at)
	}
	if !slices.ContainsFunc(s.Commands, func(c CommandBinding) bool { return c.CommandType == m.Command }) {
		return fmt.Errorf("driver: %s names command %q, which this driver does not have", at, m.Command)
	}
	told := false
	for _, name := range slices.Sorted(maps.Keys(m.Args)) {
		raw := bytes.TrimSpace(m.Args[name])
		if len(raw) == 0 || raw[0] == '[' || raw[0] == '{' || string(raw) == "null" {
			return fmt.Errorf("driver: %s argument %q takes one value, a string, a number or true or false", at, name)
		}
		text, ok := argText(m.Args[name])
		if !ok || !strings.HasPrefix(text, "$") {
			continue
		}
		if text != InstancePlaceholder {
			return fmt.Errorf("driver: %s argument %q is %q; the one placeholder is %s", at, name, text, InstancePlaceholder)
		}
		told = true
	}
	if !told {
		return fmt.Errorf("driver: %s never says which instance it is for: give one argument the value %s", at, InstancePlaceholder)
	}
	return nil
}
