package driver

import (
	"fmt"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// A driver declares the relationships its component takes part in (#3624):
// provides, the types its component can be the upstream of (a UCC platform
// observes systems on the records it lists), and uses, the types its
// component expects as a downstream (a display powered by a PDU). Each
// entry names a type of the relationship type catalog, and each field is
// held to that type's row. Phase 0 parses and validates them; the catalog
// holds observation, so that is the one type a driver can name today.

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
