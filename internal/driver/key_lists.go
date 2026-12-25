package driver

import (
	"fmt"
	"slices"
	"strings"
)

// ListedKey is one key of a driver's stars (#3069) or identity (#4039) resolved
// for a reader: the key, and the lane and namespace the search path resolves it
// to (ADR-0318, ADR-1307). The three ingest catalogs share one name space, so a
// bare key is one signal on one lane and a list never carries a lane of its own.
type ListedKey struct {
	Key       string `json:"key"`
	Lane      string `json:"lane"`
	Namespace string `json:"namespace"`
	// InsteadOf is set on a key of the default identity that shows only when
	// the key it names has no value.
	InsteadOf string `json:"instead_of,omitempty"`
}

// DefaultKey is one key of the default identity.
type DefaultKey struct{ Key, InsteadOf string }

// DefaultIdentity is what identifies a component whose drivers list nothing,
// and one with no driver (#4039): its serial number, then the name it has on the
// network, or its address when it has no name. This is the one place that says
// so: a driver's read, a component's read and the console all follow it.
var DefaultIdentity = []DefaultKey{{Key: "serial-number"}, {Key: "hostname"}, {Key: "ip-address", InsteadOf: "hostname"}}

// KeyLists are the two lists of a driver a page reads, resolved: the values
// worth seeing first, and the ones that say which component this is.
type KeyLists struct {
	Stars, Identity []ListedKey
	// IdentityDefault is whether Identity is DefaultIdentity, the driver having
	// listed none.
	IdentityDefault bool
}

// KeyResolver resolves a bare key along the search path to its lane and the
// namespace of the row that answers; ok is false for a key nothing resolves.
type KeyResolver interface {
	ResolveKey(name string) (lane, namespace string, ok bool)
}

// emittedKeys is every bare key the spec's polls and listeners emit, log lines
// aside (they have no key).
func (s *Spec) emittedKeys() map[string]bool {
	keys := map[string]bool{}
	add := func(emits []Emit) {
		for _, em := range emits {
			if em.Log != nil || em.Name == "" {
				continue
			}
			if bare, _, err := SplitEmitName(em.Name); err == nil {
				keys[bare] = true
			}
		}
	}
	for _, p := range s.Polls {
		add(p.Emits)
	}
	for _, l := range s.Listeners {
		add(l.Emits)
	}
	return keys
}

// validateKeyLists holds the stars and the identity to the same rules, and to
// each other: a key is At a glance or in the first lines of the page, never
// both, or the page would say it twice.
func (s *Spec) validateKeyLists(cat Catalog) error {
	if len(s.Stars) == 0 && len(s.Identity) == 0 {
		return nil
	}
	emitted := s.emittedKeys()
	if err := validateKeyList("a star", "star", s.Stars, emitted, cat); err != nil {
		return err
	}
	if err := validateKeyList("an identity key", "identity key", s.Identity, emitted, cat); err != nil {
		return err
	}
	for _, key := range s.Identity {
		if slices.Contains(s.Stars, key) {
			return fmt.Errorf("driver: key %q is in both stars and identity; keep it in one", key)
		}
	}
	return nil
}

// validateKeyList holds each key of one list to a whole key the spec emits,
// once, on the metric or property lane. With no catalog the lane is unknown, so
// only the emitted and once rules hold. one and noun name the entry in a refusal.
func validateKeyList(one, noun string, keys []string, emitted map[string]bool, cat Catalog) error {
	seen := map[string]bool{}
	for _, key := range keys {
		if key == "" {
			return fmt.Errorf("driver: %s is empty: name a key the spec emits", one)
		}
		if strings.ContainsAny(key, "[]") {
			return fmt.Errorf("driver: %s %q names one instance; %s is a whole key, covering every instance (drop the [instance])", noun, key, one)
		}
		if seen[key] {
			return fmt.Errorf("driver: %s %q is listed twice", noun, key)
		}
		seen[key] = true
		if !emitted[key] {
			return fmt.Errorf("driver: %s %q is a key the spec never emits; %s names a key a poll or a listener emits", noun, key, one)
		}
		if cat == nil {
			continue
		}
		if lane, _ := cat.LaneOf(key); lane != LaneMetric && lane != LaneProperty {
			return fmt.Errorf("driver: %s %q is on the %s lane; %s is a metric or a property", noun, key, lane, one)
		}
	}
	return nil
}

// ResolveStars is the spec's stars as a reader sees them (resolveKeys).
func (s *Spec) ResolveStars(r KeyResolver) []ListedKey { return resolveKeys(s.Stars, r) }

// ListsIdentity is whether the driver says what identifies a component itself.
// Its list then replaces the default and never adds to it.
func (s *Spec) ListsIdentity() bool { return s != nil && len(s.Identity) > 0 }

// ResolveIdentity is the spec's identity as a reader sees it (resolveKeys), or
// the default when it lists none.
func (s *Spec) ResolveIdentity(r KeyResolver) []ListedKey {
	if s.ListsIdentity() {
		return resolveKeys(s.Identity, r)
	}
	out := make([]ListedKey, 0, len(DefaultIdentity))
	for _, d := range DefaultIdentity {
		for _, k := range resolveKeys([]string{d.Key}, r) {
			k.InsteadOf = d.InsteadOf
			out = append(out, k)
		}
	}
	return out
}

// resolveKeys resolves a list along the search path, in its declared order. A
// key that no longer resolves (its catalog row removed since the write) is left
// out rather than guessed. Never nil, so a driver that lists none reads as an
// empty list.
func resolveKeys(keys []string, r KeyResolver) []ListedKey {
	out := make([]ListedKey, 0, len(keys))
	for _, key := range keys {
		lane, ns, ok := r.ResolveKey(key)
		if !ok {
			continue
		}
		out = append(out, ListedKey{Key: key, Lane: lane, Namespace: ns})
	}
	return out
}
