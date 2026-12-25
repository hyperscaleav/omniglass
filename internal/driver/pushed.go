package driver

import (
	"fmt"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// A service can send its values to us instead of being asked (#3633). Its
// driver then names no transport and no poll, listener or command: nothing is
// dialed, so there is no endpoint. Its provides says what its records are and
// how often something must arrive. A service that pushes only when a value
// changes may be quiet for hours, so its driver names a health check instead:
// a poll that shows the service is still up.

// MinExpectEvery is the shortest expect_every a driver may declare. The server
// looks every 15 seconds at a time it writes at most every 5, so it could not
// tell a shorter quiet from its own delay.
const MinExpectEvery = 30 * time.Second

// HealthCheck names the poll that shows a service which pushes only on change
// is still up.
type HealthCheck struct {
	// Poll is the name of one of the driver's polls.
	Poll string `json:"poll"`
	// Every is the time between checks, the same as the poll's schedule.
	Every string `json:"every"`
}

// PushedOnly reports whether the driver only receives what its service
// pushes: no transport, polls, listeners or commands.
func (s *Spec) PushedOnly() bool {
	return s.Transport == "" && len(s.Polls) == 0 && len(s.Listeners) == 0 && len(s.Commands) == 0
}

// ExpectEvery is how often something must arrive from the service: the
// shortest expect_every its provides declare, zero when none does.
func (s *Spec) ExpectEvery() time.Duration {
	var least time.Duration
	for _, p := range s.Provides {
		if d, err := time.ParseDuration(p.ExpectEvery); err == nil && d > 0 && (least == 0 || d < least) {
			least = d
		}
	}
	return least
}

// validatePushedOnly refuses, on a driver that only receives pushes, each
// field that needs an endpoint, then holds its relationships to the catalog.
func (s *Spec) validatePushedOnly(cat Catalog) error {
	for _, f := range []struct {
		name string
		set  bool
	}{
		{"inputs", len(s.Inputs) > 0},
		{"a session", s.Session != nil},
		{"a ladder", s.Ladder != nil},
		{"a collector", s.Collector != ""},
		{"an unmatched policy", s.Unmatched != ""},
		{"stars", len(s.Stars) > 0},
		{"identity", len(s.Identity) > 0},
		{"a health_check", s.HealthCheck != nil},
	} {
		if f.set {
			return fmt.Errorf("driver: spec declares %s but names no transport: a driver that only receives pushes has no endpoint to use it on, so name a transport or drop it", f.name)
		}
	}
	return s.validateRelationships(cat)
}

// validateHealthCheck holds a health check to a poll the driver declares, on
// that poll's own schedule.
func (s *Spec) validateHealthCheck() error {
	hc := s.HealthCheck
	if hc == nil {
		return nil
	}
	if hc.Poll == "" {
		return fmt.Errorf("driver: health_check names no poll")
	}
	i := slices.IndexFunc(s.Polls, func(p Poll) bool { return p.Name == hc.Poll })
	if i < 0 {
		return fmt.Errorf("driver: health_check names poll %q, which the driver does not declare", hc.Poll)
	}
	d, err := time.ParseDuration(hc.Every)
	if err != nil || d <= 0 {
		return fmt.Errorf("driver: health_check every %q is not a duration above zero", hc.Every)
	}
	if at := s.Polls[i].Schedule; d != at.Interval() {
		return fmt.Errorf("driver: health_check every %q differs from poll %q's schedule of %s: say the same time in both", hc.Every, hc.Poll, at.Every)
	}
	return nil
}

// RecordDue is how long a record of one key may go unreported before it is
// missing (#3633): the record_every of the manages entry that names the key,
// for the kind of subject it is about (system or component; empty for either).
type RecordDue struct {
	Key, For string
	Every    time.Duration
}

// RecordDues is each manages entry's record_every, in the spec's order. An
// entry with no record_every, or one that does not parse, has none, and
// its records never go missing for want of a report. Pure.
func (s *Spec) RecordDues() []RecordDue {
	var out []RecordDue
	for _, p := range s.Provides {
		if p.Type != relationship.TypeManages || p.RecordKey == nil {
			continue
		}
		if d, err := time.ParseDuration(p.RecordEvery); err == nil && d > 0 {
			out = append(out, RecordDue{Key: p.RecordKey.Key, For: p.For, Every: d})
		}
	}
	return out
}
