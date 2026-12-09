package capacity

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
)

func costsOn(hosts ...HostClass) SizingCosts {
	var c SizingCosts
	for i, h := range hosts {
		c.Operations = append(c.Operations, OperationCost{Kind: "k", State: Calibrated, Host: h})
		if i == 0 {
			// A missing row names no measured host.
			c.Operations = append(c.Operations, OperationCost{Kind: "m", State: Missing, Host: HostClass{Name: "unmeasured"}})
		}
		c.Entities = append(c.Entities, EntityCost{Entity: "e", State: Calibrated, Host: h})
	}
	return c
}

// TestCostHostsNamesEachMeasuredClassAndWhetherItIsThisHost: a cost
// measured on one machine stands on another (a cost per operation hardly
// moves with the core count), so the model reads it and says which machine
// it came from, and whether that is this host's class.
func TestCostHostsNamesEachMeasuredClassAndWhetherItIsThisHost(t *testing.T) {
	big := HostClass{Name: "8 cores, 16 GiB", Cores: 8, RAMBytes: 16 << 30}
	small := HostClass{Name: "8 cores, 8 GiB", Cores: 8, RAMBytes: 8 << 30}
	costs := costsOn(big, small, big)

	lab := HostClass{Cores: 4, RAMBytes: 8 << 30}
	got := CostHosts(costs, lab)
	if len(got) != 2 || got[0].Class.Name != big.Name || got[1].Class.Name != small.Name {
		t.Fatalf("hosts = %+v, want the two measured classes once each, in table order", got)
	}
	if got[0].SameAsThisHost || got[1].SameAsThisHost {
		t.Errorf("a 4 core host is the same class as %+v", got)
	}

	// Memory the kernel keeps back still reads as the same class.
	same := CostHosts(costs, HostClass{Cores: 8, RAMBytes: 16<<30 - 300<<20})
	if !same[0].SameAsThisHost || same[1].SameAsThisHost {
		t.Errorf("an 8 core, 15.7 GiB host: %+v, want only the 16 GiB class the same", same)
	}

	// A host that is not known is the same as none.
	for _, h := range CostHosts(costs, HostClass{}) {
		if h.SameAsThisHost {
			t.Errorf("an unknown host matched %+v", h)
		}
	}
	if len(CostHosts(SizingCosts{}, lab)) != 0 {
		t.Error("an empty table names a host")
	}
}

// TestShippedTableCountsTheEvaluationKeyEntry: the shipped table names the
// evaluation key's memory evaluation_key_map_entry; the model reads it as the
// evaluation key, not as a figure it has no count for.
func TestShippedTableCountsTheEvaluationKeyEntry(t *testing.T) {
	f, err := ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		t.Fatal(err)
	}
	fc := Model(vol(100, 10, 12), SizingFromFile(f), deployment(), nil)
	if slices.Contains(fc.NotYetCalibrated, "server:ram:evaluation_key_map_entry") {
		t.Errorf("not yet calibrated = %v, want the evaluation key entry counted", fc.NotYetCalibrated)
	}
	if hosts := CostHosts(SizingFromFile(f), HostClass{Cores: 4, RAMBytes: 8 << 30}); len(hosts) == 0 {
		t.Error("the shipped table names no measured host")
	}
}
