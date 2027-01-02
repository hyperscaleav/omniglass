package api

import (
	"context"
	"errors"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// A system created with its components (#3289, ADR-3287): POST /systems and
// each request of POST /systems:batchCreate take an optional product per slot
// of the standard the system is built to. Given slots, the create plans the
// system and a component of each chosen product for its slot (to the slot's
// quorum, capped by its capacity) through the planned-system primitive
// (template.PlanSystemFromStandard, storage.CreatePlan's per-system step) and
// lands them in one transaction under the caller's own scope; a slot left out
// lands empty. Nothing is chosen for the caller, and the standard must already
// be held. Without slots the create is exactly the plain system create.

// createSystemOutput is a system create's answer: the system as every system
// route answers it, carrying, when the create was given slots, the components
// it created and the slots it left empty (systemBody's components and
// empty_slots, set only here: additive, so a create without slots answers
// exactly as before).
type createSystemOutput struct {
	Body systemBody
}

// slotsNeeds are the permissions a create given slots must hold
// (storage.PlanNeeds, the list its write runs under): those over the system
// and its components, and endpoint:create when anything attaches. A create
// without slots asks nothing more than its route's gate.
func slotsNeeds(reqs ...createSystemInputBody) []storage.PlanRight {
	given, attaches := false, false
	for _, r := range reqs {
		given = given || len(r.Slots) > 0
		for _, ch := range r.Slots {
			for _, in := range ch.Attach {
				attaches = attaches || in[template.AddressInput] != ""
			}
		}
	}
	if !given {
		return nil
	}
	return storage.PlanNeeds(attaches)
}

// systemSpecFor is systemSpecOf for a caller, whose system:update is what
// making a system inside another takes.
func systemSpecFor(ctx context.Context, a *authenticator, r createSystemInputBody) storage.SystemSpec {
	spec := systemSpecOf(r)
	if spec.MemberOf != nil {
		spec.MemberOfWrite = a.scopeFor(ctx, "system", "update")
	}
	return spec
}

// systemSpecOf is the system a create body names.
func systemSpecOf(r createSystemInputBody) storage.SystemSpec {
	return storage.SystemSpec{
		Name: r.Name, Label: r.Label, StandardID: ptrOrNil(r.StandardID), SystemTypeID: ptrOrNil(r.SystemTypeID),
		MemberOf: r.MemberOf, LocationName: r.Location, ExpectedName: r.ExpectedName,
	}
}

// plannedSystemOf plans one create body given slots: the system and the
// components of its chosen products, and the slots it leaves empty.
func plannedSystemOf(ctx context.Context, gw storage.Gateway, r createSystemInputBody) (storage.PlannedSystem, template.SystemPlan, error) {
	choices := map[string]template.SlotChoice{}
	for slot, ch := range r.Slots {
		sc := template.SlotChoice{Product: ch.Product}
		for _, in := range ch.Attach {
			sc.Attach = append(sc.Attach, template.Inputs(in))
		}
		choices[slot] = sc
	}
	sp, err := template.PlanSystemFromStandard(ctx, gw, template.SystemFromStandardRequest{System: systemSpecOf(r), Outpost: r.Outpost, Slots: choices})
	if err != nil {
		return storage.PlannedSystem{}, sp, err
	}
	return sp.Plan.Systems[0], sp, nil
}

// mapSlotsCreateErr maps a create given slots: a standard the fleet does not
// hold is the plain create's own 422, a refused piece what its own route
// answers, and a request the standard's slots refuse a 422 naming why.
func mapSlotsCreateErr(err error) error {
	if errors.Is(err, storage.ErrUnknownStandard) {
		return mapSystemErr(storage.ErrUnknownStandard)
	}
	return mapPlanErr(err)
}

// createdComponents is the answer's components for one planned system: each
// made component with the slot and product it was planned for.
func createdComponents(made []*storage.Component, pieces []template.PlannedPiece) []createdComponentBody {
	out := make([]createdComponentBody, 0, len(made))
	for i, c := range made {
		p := pieces[i]
		out = append(out, createdComponentBody{Component: c.Name, ComponentID: c.ID, Slot: p.Slot, Product: p.Product, Attached: p.Attached})
	}
	return out
}

// createSystemWithSlots is POST /systems given slots: the extra permissions,
// the plan, whether each permission reaches what the plan makes, and the
// one-system planned create, admitted (after a dry run of that create, so its
// scope answers first). The check and the write run under the same scopes.
func createSystemWithSlots(ctx context.Context, a *authenticator, gw storage.Gateway, adm *admission, r createSystemInputBody) (*createSystemOutput, error) {
	if err := requireAlso(ctx, a, slotsCreateIs, slotsNeeds(r)); err != nil {
		return nil, err
	}
	ps, sp, err := plannedSystemOf(ctx, gw, r)
	if err != nil {
		return nil, mapSlotsCreateErr(err)
	}
	systems, scopes := []storage.PlannedSystem{ps}, planScopes(ctx, a)
	if err := gw.CheckPlanReach(ctx, systems, scopes); err != nil {
		return nil, mapSlotsCreateErr(err)
	}
	made, warnings, err := admittedSystems(ctx, adm, func(ctx context.Context) (*storage.Planned, error) {
		made, err := gw.CreatePlan(ctx, actorID(ctx), storage.Plan{Systems: systems}, scopes)
		if err != nil {
			return nil, mapSlotsCreateErr(err)
		}
		return made, nil
	}, func(ctx context.Context) ([]capacityWarningBody, error) { return adm.checkSystemCreates(ctx, r) })
	if err != nil {
		return nil, err
	}
	so, err := a.systemOut(ctx, gw, made.Systems[0].System)
	if err != nil {
		return nil, err
	}
	out := &createSystemOutput{Body: so.Body}
	out.Body.CapacityWarnings = warnings
	out.Body.Components = createdComponents(made.Systems[0].Components, sp.Pieces)
	out.Body.EmptySlots = append([]string{}, sp.EmptySlots...)
	return out, nil
}

// batchCreateSystemsWithSlots is POST /systems:batchCreate when any request
// carries slots: every request planned and checked for whether each permission
// reaches what it makes (a refusal named by its position), then all of them
// landed in one transaction by the planned batch create, a request
// without slots landing as its plain create does, admitted by check (after a
// dry run of that create, so its scope answers first).
func batchCreateSystemsWithSlots(ctx context.Context, a *authenticator, gw storage.Gateway, adm *admission, check func(context.Context) ([]capacityWarningBody, error),
	reqs []createSystemInputBody, validateOnly bool, id string, status int, needs []storage.PlanRight) (*batchCreateSystemsOutput, error) {
	if err := requireAlso(ctx, a, slotsCreateIs, needs); err != nil {
		return nil, err
	}
	scopes := planScopes(ctx, a)
	planned := make([]storage.PlannedSystem, len(reqs))
	// firstRefusal is what refuses the first n requests, planned already: the
	// first one a permission does not reach, unless one before it is refused
	// for something else, which a dry run of those finds. With every request
	// planned and reached it is nil and runs nothing: the write is next.
	firstRefusal := func(n int) error {
		reach := gw.CheckPlanReach(ctx, planned[:n], scopes)
		var at *storage.BatchError
		if errors.As(reach, &at) {
			n = at.Index
		} else if reach != nil || n == len(reqs) {
			return reach
		}
		if n > 0 {
			if _, earlier := gw.BatchCreatePlannedSystems(ctx, actorID(ctx), planned[:n], scopes, true); earlier != nil {
				return earlier
			}
		}
		return reach
	}
	plans := make([]template.SystemPlan, len(reqs))
	for i, r := range reqs {
		if len(r.Slots) == 0 {
			planned[i] = storage.PlannedSystem{System: systemSpecOf(r)}
			continue
		}
		ps, sp, err := plannedSystemOf(ctx, gw, r)
		if err != nil {
			// The batch refuses at its first refusing row: one before this
			// planning refusal is named instead.
			if earlier := firstRefusal(i); earlier != nil {
				return nil, batchErr(earlier, mapSlotsCreateErr)
			}
			return nil, atRow(i, mapSlotsCreateErr(err))
		}
		planned[i], plans[i] = ps, sp
	}
	if err := firstRefusal(len(reqs)); err != nil {
		return nil, batchErr(err, mapSlotsCreateErr)
	}
	made, warnings, err := admittedSystems(ctx, adm, func(ctx context.Context) ([]storage.PlannedSystemResult, error) {
		made, err := gw.BatchCreatePlannedSystems(ctx, actorID(ctx), planned, scopes, validateOnly)
		if err != nil {
			return nil, batchErr(err, mapSlotsCreateErr)
		}
		return made, nil
	}, check)
	if err != nil {
		return nil, err
	}
	out := &batchCreateSystemsOutput{Status: status}
	out.Body.CapacityWarnings = warnings
	out.Body.BatchID, out.Body.ValidateOnly = id, validateOnly
	out.Body.Systems = make([]systemBody, 0, len(made))
	minted := map[string]bool{}
	systems := make([]*storage.System, 0, len(made))
	for _, m := range made {
		minted[m.System.ID] = true
		systems = append(systems, m.System)
	}
	rel, err := a.relatedReadsFor(ctx, gw, systemRelated(systems...))
	if err != nil {
		return nil, err
	}
	rel = rel.minted("system", minted)
	for i, m := range made {
		b := rel.systemBody(m.System)
		if validateOnly {
			dryIDs(minted, &b.ID, nil)
		}
		if len(reqs[i].Slots) > 0 {
			b.Components = createdComponents(m.Components, plans[i].Pieces)
			if validateOnly {
				for j := range b.Components {
					b.Components[j].ComponentID = ""
				}
			}
			b.EmptySlots = append([]string{}, plans[i].EmptySlots...)
		}
		out.Body.Systems = append(out.Body.Systems, b)
	}
	return out, nil
}
