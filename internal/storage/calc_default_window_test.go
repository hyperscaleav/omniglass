package storage_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// bindWindow binds the default window variable on an owner (platform when
// owner is nil) and returns its id.
func (r *evalRig) bindWindow(kind string, owner *string, value string) string {
	r.t.Helper()
	v, err := r.gw.CreateVariable(r.ctx, "", storage.VariableSpec{Name: rules.DefaultWindowVariable, ValueType: "json",
		OwnerKind: kind, OwnerName: owner, Value: json.RawMessage(value)}, r.all)
	if err != nil {
		r.t.Fatalf("bind %s %s: %v", kind, value, err)
	}
	return v.ID
}

func (r *evalRig) rebindWindow(id, value string) error {
	_, err := r.gw.UpdateVariable(r.ctx, "", id, storage.VariablePatch{Value: json.RawMessage(value)}, r.all, r.all, true)
	return err
}

func (r *evalRig) span(rule, comp string) (time.Time, time.Time) {
	r.t.Helper()
	s := r.foldState(rule, comp)
	if s.start == nil || s.end == nil {
		r.t.Fatalf("%s on %s recorded no span: %+v", rule, comp, s)
	}
	return *s.start, *s.end
}

// TestCalcDefaultWindowReadsThePlatform proves an input naming window default
// reads the platform's default window, and the state records that window's
// span (#3172). Changing the default re-marks the rule, and its next
// computation reads the new window; deleting it re-marks again and the rule
// reads the built-in fallback, the last 30 days.
func TestCalcDefaultWindowReadsThePlatform(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	yesterday := today.Add(-24 * time.Hour)
	r.statusAt(r.comp, "down", yesterday.Add(-time.Hour))
	r.statusAt(r.comp, "healthy", yesterday.Add(6*time.Hour))
	r.statusAt(r.comp, "down", yesterday.Add(18*time.Hour))
	id := r.bindWindow("platform", nil, `{"window": "previous(day)"}`)
	rule, err := r.create(foldSpec("avail-default", " default ", "avail"))
	if err != nil {
		t.Fatal(err)
	}
	if in := rule.Inputs[0]; in.WindowExpr != "default" || in.Zone != "" {
		t.Fatalf("stored input %+v, want window default, no zone", in)
	}
	r.drain()
	if start, end := r.span("avail-default", r.comp); !start.Equal(yesterday) || !end.Equal(today) {
		t.Fatalf("span %v to %v, want yesterday: the platform default", start, end)
	}
	if s := r.foldState("avail-default", r.comp); !nearShare(s.value, 0.5) {
		t.Fatalf("share %v, want 0.5 over yesterday", s.value)
	}

	// Changing the default re-marks the rule; its next computation reads
	// today.
	if n := r.pending(); n != 0 {
		t.Fatalf("%d marks before the change, want none", n)
	}
	if err := r.rebindWindow(id, `{"window": "day", "zone": "UTC"}`); err != nil {
		t.Fatal(err)
	}
	if n := r.pending(); n != 1 {
		t.Fatalf("%d marks after the default changed, want the rule's owner", n)
	}
	r.drain()
	if start, end := r.span("avail-default", r.comp); !start.Equal(today) || !end.Equal(today.Add(24*time.Hour)) {
		t.Fatalf("span %v to %v after the change, want today", start, end)
	}

	// Deleting the default re-marks, and the rule reads the last 30 days.
	if err := r.gw.DeleteVariable(r.ctx, "", id, r.all, r.all, true); err != nil {
		t.Fatal(err)
	}
	if n := r.pending(); n != 1 {
		t.Fatalf("%d marks after the default was deleted, want the rule's owner", n)
	}
	r.drain()
	start, end := r.span("avail-default", r.comp)
	if d := end.Sub(start); d != 30*24*time.Hour || time.Since(end) > time.Minute {
		t.Fatalf("span %v to %v with no default bound, want the last 30 days", start, end)
	}
}

// TestCalcDefaultWindowFallback proves a rule naming the default with no
// default bound anywhere reads the last 30 days (#3172).
func TestCalcDefaultWindowFallback(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	r.statusAt(r.comp, "healthy", time.Now().Add(-time.Hour))
	if _, err := r.create(foldSpec("avail-fallback", "default", "avail")); err != nil {
		t.Fatal(err)
	}
	r.drain()
	start, end := r.span("avail-fallback", r.comp)
	if d := end.Sub(start); d != 30*24*time.Hour || time.Since(end) > time.Minute {
		t.Fatalf("span %v to %v, want the last 30 days", start, end)
	}
	if w, z, from, err := r.gw.ExportDefaultWindowOf(r.ctx, "", ""); err != nil || w != "last_30d" || z != "" ||
		!strings.Contains(from, "built-in fallback") {
		t.Fatalf("platform default %q %q from %q, %v; want the fallback", w, z, from, err)
	}
}

// TestCalcDefaultWindowShadows proves the default resolves for the rule's
// owner through the variable cascade (#3172): a system the component is a
// primary member of shadows the platform, and the component's own binding
// shadows the system's. Binding each re-marks the rule. A system owner
// resolves down its own cascade: its own binding, else its location's, else
// the platform's.
func TestCalcDefaultWindowShadows(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	mustLoc(t, r.gw, "dw-campus", "campus", nil)
	if _, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "dw-sys", LocationName: strptr("dw-campus")}, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	comp, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "dw-codec", SystemName: strptr("dw-sys")},
		r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	r.statusAt(comp.ID, "healthy", time.Now().Add(-48*time.Hour))
	r.bindWindow("platform", nil, `{"window": "previous(day)"}`)
	spec := foldSpec("avail-shadow", "default", "avail")
	spec.Selector = storage.CalcRuleSelector{Components: []string{comp.ID}}
	if _, err := r.create(spec); err != nil {
		t.Fatal(err)
	}
	r.drain()
	today := time.Now().UTC().Truncate(24 * time.Hour)
	if start, _ := r.span("avail-shadow", comp.ID); !start.Equal(today.Add(-24 * time.Hour)) {
		t.Fatalf("span from %v, want yesterday: the platform's", start)
	}

	// The system shadows the platform: a week in Denver.
	r.bindWindow("system", strptr("dw-sys"), `{"window": "week", "zone": "America/Denver"}`)
	if n := r.pending(); n != 1 {
		t.Fatalf("%d marks after the system bound its default, want the rule's owner", n)
	}
	r.drain()
	denver, _ := time.LoadLocation("America/Denver")
	start, end := r.span("avail-shadow", comp.ID)
	if local := start.In(denver); local.Weekday() != time.Monday || local.Hour() != 0 || end.Sub(start) < 167*time.Hour {
		t.Fatalf("span %v to %v, want this week from Monday in Denver: the system's", start.In(denver), end.In(denver))
	}

	// The component shadows the system.
	r.bindWindow("component", strptr("dw-codec"), `{"window": "last_6h"}`)
	r.drain()
	if start, end := r.span("avail-shadow", comp.ID); end.Sub(start) != 6*time.Hour {
		t.Fatalf("span %v to %v, want the last 6 hours: the component's", start, end)
	}

	// A system owner resolves down its own cascade.
	gw := r.gw
	sys, err := r.gw.GetSystem(r.ctx, "dw-sys", r.all)
	if err != nil {
		t.Fatal(err)
	}
	if w, z, from, err := gw.ExportDefaultWindowOf(r.ctx, rules.OwnerSystem, sys.ID); err != nil || w != "week" || z != "America/Denver" ||
		!strings.Contains(from, "system dw-sys") {
		t.Fatalf("system default %q %q from %q, %v; want its own week in Denver", w, z, from, err)
	}
	r.bindWindow("location", strptr("dw-campus"), `{"window": "month", "zone": "Europe/Paris"}`)
	list, err := r.gw.ListVariables(r.ctx, r.all)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range list {
		if v.OwnerKind == "system" && v.Name == rules.DefaultWindowVariable {
			if err := r.gw.DeleteVariable(r.ctx, "", v.ID, r.all, r.all, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	if w, z, _, err := gw.ExportDefaultWindowOf(r.ctx, rules.OwnerSystem, sys.ID); err != nil || w != "month" || z != "Europe/Paris" {
		t.Fatalf("system default %q %q, %v; want its location's month in Paris", w, z, err)
	}
}

// TestCalcDefaultWindowRefusals proves a calc-window that is not a default
// window is refused at the variable write (#3172): not json, not a window, an
// unknown zone, on create and on update. A zone beside default is refused on
// the input. The tier refusal checks the default: a rule naming the default
// is refused when the platform's window reaches past its fold's tier, a
// platform default that a rule reading it could not read is refused at the
// variable write, and a shadowing binding past the tier (which the platform
// check never sees) is recorded as the rule's error on that owner.
func TestCalcDefaultWindowRefusals(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	for name, tc := range map[string]struct{ valueType, value, says string }{
		"not json":       {"string", `"month"`, "a json value"},
		"not a window":   {"json", `{"window": "fortnight"}`, "a window is"},
		"unknown zone":   {"json", `{"window": "month", "zone": "Mars/Base"}`, "IANA"},
		"a bare string":  {"json", `"month"`, "a default window is a json object"},
		"misspelt field": {"json", `{"window": "month", "zon": "UTC"}`, "unknown field"},
	} {
		_, err := r.gw.CreateVariable(r.ctx, "", storage.VariableSpec{Name: rules.DefaultWindowVariable, ValueType: tc.valueType,
			OwnerKind: "platform", Value: json.RawMessage(tc.value)}, r.all)
		if !errors.Is(err, storage.ErrVariableValueInvalid) || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %v, want a value refusal saying %q", name, err, tc.says)
		}
	}
	id := r.bindWindow("platform", nil, `{"window": "month"}`)
	if err := r.rebindWindow(id, `{"window": "fortnight"}`); !errors.Is(err, storage.ErrVariableValueInvalid) {
		t.Errorf("update to fortnight: %v, want a value refusal", err)
	}

	zoned := foldSpec("avail-zoned", "default", "avail")
	zoned.Inputs[0].Zone = "America/Denver"
	var ce *rules.CalcError
	if _, err := r.create(zoned); !errors.As(err, &ce) || ce.Field != "inputs[0].zone" {
		t.Errorf("zone beside default: %v, want a refusal on inputs[0].zone", err)
	}

	// The rule write checks the platform's window against the fold's tier
	// (property transitions, kept 90 days).
	if err := r.rebindWindow(id, `{"window": "year"}`); err != nil {
		t.Fatal(err)
	}
	_, err := r.create(foldSpec("avail-default", "default", "avail"))
	if !errors.As(err, &ce) || ce.Field != "inputs[0].window" ||
		!strings.Contains(err.Error(), "time_in_state over year reaches 367 days; property transitions are kept 90 days (retention.property_days); the window is the default, from the platform's calc-window") {
		t.Fatalf("default as a year: %v, want a tier refusal naming the default", err)
	}
	if err := r.rebindWindow(id, `{"window": "month"}`); err != nil {
		t.Fatal(err)
	}
	r.statusAt(r.comp, "healthy", time.Now().Add(-time.Hour))
	if _, err := r.create(foldSpec("avail-default", "default", "avail")); err != nil {
		t.Fatal(err)
	}
	// A platform default the rule could not read is refused at its write.
	if err := r.rebindWindow(id, `{"window": "previous(quarter)"}`); !errors.Is(err, storage.ErrVariableValueInvalid) ||
		!strings.Contains(err.Error(), "calc rule avail-default reads the default window") {
		t.Fatalf("platform default past the tier: %v, want a refusal naming the rule", err)
	}
	// A component binding past the tier is admitted, and the rule's state
	// on that owner says why it did not compute.
	r.drain()
	r.bindWindow("component", strptr("calc-target"), `{"window": "year"}`)
	r.drain()
	var msg string
	if err := r.conn.QueryRow(r.ctx, `select s.error from calc_rule_state s join calc_rule c on c.id = s.rule_id
		where c.name = 'avail-default' and s.component_id = $1`, r.comp).Scan(&msg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "the window is the default, from the component calc-target's calc-window") || !strings.Contains(msg, "reaches 367 days") {
		t.Fatalf("state error %q, want the shadowing window's tier named", msg)
	}
}

// TestDefaultWindowWriteTakesTheRuleBeforeItsMarks pins the lock order of a
// default window write (#3172, fk-check-joins-lock-cycle): it takes each
// rule reading the default FOR SHARE before touching a mark, as a rule
// write takes its row before its marks. With a rule write holding the rule
// FOR UPDATE, the variable write waits on the rule holding no mark, so the
// rule write's reset of its marks does not wait on it, and both commit.
func TestDefaultWindowWriteTakesTheRuleBeforeItsMarks(t *testing.T) {
	t.Parallel()
	r := newFoldRig(t)
	r.statusAt(r.comp, "healthy", time.Now().Add(-time.Hour))
	id := r.bindWindow("platform", nil, `{"window": "month"}`)
	if _, err := r.create(foldSpec("avail-locks", "default", "avail")); err != nil {
		t.Fatal(err)
	}
	r.drain()
	r.statusAt(r.comp, "down", time.Now())
	if n := r.pending(); n != 1 {
		t.Fatalf("%d marks, want the owner marked by its sample", n)
	}
	edit, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = edit.Rollback(r.ctx) }()
	if _, err := edit.Exec(r.ctx, `select id from calc_rule where name = 'avail-locks' for update`); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() { written <- r.rebindWindow(id, `{"window": "week"}`) }()
	waitForLockWait(t, r.ctx, r.dsn, "select c.id, c.name")
	if _, err := edit.Exec(r.ctx, `set local lock_timeout = '3s'`); err != nil {
		t.Fatal(err)
	}
	if _, err := edit.Exec(r.ctx, `delete from calc_pending where rule_id = (select id from calc_rule where name = 'avail-locks')`); err != nil {
		t.Fatalf("the rule write's reset waited on the variable write: %v", err)
	}
	if err := edit.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-written; err != nil {
		t.Fatalf("the variable write: %v", err)
	}
	if n := r.pending(); n != 1 {
		t.Fatalf("%d marks after both writes, want the owner re-marked by the default's change", n)
	}
}
