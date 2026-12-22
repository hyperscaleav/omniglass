package settings

import (
	"strings"
	"testing"
)

// TestPlanLimitIsEmptyByDefault: a fresh install carries no capacity default,
// so nothing is refused for capacity until an admin sets the limit.
func TestPlanLimitIsEmptyByDefault(t *testing.T) {
	if _, ok := Defaults()["capacity"]; ok {
		t.Errorf("capacity has a default layer: %v", Defaults()["capacity"])
	}
	s, err := Typed(Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Capacity.PlanLimit.MaxUtilization) != 0 || s.Capacity.PlanLimit.MaxSystems != 0 {
		t.Errorf("plan limit = %+v, want empty", s.Capacity.PlanLimit)
	}
}

func TestPlanLimitValidatesAndReadsTyped(t *testing.T) {
	good := map[string]any{"plan_limit": map[string]any{"max_systems": float64(500), "max_utilization": map[string]any{"ingest": 0.9, "database_pool": 0.85}}}
	if err := Validate("capacity", good); err != nil {
		t.Fatalf("a plan limit is refused: %v", err)
	}
	s, err := Typed(Doc{"capacity": good})
	if err != nil {
		t.Fatal(err)
	}
	if pl := s.Capacity.PlanLimit; pl.MaxSystems != 500 || pl.MaxUtilization["ingest"] != 0.9 || pl.MaxUtilization["database_pool"] != 0.85 {
		t.Errorf("typed plan limit = %+v", pl)
	}
	bad := []struct {
		name  string
		patch map[string]any
		want  string
	}{
		{"unknown queue", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"disk": 0.5}}}, "disk"},
		{"zero utilization", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"ingest": float64(0)}}}, "ingest"},
		{"zero systems", map[string]any{"plan_limit": map[string]any{"max_systems": float64(0)}}, "max_systems"},
		{"unknown key", map[string]any{"plan_limit": map[string]any{"max_pigs": float64(3)}}, ""},
	}
	for _, c := range bad {
		err := Validate("capacity", c.patch)
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q does not name %q", c.name, err, c.want)
		}
	}
}

// The outbox has no forecast yet (#3411), so a ceiling on it would refuse
// nothing; the setting refuses it instead of accepting a limit that never acts.
func TestPlanLimitRefusesTheOutbox(t *testing.T) {
	err := Validate("capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"outbox": 0.9}}})
	if err == nil || !strings.Contains(err.Error(), "outbox") {
		t.Fatalf("an outbox ceiling error = %v, want one naming outbox", err)
	}
}

// Server CPU is not a measured queue, so the settings page lists it as refused,
// not accepted; this holds the page to what the setting does.
func TestPlanLimitRefusesServerCPU(t *testing.T) {
	err := Validate("capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"server_cpu": 0.9}}})
	if err == nil || !strings.Contains(err.Error(), "server_cpu") {
		t.Fatalf("a server_cpu ceiling error = %v, want one naming server_cpu", err)
	}
}
