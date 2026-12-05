package devseed_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// The campus plants a routing fault in the lecture hall (#3213): its control
// processor holds the output feeding the confidence display, so the display's
// input and the processor's selection disagree and the hall's standard raises
// a routing alarm on the system. Every display and projector member is fed by
// a processor output, in slot order, so the rules read a route.
func TestTheCampusLectureHallRoutesAndItsRoutingFault(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedUniversity(t, 20, "campus", true, time.Time{})
	all := scope.Set{All: true}
	sys := "main-lecture-hall-1"
	slots, err := gw.EffectiveSlots(ctx, sys, all, all)
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]string{}
	for _, s := range slots {
		if len(s.RouteInstances) > 0 {
			routes[s.Name] = s.RouteInstances[0]
		}
	}
	if routes["projection"] != "out1" || routes["confidence-display"] != "out2" {
		t.Fatalf("lecture hall routes = %v, want projection out1 and confidence-display out2", routes)
	}
	cat, err := component.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	c, err := gw.GetComponent(ctx, "main-lecture-hall-1-control-system-1", all)
	if err != nil {
		t.Fatal(err)
	}
	imp, err := gw.GetSimImpairment(ctx, c.ID)
	if err != nil || len(imp.Faults) != 1 || imp.Faults[0].Name != "routing-stuck" || imp.Faults[0].Input != "out2" {
		t.Fatalf("the hall's processor impairment = %+v %v, want routing-stuck on out2", imp, err)
	}
	r, ok := cat.ForProduct(*c.ProductHandle)
	if !ok {
		t.Fatalf("%s is not simulated", *c.ProductHandle)
	}
	if err := spec.CheckFault(r.Definition, "routing-stuck", "out2"); err != nil {
		t.Fatal(err)
	}
}
