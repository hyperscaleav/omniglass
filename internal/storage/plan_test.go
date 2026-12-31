package storage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

func planFixture(t *testing.T) (storage.Gateway, func(string) int) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	return gw, func(q string) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
}

func allScopes() storage.PlanScopes {
	all := scope.Set{All: true}
	return storage.PlanScopes{LocationCreate: all, OutpostRead: all, LocationRead: all, SystemCreate: all, SystemRead: all, SystemUpdate: all,
		ComponentCreate: all, ComponentRead: all, ComponentUpdate: all, EndpointCreate: all, SecretRead: all, SecretBind: all,
		SecretAdmin: scope.Set{All: true}}
}

// holdStandard creates a standard the plan's systems build to: a plan builds
// only to a standard the fleet holds (ADR-3287).
func holdStandard(t *testing.T, gw storage.Gateway, f storage.StandardFromTemplate) {
	t.Helper()
	f.RuleCreate, f.SystemUpdate = scope.Set{All: true}, scope.Set{All: true}
	if _, err := gw.CreateStandardFromTemplate(context.Background(), "", f); err != nil {
		t.Fatalf("hold standard %s: %v", f.Name, err)
	}
}

// TestCreatePlanLandsWhole: a plan with a subtree of places, a system staffed
// by two components, declared values and a standalone component lands in one
// write, every audit row naming the plan's template; the same plan with one
// bad piece at the end lands nothing at all.
func TestCreatePlanLandsWhole(t *testing.T) {
	t.Parallel()
	gw, count := planFixture(t)
	ctx := context.Background()
	bar := storagetest.MintProduct(t, ctx, gw, "video-bar")
	disp := storagetest.MintProduct(t, ctx, gw, "display")
	std := "plan-room"
	sysType := "meeting"
	holdStandard(t, gw, storage.StandardFromTemplate{Template: "plan-room-template", Name: std, Label: "Plan Room", Slots: []storage.TemplateSlot{
		{SystemSlotSpec: storage.SystemSlotSpec{Name: "bar", AcceptedTypes: []string{"video-bar"}}},
		{SystemSlotSpec: storage.SystemSlotSpec{Name: "screen", AcceptedTypes: []string{"display"}}},
	}})
	plan := func(lastProduct string) storage.Plan {
		return storage.Plan{
			Template: "plan-fixture",
			Locations: []storage.PlannedLocation{
				{Key: "b", Location: storage.LocationSpec{Name: "plan-hq", LocationType: "building"}},
				{Key: "f", ParentKey: "b", Location: storage.LocationSpec{Name: "f1", LocationType: "floor"}},
			},
			Systems: []storage.PlannedSystem{{LocationKey: "f", System: storage.SystemSpec{SystemTypeID: &sysType, StandardID: &std},
				Components: []storage.PlannedComponent{
					{Slot: "bar", Component: storage.ComponentSpec{ProductName: &bar.Name}},
					{Slot: "screen", Component: storage.ComponentSpec{ProductName: &disp.Name},
						Properties: []storage.PlannedValue{{Name: "video-input", Value: json.RawMessage(`"hdmi1"`)}}},
				}}},
			Components: []storage.PlannedComponent{{LocationKey: "b", Component: storage.ComponentSpec{ProductName: &lastProduct}}},
		}
	}

	before := count(`select count(*) from audit_log`)
	if _, err := gw.CreatePlan(ctx, "", plan("no-such-product"), allScopes()); err == nil {
		t.Fatal("a plan with an unknown product landed")
	}
	if n := count(`select count(*) from location`) + count(`select count(*) from system where name <> 'platform'`) + count(`select count(*) from component`); n != 0 {
		t.Fatalf("a refused plan left %d rows behind", n)
	}
	if n := count(`select count(*) from audit_log`); n != before {
		t.Fatalf("a refused plan left %d audit rows", n-before)
	}

	made, err := gw.CreatePlan(ctx, "", plan(disp.Name), allScopes())
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if len(made.Locations) != 2 || len(made.Systems) != 1 || len(made.Systems[0].Components) != 2 || len(made.Components) != 1 {
		t.Fatalf("made = %+v, want two places, one system of two, one standalone", made)
	}
	if made.Locations[1].ParentID == nil || *made.Locations[1].ParentID != made.Locations[0].ID {
		t.Fatalf("the floor's parent is %v, want the building", made.Locations[1].ParentID)
	}
	if got := count(`select count(*) from slot_fill`); got != 2 {
		t.Fatalf("slot assignments = %d, want 2", got)
	}
	if got := count(`select count(*) from property where provenance = 'declared' and component_id is not null`); got != 1 {
		t.Fatalf("declared component values = %d, want 1", got)
	}
	// Every audit row the plan wrote names the plan's template under from_template.
	wrote := count(`select count(*) from audit_log`) - before
	named := count(`select count(*) from audit_log where new->>'from_template' = 'plan-fixture'`)
	if wrote == 0 || named != wrote {
		t.Fatalf("the plan wrote %d audit rows and %d name its template, want all", wrote, named)
	}
}

// TestCreatePlanChecksEveryPieceInScope: a caller who may create systems but
// not components is refused at that piece, and nothing lands.
func TestCreatePlanChecksEveryPieceInScope(t *testing.T) {
	t.Parallel()
	gw, count := planFixture(t)
	ctx := context.Background()
	disp := storagetest.MintProduct(t, ctx, gw, "display")
	sysType := "meeting"
	std := "scoped-room"
	holdStandard(t, gw, storage.StandardFromTemplate{Name: std, Slots: []storage.TemplateSlot{{SystemSlotSpec: storage.SystemSlotSpec{Name: "screen", AcceptedTypes: []string{"display"}}}}})
	plan := storage.Plan{
		Locations: []storage.PlannedLocation{{Key: "b", Location: storage.LocationSpec{Name: "scoped-hq", LocationType: "building"}}},
		Systems: []storage.PlannedSystem{{LocationKey: "b", System: storage.SystemSpec{SystemTypeID: &sysType, StandardID: &std},
			Components: []storage.PlannedComponent{{Slot: "screen", Component: storage.ComponentSpec{ProductName: &disp.Name}}}}},
	}

	noComponent := allScopes()
	noComponent.ComponentCreate = scope.Set{}
	if _, err := gw.CreatePlan(ctx, "", plan, noComponent); !isStage(err, "component") {
		t.Fatalf("a plan without component:create = %v, want a component-stage refusal", err)
	}
	if n := count(`select count(*) from location`) + count(`select count(*) from system where name <> 'platform'`); n != 0 {
		t.Fatalf("refused plans left %d rows behind", n)
	}
}

func isStage(err error, stage string) bool {
	pe, ok := err.(*storage.PlanError)
	return ok && pe.Stage == stage
}

// slotPlan is a plan for one system of n staffed slots under a building and a
// floor, on a standard of its own (held first), so the system is healthy the
// moment its last slot is filled and impaired before. The names carry tag so
// two plans can share a database.
func slotPlan(t *testing.T, gw storage.Gateway, tag string, n int, product string) storage.Plan {
	std, sysType := tag+"-room", "meeting"
	var slots []storage.TemplateSlot
	var fills []storage.PlannedComponent
	for i := range n {
		slot := fmt.Sprintf("slot-%d", i)
		slots = append(slots, storage.TemplateSlot{SystemSlotSpec: storage.SystemSlotSpec{Name: slot, AcceptedTypes: []string{"display"}}})
		fills = append(fills, storage.PlannedComponent{Slot: slot, Component: storage.ComponentSpec{ProductName: &product}})
	}
	holdStandard(t, gw, storage.StandardFromTemplate{Template: tag + "-room-template", Name: std, Label: tag, Slots: slots})
	return storage.Plan{
		Template: tag + "-template",
		Locations: []storage.PlannedLocation{
			{Key: "b", Location: storage.LocationSpec{Name: tag + "-hq", LocationType: "building"}},
			{Key: "f", ParentKey: "b", Location: storage.LocationSpec{Name: tag + "-f1", LocationType: "floor"}},
		},
		Systems: []storage.PlannedSystem{{LocationKey: "f", System: storage.SystemSpec{SystemTypeID: &sysType, StandardID: &std}, Components: fills}},
	}
}

// TestCreatePlanRecordsOneHealthEdgePerOwner: a plan's system, staffed slot by
// slot inside one transaction, records its final verdict once, and so does
// each location above it. The intermediate impaired state (the system born
// with every slot empty, then each slot filled) is a transition no reader could
// have observed, because the write is atomic; recording it put a phantom
// outage in every composite's history (#915).
func TestCreatePlanRecordsOneHealthEdgePerOwner(t *testing.T) {
	t.Parallel()
	gw, count := planFixture(t)
	ctx := context.Background()
	disp := storagetest.MintProduct(t, ctx, gw, "display")

	made, err := gw.CreatePlan(ctx, "", slotPlan(t, gw, "edge", 3, disp.Name), allScopes())
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if len(made.Systems) != 1 || len(made.Systems[0].Components) != 3 || len(made.Locations) != 2 {
		t.Fatalf("made = %+v, want one system of three under two places", made)
	}

	series := func(col, id string) int {
		t.Helper()
		return count(fmt.Sprintf(`select count(*) from property
			where %s = '%s' and provenance = 'calculated'
			  and property_type_id = (select id from property_type where name = 'health')`, col, id))
	}
	owners := []struct{ kind, col, id string }{{"system", "system_id", made.Systems[0].System.ID}}
	for _, l := range made.Locations {
		owners = append(owners, struct{ kind, col, id string }{"location", "location_id", l.ID})
	}
	for _, o := range owners {
		if n := series(o.col, o.id); n != 1 {
			t.Errorf("%s %s recorded %d health transitions, want 1 (the final verdict)", o.kind, o.id, n)
		}
	}
	for _, c := range made.Systems[0].Components {
		if n := series("component_id", c.ID); n != 1 {
			t.Errorf("component %s recorded %d health transitions, want 1", c.ID, n)
		}
	}

	all := scope.Set{All: true}
	rep, err := gw.SystemHealth(ctx, made.Systems[0].System.ID, storage.HealthRange{}, all, all)
	if err != nil {
		t.Fatalf("system health: %v", err)
	}
	if rep.Verdict != "healthy" {
		t.Errorf("the staffed system reads %q, want healthy", rep.Verdict)
	}
	for _, l := range made.Locations {
		rep, err := gw.LocationHealth(ctx, l.ID, storage.HealthRange{}, all, all)
		if err != nil {
			t.Fatalf("location health %s: %v", l.Name, err)
		}
		if rep.Verdict != "healthy" {
			t.Errorf("location %s reads %q, want healthy", l.Name, rep.Verdict)
		}
	}
}

// TestCreatePlanHealthRecomputeCostIsFlatInSlotCount: the health recompute a
// composite pays is one pass over its chain, not one per slot. Measured as
// the system and location statements the rollup records with (one a kind,
// #3366), counted off the pool's own statements: a plan of two slots and a
// plan of six must cost the same, because each system and location is visited
// once however many components staff the system. The per-component write
// grows with the slots by design (each component's opening verdict) and is
// not what is held flat.
func TestCreatePlanHealthRecomputeCostIsFlatInSlotCount(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	counter := querycount.New()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t), storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	disp := storagetest.MintProduct(t, ctx, gw, "display")

	ownerRecords := func(tag string, slots int) (records, total int) {
		t.Helper()
		plan := slotPlan(t, gw, tag, slots, disp.Name)
		counter.Reset()
		if _, err := gw.CreatePlan(ctx, "", plan, allScopes()); err != nil {
			t.Fatalf("create plan of %d: %v", slots, err)
		}
		for _, c := range counter.Calls() {
			if !strings.Contains(c.SQL, "insert into property") || len(c.Args) == 0 {
				continue
			}
			if kind, _ := c.Args[0].(string); kind == "system" || kind == "location" {
				records++
			}
		}
		return records, counter.N()
	}
	small, smallTotal := ownerRecords("two", 2)
	large, largeTotal := ownerRecords("six", 6)
	if largeTotal <= smallTotal {
		t.Fatalf("six slots cost %d statements and two cost %d: the dimension never varied, so nothing was measured", largeTotal, smallTotal)
	}
	// The system is recorded in one statement and the floor and building above
	// it in one (#3366, after #3447 for the systems): two statements for the
	// chain, not one per owner, and the same two whatever the slots.
	if small != 2 || large != 2 {
		t.Errorf("the rollup recorded %d system/location statements for two slots and %d for six, want 2 for both (one for the systems, one for the locations)", small, large)
	}
}
