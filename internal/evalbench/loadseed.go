package evalbench

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The rows a load profile seeds beside the fleet (#3391), each through the
// gateway as an operator writes them: copies of the rules already bound
// (rules per key, system rules), windowed calc rules (window share) and the
// event type the event lines land under. Every name starts loadPrefix, so a
// copy is never taken for a rule the bench drives by name, and each seed is
// idempotent.

// loadPrefix names every rule a profile seeds.
const loadPrefix = "loadbench-"

// seedProfile seeds p's rows into the fleet at dsn.
func seedProfile(ctx context.Context, dsn string, p LoadProfile) error {
	gw, err := storage.NewPG(ctx, dsn, secretOption())
	if err != nil {
		return err
	}
	defer gw.Close()
	if err := copyEventRules(ctx, gw, p.RulesPerKey); err != nil {
		return err
	}
	if err := copyPeakCalcRules(ctx, gw, dsn, p.RulesPerKey); err != nil {
		return err
	}
	if err := seedShareWindowRules(ctx, gw, dsn, p.WindowShare); err != nil {
		return err
	}
	if p.WindowShare > 0 {
		// The two window classes' own rules come with the dial (#3454).
		if err := seedWindowCalcRules(ctx, gw, dsn); err != nil {
			return err
		}
	}
	if err := copySystemRules(ctx, gw, p.SystemRules); err != nil {
		return err
	}
	if p.EventsPerMinute > 0 {
		if _, err := gw.CreateEventType(ctx, "", storage.EventTypeSpec{Name: eventKey, Label: "Eval bench event line",
			Description: "An event line the eval bench lands to price the events lane; no rule reads it."}); err != nil && !errors.Is(err, storage.ErrEventTypeExists) {
			return fmt.Errorf("evalbench: event type %s: %w", eventKey, err)
		}
	}
	return nil
}

// copyEventRules binds k-1 copies of every enabled, bound component event
// rule at each of its bindings: rules per key k. A copy reads the key its
// rule reads with the same criteria, sustains and overrides, so it fires and
// clears with it.
func copyEventRules(ctx context.Context, gw *storage.PG, k int) error {
	if k < 2 {
		return nil
	}
	all := scope.Set{All: true}
	rs, err := gw.ListEventRules(ctx, all)
	if err != nil {
		return fmt.Errorf("evalbench: list the event rules: %w", err)
	}
	for _, r := range rs {
		if !r.Enabled || strings.HasPrefix(r.Name, loadPrefix) {
			continue
		}
		bs, err := gw.ListEventRuleBindings(ctx, r.Name, all)
		if err != nil {
			return fmt.Errorf("evalbench: list the bindings of %s: %w", r.Name, err)
		}
		if len(bs) == 0 {
			continue
		}
		for i := 2; i <= k; i++ {
			name := fmt.Sprintf("%s%s-x%d", loadPrefix, r.Name, i)
			clear := r.ClearCriteria
			if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: name, Label: r.Label + fmt.Sprintf(" (eval bench copy %d)", i),
				Description: r.Description, SampleKey: r.SampleKey, Fire: r.FireCriteria, Clear: clear,
				FireSustain: r.FireSustain, ClearSustain: r.ClearSustain, SampleWindow: r.SampleWindow, Severity: r.Severity,
				Message: r.Message, FireEventType: r.FireEventType, ClearEventType: r.ClearEventType, VariableRead: all}, all); err != nil &&
				!errors.Is(err, storage.ErrEventRuleExists) {
				return fmt.Errorf("evalbench: copy event rule %s: %w", r.Name, err)
			}
			for _, b := range bs {
				// The product by its id: a bare name resolves along the search
				// path, which a lab's local product may not be on.
				spec := storage.EventRuleBindingSpec{Product: b.ProductID, Component: b.Component, Transport: b.Transport, Overrides: b.Overrides, VariableRead: all}
				if b.Component != "" || b.Transport != "" {
					spec.Product = ""
				}
				if _, err := gw.CreateEventRuleBinding(ctx, "", name, spec, all, all); err != nil &&
					!errors.Is(err, storage.ErrEventRuleBindingExists) {
					return fmt.Errorf("evalbench: bind %s as %s binds it: %w", name, r.Name, err)
				}
			}
		}
	}
	return nil
}

// copyPeakCalcRules adds k-1 more peak rules on each key the bench's own
// peak calc rule reads: rules per key k.
func copyPeakCalcRules(ctx context.Context, gw *storage.PG, dsn string, k int) error {
	if k < 2 {
		return nil
	}
	keys, err := metricRuleKeys(ctx, dsn)
	if err != nil {
		return err
	}
	for _, kp := range keys {
		for i := 2; i <= k; i++ {
			name := fmt.Sprintf("%s%s-peak-x%d", loadPrefix, kp.key, i)
			if err := seedComponentCalc(ctx, gw, kp, name, fmt.Sprintf("Peak %s, copy %d (eval bench)", kp.key, i),
				"A copy of the eval bench's peak rule, for the load profile's rules per key.", "max(x)", 0); err != nil {
				return err
			}
		}
	}
	return nil
}

// shareWindow is the window a window share's rules read.
const shareWindow = 5 * time.Minute

// windowShareKeys is how many of n keys a window share takes: the share,
// rounded to the nearest key.
func windowShareKeys(n int, share float64) int {
	return min(n, int(math.Round(float64(n)*share)))
}

// seedShareWindowRules gives the first share of the bench's calc rule keys a
// rule averaging the key over shareWindow, beside its peak rule.
func seedShareWindowRules(ctx context.Context, gw *storage.PG, dsn string, share float64) error {
	if share <= 0 {
		return nil
	}
	keys, err := metricRuleKeys(ctx, dsn)
	if err != nil {
		return err
	}
	for _, kp := range keys[:windowShareKeys(len(keys), share)] {
		name := loadPrefix + kp.key + "-avg-5m"
		if err := seedComponentCalc(ctx, gw, kp, name, "Average "+kp.key+" over 5m (eval bench window share)",
			"The load profile's windowed rule: the average of "+kp.key+" over five minutes.", "avg(x)", int(shareWindow/time.Second)); err != nil {
			return err
		}
	}
	return nil
}

// copySystemRules gives each system n more system event rules: on each
// standard, copies of the rules bound to it in turn (the first, the second,
// ..., back to the first), each copy bound to the standard. A copy reads the
// slots its rule reads with the same criteria, so it fires and clears with
// it.
func copySystemRules(ctx context.Context, gw *storage.PG, n int) error {
	if n < 1 {
		return nil
	}
	all := scope.Set{All: true}
	rs, err := gw.ListSystemEventRules(ctx, all)
	if err != nil {
		return fmt.Errorf("evalbench: list the system event rules: %w", err)
	}
	byStandard := map[string][]storage.SystemEventRule{}
	var standards []string
	for _, r := range rs {
		if !r.Enabled || strings.HasPrefix(r.Name, loadPrefix) {
			continue
		}
		bs, err := gw.ListSystemEventRuleBindings(ctx, r.Name, all)
		if err != nil {
			return fmt.Errorf("evalbench: list the bindings of %s: %w", r.Name, err)
		}
		for _, b := range bs {
			if b.StandardID == "" {
				continue
			}
			if _, ok := byStandard[b.StandardID]; !ok {
				standards = append(standards, b.StandardID)
			}
			byStandard[b.StandardID] = append(byStandard[b.StandardID], r)
		}
	}
	slices.Sort(standards)
	for _, st := range standards {
		own := byStandard[st]
		slices.SortFunc(own, func(a, b storage.SystemEventRule) int { return strings.Compare(a.Name, b.Name) })
		for j := range n {
			r := own[j%len(own)]
			name := fmt.Sprintf("%ssys%d-%s", loadPrefix, j+1, r.Name)
			label := fmt.Sprintf("%s (eval bench copy %d)", r.Label, j+1)
			spec := storage.SystemEventRuleSpec{Name: name, Label: &label, Description: &r.Description, FireCriteria: &r.FireCriteria,
				FireSustain: &r.FireSustain, ClearSustain: &r.ClearSustain, Severity: &r.Severity, FireEventType: &r.FireEventType,
				ClearEventType: &r.ClearEventType, Message: &r.Message,
				VariableRead: all, ComponentRead: all, SystemRead: all, SystemUpdate: all}
			if r.ClearCriteria != "" {
				spec.ClearCriteria = &r.ClearCriteria
			}
			if _, err := gw.CreateSystemEventRule(ctx, "", spec, all); err != nil && !errors.Is(err, storage.ErrSystemEventRuleExists) {
				return fmt.Errorf("evalbench: copy system event rule %s: %w", r.Name, err)
			}
			if _, err := gw.CreateSystemEventRuleBinding(ctx, "", name, storage.SystemEventRuleBindingSpec{Standard: st, VariableRead: all}, all, all, all); err != nil &&
				!errors.Is(err, storage.ErrSystemEventRuleBindingExists) {
				return fmt.Errorf("evalbench: bind %s to standard %s: %w", name, st, err)
			}
		}
	}
	return nil
}
