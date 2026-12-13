package driver

import (
	"fmt"
	"strings"
	"time"
)

// Star is one starred key resolved for a reader (#3069): the key, and the lane
// and namespace the search path resolves it to (ADR-0318, ADR-1307). The
// three ingest catalogs share one name space, so a bare key is one signal on
// one lane and a star never carries a lane of its own.
type Star struct {
	Key       string `json:"key"`
	Lane      string `json:"lane"`
	Namespace string `json:"namespace"`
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

// validateStars holds each star to a whole key the spec emits, once, on the
// metric or property lane. With no catalog the lane is unknown, so only the
// emitted and once rules hold.
func (s *Spec) validateStars(cat Catalog) error {
	if len(s.Stars) == 0 {
		return nil
	}
	emitted := s.emittedKeys()
	seen := map[string]bool{}
	for _, key := range s.Stars {
		if key == "" {
			return fmt.Errorf("driver: a star is empty: name a key the spec emits")
		}
		if strings.ContainsAny(key, "[]") {
			return fmt.Errorf("driver: star %q names one instance; a star is a whole key, covering every instance (drop the [instance])", key)
		}
		if seen[key] {
			return fmt.Errorf("driver: star %q is listed twice", key)
		}
		seen[key] = true
		if !emitted[key] {
			return fmt.Errorf("driver: star %q is a key the spec never emits; a star names a key a poll or a listener emits", key)
		}
		if cat == nil {
			continue
		}
		if lane, _ := cat.LaneOf(key); lane != LaneMetric && lane != LaneProperty {
			return fmt.Errorf("driver: star %q is on the %s lane; only metric and property keys are starred", key, lane)
		}
	}
	return nil
}

// ResolveStars is the spec's stars as a reader sees them, in declared order,
// each resolved along the search path. A key that no longer resolves (its
// catalog row removed since the write) is left out rather than guessed. Never
// nil, so an unstarred driver reads as an empty list.
func (s *Spec) ResolveStars(r KeyResolver) []Star {
	out := make([]Star, 0, len(s.Stars))
	for _, key := range s.Stars {
		lane, ns, ok := r.ResolveKey(key)
		if !ok {
			continue
		}
		out = append(out, Star{Key: key, Lane: lane, Namespace: ns})
	}
	return out
}

// PolledStarIntervals is how often each starred key is due (#3564): the
// shortest schedule of the polls that emit it. A key only a listener emits is
// pushed to us, has no due time, and is left out, so it is never missing on
// its own. Pure.
func (s *Spec) PolledStarIntervals() map[string]time.Duration {
	out := map[string]time.Duration{}
	starred := map[string]bool{}
	for _, k := range s.Stars {
		starred[k] = true
	}
	for _, p := range s.Polls {
		every := p.Schedule.Interval()
		if every <= 0 {
			continue
		}
		for _, em := range p.Emits {
			if em.Log != nil || em.Name == "" {
				continue
			}
			bare, _, err := SplitEmitName(em.Name)
			if err != nil || !starred[bare] {
				continue
			}
			if cur, ok := out[bare]; !ok || every < cur {
				out[bare] = every
			}
		}
	}
	return out
}
