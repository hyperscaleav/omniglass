package storage_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestCalcInputReadsANamedInstance proves a calc rule input that names an
// instance (#2905): the rule reads only that instance's current value, so
// another instance's sample neither feeds nor moves it; one key may be read
// at two instances; the instance is kept on the rule as written and read
// back; a held instance with no value is missing by its key and instance; and
// an input with no instance reads every instance, as before.
func TestCalcInputReadsANamedInstance(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	r.metric("room-temperature", "north", 20)
	r.metric("room-temperature", "south", 26)
	rule, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "north-temp", OwnerKind: rules.OwnerComponent,
		Inputs:    []rules.CalcInput{{Alias: "t", Key: "room-temperature", Instance: "north"}},
		Reduce:    rules.CalcReduce{Expr: "max(t)"},
		OutputKey: "avg-temp"})
	if err != nil {
		t.Fatal(err)
	}
	if in := rule.Inputs[0]; in.Instance != "north" || in.Key != "room-temperature" {
		t.Fatalf("input %+v, want room-temperature held at north", in)
	}
	if got, err := r.gw.GetCalcRule(r.ctx, rules.OwnerComponent, "north-temp"); err != nil || got.Inputs[0].Instance != "north" {
		t.Fatalf("read back %+v (%v), want the north instance kept", got, err)
	}
	r.drain()
	if got := r.calculated("avg-temp"); !slices.Equal(got, []string{"20 north-temp 1"}) {
		t.Fatalf("avg-temp rows %v, want north's 20 alone (south's 26 is another instance)", got)
	}
	r.metric("room-temperature", "south", 30)
	r.drain()
	if got := r.calculated("avg-temp"); !slices.Equal(got, []string{"20 north-temp 1"}) {
		t.Fatalf("avg-temp rows %v after south moved, want no new row", got)
	}
	r.metric("room-temperature", "north", 22)
	r.drain()
	if got := r.calculated("avg-temp"); !slices.Equal(got, []string{"20 north-temp 1", "22 north-temp 1"}) {
		t.Fatalf("avg-temp rows %v after north moved, want 22", got)
	}

	// One key at two instances is two inputs; the same instance twice is a
	// key read twice.
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "north-south", OwnerKind: rules.OwnerComponent,
		Inputs:    []rules.CalcInput{{Alias: "n", Key: "room-temperature", Instance: "north"}, {Alias: "s", Key: "room-temperature", Instance: "south"}},
		Reduce:    rules.CalcReduce{Expr: "max(s) - max(n)"},
		OutputKey: "temp-sum"}); err != nil {
		t.Fatalf("one key at two instances: %v", err)
	}
	r.drain()
	if got := r.calculated("temp-sum"); !slices.Equal(got, []string{"8 north-south 1"}) {
		t.Fatalf("temp-sum rows %v, want 8 (south 30 - north 22)", got)
	}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "twice", OwnerKind: rules.OwnerComponent,
		Inputs:    []rules.CalcInput{{Alias: "a", Key: "room-temperature", Instance: "north"}, {Alias: "b", Key: "room-temperature", Instance: "north"}},
		Reduce:    rules.CalcReduce{Expr: "max(a) + max(b)"},
		OutputKey: "temp-twice"}); err == nil || !strings.Contains(err.Error(), "read twice") {
		t.Fatalf("one key at one instance twice: %v, want it refused as read twice", err)
	}

	// A held instance with no value is missing by its key and instance.
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "east-temp", OwnerKind: rules.OwnerComponent,
		Inputs:    []rules.CalcInput{{Alias: "t", Key: "room-temperature", Instance: "east"}},
		Reduce:    rules.CalcReduce{Expr: "max(t)"},
		OutputKey: "temp-twice"}); err != nil {
		t.Fatal(err)
	}
	r.drain()
	live, err := r.gw.CalcRuleState(r.ctx, rules.OwnerComponent, "east-temp", r.all, r.all, 10)
	if err != nil || len(live.Owners) != 1 || !slices.Equal(live.Owners[0].Missing, []string{"room-temperature[east]"}) {
		t.Fatalf("east-temp state %+v (%v), want room-temperature[east] missing", live, err)
	}
	if got := r.calculated("temp-twice"); len(got) != 0 {
		t.Fatalf("temp-twice rows %v, want none (its instance has no value)", got)
	}

	// The same inputs again are no change; an input with no instance reads
	// every instance, as before.
	same := []rules.CalcInput{{Alias: "t", Key: "room-temperature", Instance: "north"}}
	if up, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "north-temp", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Inputs: &same}, r.all); err != nil || up.Version != 1 {
		t.Fatalf("the same inputs: %+v (%v), want no change (version 1)", up, err)
	}
	every := []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}
	if up, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "north-temp", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Inputs: &every}, r.all); err != nil || up.Version != 2 || up.Inputs[0].Instance != "" {
		t.Fatalf("dropping the instance: %+v (%v), want version 2 reading every instance", up, err)
	}
	r.drain()
	if got := r.calculated("avg-temp"); !slices.Equal(got, []string{"20 north-temp 1", "22 north-temp 1", "30 north-temp 2"}) {
		t.Fatalf("avg-temp rows %v with no instance held, want the max over every instance, 30", got)
	}
}

// TestCalcWindowedInputReadsANamedInstance: a windowed input that names an
// instance binds that instance's samples in the window alone.
func TestCalcWindowedInputReadsANamedInstance(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	r.metric("room-temperature", "north", 10)
	r.metric("room-temperature", "south", 50)
	r.metric("room-temperature", "north", 20)
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "north-5m", OwnerKind: rules.OwnerComponent,
		Inputs:    []rules.CalcInput{{Alias: "t", Key: "room-temperature", Window: 300, Instance: "north"}},
		Reduce:    rules.CalcReduce{Expr: "avg(t)"},
		OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if got := r.calculated("avg-temp"); !slices.Equal(got, []string{"15 north-5m 1"}) {
		t.Fatalf("avg-temp rows %v, want north's mean 15 (south's 50 is another instance)", got)
	}
}
