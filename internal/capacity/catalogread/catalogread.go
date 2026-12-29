// Package catalogread turns a catalog's rules and drivers into the terms of
// the capacity estimator's catalog snapshot (#3619). The lab reads its
// catalog from the files it seeds from and an install reads its own from the
// database; both read each rule and driver through these functions, so the
// two snapshots of one catalog have one structure. Nothing here reads a rate
// an install does not hold: a driver's poll schedule is read by the lab
// alone.
//
// Pure: no I/O, no clock.
package catalogread

import (
	"regexp"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// PolledKey is one key a driver's polls report and how many samples a second
// they take of it.
type PolledKey struct {
	Key         string
	SamplesPerS float64
}

// PolledKeys are the keys polls report, each a sample per poll, in the order
// first reported; a key two polls report sums. A poll with no interval
// reports nothing, an emit that is an event or a log line is not a key, and
// a static instance, name[instance], is its key.
func PolledKeys(polls []driver.Poll) []PolledKey {
	by := map[string]float64{}
	var order []string
	for _, p := range polls {
		every := p.Schedule.Interval().Seconds()
		if every <= 0 {
			continue
		}
		for _, e := range p.Emits {
			if e.Name == "" || e.Log != nil || e.Message != nil {
				continue
			}
			k, _, _ := strings.Cut(e.Name, "[")
			if _, ok := by[k]; !ok {
				order = append(order, k)
			}
			by[k] += 1 / every
		}
	}
	out := make([]PolledKey, 0, len(order))
	for _, k := range order {
		out = append(out, PolledKey{Key: k, SamplesPerS: by[k]})
	}
	return out
}

// Lane is a key's lane: a metric's when it is a metric and not a property,
// else a property's.
func Lane(isProperty, isMetric bool) string {
	if !isProperty && isMetric {
		return capacity.LaneMetric
	}
	return capacity.LaneProperty
}

// readsMore finds a criteria reading more of a sample than its value: its
// instance, key, source or component, which a fault of the value alone does
// not decide.
var readsMore = regexp.MustCompile(`\b(instance|component|source|key)\b`)

// ComponentRuleText is a component event rule as its catalog holds it.
type ComponentRuleText struct {
	Name, Key   string
	Fire, Clear string
	// FireSustainS and ClearSustainS are its sustains in seconds.
	FireSustainS, ClearSustainS float64
	// Windowed is true when it reads its series over a window.
	Windowed bool
	// Effect is the health its severity's alarm moves a component to, empty
	// for none.
	Effect string
}

// ComponentRule is a component event rule in the snapshot's terms. It reads
// time when it reads a window or a variable, and fires on a fault of its key
// when it reads the value alone.
func ComponentRule(r ComponentRuleText) capacity.SnapshotComponentRule {
	fire := rules.Criteria{Expr: r.Fire}
	var clear *rules.Criteria
	if r.Clear != "" {
		clear = &rules.Criteria{Expr: r.Clear}
	}
	vars, _ := rules.CriteriaVariableReads(fire, clear)
	readsTime := r.Windowed || len(vars) > 0
	return capacity.SnapshotComponentRule{
		Name: r.Name, Key: r.Key,
		FireSustainS: r.FireSustainS, ClearSustainS: r.ClearSustainS,
		ReadsTime: readsTime,
		Fires:     !readsTime && !readsMore.MatchString(r.Fire+" "+r.Clear),
		Effect:    r.Effect,
	}
}

// platformEffect finds the effect a platform rule fires on: a component's
// (not a service's) alarm of that effect.
var platformEffect = regexp.MustCompile(`\.product_kind != "service" && \.alarm_effect == "(\w+)"`)

// PlatformRule is one of the platform's system rules: the effect of the
// components' alarms it fires on, none for one that reads no component's.
func PlatformRule(name, fire string) capacity.SnapshotPlatformRule {
	pr := capacity.SnapshotPlatformRule{Name: name}
	if m := platformEffect.FindStringSubmatch(fire); m != nil {
		pr.Alarm = m[1]
	}
	return pr
}

// pictureKeys are the keys of a no-picture rule: one slot's power, input and
// signal. The bench moves them as one (its stream's no-picture unit).
var pictureKeys = []string{"power-state", "signal-state", "video-input"}

// StandardRule is a standard's own rule in the snapshot's terms, its reads
// compiled against spec. A rule of the no-picture shape on a slot that
// expects an input (expected names a slot's expected input, "" for none)
// fires, its keys moving together; its fault is the caller's to set.
func StandardRule(spec rules.StandardEnvSpec, name, fire, clear string, fireSustainS, clearSustainS float64, expected func(slot string) string) (capacity.SnapshotSystemRule, error) {
	ev, err := rules.CompileStandard(spec, fire, clear)
	if err != nil {
		return capacity.SnapshotSystemRule{}, err
	}
	sr := capacity.SnapshotSystemRule{Name: name, FireSustainS: fireSustainS, ClearSustainS: clearSustainS}
	slots, keys := map[string]bool{}, []string{}
	for _, rd := range ev.Reads() {
		sr.Reads = append(sr.Reads, capacity.CatalogRead{Slot: rd.Slot, Key: rd.Key})
		slots[rd.Slot] = true
		keys = append(keys, rd.Key)
	}
	slices.Sort(keys)
	if len(slots) == 1 && slices.Equal(keys, pictureKeys) && expected(sr.Reads[0].Slot) != "" {
		sr.Fires, sr.Together = true, true
	}
	return sr, nil
}

// IsPictureKey is true for a key a no-picture rule reads.
func IsPictureKey(key string) bool { return slices.Contains(pictureKeys, key) }
