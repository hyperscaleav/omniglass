package evalbench

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The load profile (#3391): how much work each system in the fleet makes.
// The capacity mode used to grow the number of systems; with a profile it
// holds the fleet still and turns up the work, one dial at a time, to find
// which kind of work runs out first. The base profile is the bench as it ran
// before the dials: a run that sets none lands the same samples and seeds the
// same rules, so it leaves the same digest.

// LoadProfile is the dials of one run.
type LoadProfile struct {
	// ChangeEvery is a unit's mean seconds between changes (the stream's
	// ChangeEvery); lower is more work.
	ChangeEvery int `json:"change_every_s"`
	// Cadence is how often each series reports, in seconds (the stream's
	// Cadence); lower is more work.
	Cadence int `json:"cadence_s"`
	// RulesPerKey multiplies the component event rules and the bench's
	// component calc rules on each key: 2 binds a copy of each beside it.
	RulesPerKey int `json:"rules_per_key"`
	// WindowShare is the share of the bench's calc rule keys that also get a
	// rule averaging the key over a window, from 0 to 1.
	WindowShare float64 `json:"window_share"`
	// SystemRules is how many extra system event rules each system gets.
	SystemRules int `json:"system_rules_per_system"`
	// EventsPerMinute is how many event lines each device lands a minute on
	// the events lane, beside its samples.
	EventsPerMinute int `json:"events_per_device_per_minute"`
	// Burst is the share of the faultable units faulted in one second,
	// halfway through the stream, from 0 to 1: the stream's burst
	// (StreamConfig.BurstShare), the one #3354's actions run sizes by count.
	Burst float64 `json:"burst_share"`
}

// The dials a capacity run can step, by the name -capacity-dial takes.
const (
	DialChangeEvery = "change_every"
	DialCadence     = "cadence"
	DialRulesPerKey = "rules_per_key"
	DialWindowShare = "window_share"
	DialSystemRules = "system_rules"
	DialEvents      = "events"
	DialBurst       = "burst"
)

// Dials are every dial, in the order the docs list them.
func Dials() []string {
	return []string{DialChangeEvery, DialCadence, DialRulesPerKey, DialWindowShare, DialSystemRules, DialEvents, DialBurst}
}

// BaseProfile is the bench as it ran before the dials: a change every ten
// minutes, a sample every 30 s, the seeded rules once, nothing else.
func BaseProfile() LoadProfile {
	return LoadProfile{ChangeEvery: 600, Cadence: 30, RulesPerKey: 1}
}

// lowerIsHeavier is whether a dial's work grows as its value falls (a
// shorter time between changes or samples).
func lowerIsHeavier(dial string) bool { return dial == DialChangeEvery || dial == DialCadence }

// Value is the dial's value in p.
func (p LoadProfile) Value(dial string) (float64, error) {
	switch dial {
	case DialChangeEvery:
		return float64(p.ChangeEvery), nil
	case DialCadence:
		return float64(p.Cadence), nil
	case DialRulesPerKey:
		return float64(p.RulesPerKey), nil
	case DialWindowShare:
		return p.WindowShare, nil
	case DialSystemRules:
		return float64(p.SystemRules), nil
	case DialEvents:
		return float64(p.EventsPerMinute), nil
	case DialBurst:
		return p.Burst, nil
	}
	return 0, fmt.Errorf("evalbench: no dial %q (want one of %s)", dial, strings.Join(Dials(), ", "))
}

// With is p with dial set to v. A whole-number dial refuses a fraction.
func (p LoadProfile) With(dial string, v float64) (LoadProfile, error) {
	whole := func() (int, error) {
		if v != float64(int(v)) {
			return 0, fmt.Errorf("evalbench: dial %s takes a whole number, not %v", dial, v)
		}
		return int(v), nil
	}
	var err error
	switch dial {
	case DialChangeEvery:
		p.ChangeEvery, err = whole()
	case DialCadence:
		p.Cadence, err = whole()
	case DialRulesPerKey:
		p.RulesPerKey, err = whole()
	case DialWindowShare:
		p.WindowShare = v
	case DialSystemRules:
		p.SystemRules, err = whole()
	case DialEvents:
		p.EventsPerMinute, err = whole()
	case DialBurst:
		p.Burst = v
	default:
		_, err = p.Value(dial)
	}
	if err != nil {
		return LoadProfile{}, err
	}
	return p, p.Validate()
}

// Validate refuses a profile no run can carry.
func (p LoadProfile) Validate() error {
	switch {
	case p.ChangeEvery < 1 || p.Cadence < 1:
		return fmt.Errorf("evalbench: profile %+v: the change and sample times are at least 1 s", p)
	case p.RulesPerKey < 1:
		return fmt.Errorf("evalbench: profile %+v: rules per key is at least 1", p)
	case p.WindowShare < 0 || p.WindowShare > 1 || p.Burst < 0 || p.Burst > 1:
		return fmt.Errorf("evalbench: profile %+v: the window and burst shares are between 0 and 1", p)
	case p.SystemRules < 0 || p.EventsPerMinute < 0:
		return fmt.Errorf("evalbench: profile %+v: extra system rules and event lines are 0 or more", p)
	}
	return nil
}

// seeds is whether the profile seeds rows the fleet does not hold already:
// more rules, or the event type its lines land under.
func (p LoadProfile) seeds() bool {
	return p.RulesPerKey > 1 || p.WindowShare > 0 || p.SystemRules > 0 || p.EventsPerMinute > 0
}

// seedTag names the rows a profile seeds, for the database that holds the
// fleet with them: only the seeding dials, so two profiles that seed the same
// rows share it.
func (p LoadProfile) seedTag() string {
	return fmt.Sprintf("k%d_w%03d_s%d_e%d", p.RulesPerKey, int(p.WindowShare*100+0.5), p.SystemRules, min(p.EventsPerMinute, 1))
}

// settle makes the profile and the stream agree: the stream's change and
// sample times fill a profile that leaves them unset, and the profile's
// otherwise; the burst halfway through the measured window, after warmup
// seconds of warm-up. Rules per key of 0 is 1.
func settle(p LoadProfile, s StreamConfig, warmup, simSeconds int) (LoadProfile, StreamConfig) {
	if p.ChangeEvery == 0 {
		p.ChangeEvery = s.ChangeEvery
	}
	if p.Cadence == 0 {
		p.Cadence = s.Cadence
	}
	p.RulesPerKey = max(p.RulesPerKey, 1)
	s.ChangeEvery, s.Cadence = p.ChangeEvery, p.Cadence
	if p.Burst > 0 {
		s.BurstUnits, s.BurstShare, s.BurstAt = 0, p.Burst, warmup+simSeconds/2
	}
	return p, s
}

// ParseDialSteps reads -capacity-dial's name=v1,v2,...: the dial and the
// values to step it through, each heavier than the one before.
func ParseDialSteps(arg string) (string, []float64, error) {
	name, list, ok := strings.Cut(arg, "=")
	name = strings.TrimSpace(name)
	if !ok || list == "" {
		return "", nil, fmt.Errorf("-capacity-dial %q: want name=v1,v2,... (a dial is one of %s)", arg, strings.Join(Dials(), ", "))
	}
	if !slices.Contains(Dials(), name) {
		return "", nil, fmt.Errorf("-capacity-dial %q: no dial %q (want one of %s)", arg, name, strings.Join(Dials(), ", "))
	}
	var vals []float64
	for _, f := range strings.Split(list, ",") {
		v, err := strconv.ParseFloat(strings.TrimSpace(f), 64)
		if err != nil {
			return "", nil, fmt.Errorf("-capacity-dial %q: %w", arg, err)
		}
		vals = append(vals, v)
	}
	return name, vals, validDialSteps(name, vals)
}

// validDialSteps refuses steps that do not each add work: rising values,
// or falling ones for the change and sample times.
func validDialSteps(dial string, vals []float64) error {
	if len(vals) == 0 {
		return fmt.Errorf("capacity: dial %s: no steps", dial)
	}
	for i := 1; i < len(vals); i++ {
		if lowerIsHeavier(dial) && vals[i] >= vals[i-1] || !lowerIsHeavier(dial) && vals[i] <= vals[i-1] {
			want := "rising"
			if lowerIsHeavier(dial) {
				want = "falling"
			}
			return fmt.Errorf("capacity: dial %s steps %v: want strictly %s values, each more work than the one before", dial, vals, want)
		}
	}
	for _, v := range vals {
		if _, err := BaseProfile().With(dial, v); err != nil {
			return err
		}
	}
	return nil
}
