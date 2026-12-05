---
title: "A system is created from a standard, a product chosen per slot (#3289)"
date: 2026-12-05
refs: [3289, 3287]
---

`POST /systems:createFromStandard` creates a system built to a standard by walking its slots (the
architect's ruling of 2026-12-05): each slot given a product in `slots` gets a component of it, filled
to the slot's quorum and assigned, in one transaction under the caller's scope. The product must be
one of the slot's pins when it pins any, else of a type it accepts, or the create is a 422 naming the
slot. A slot left out lands empty and understaffed and is listed in `empty_slots`. The planner is the one the system templates
used: the template package's slot resolution and staffing split into shared helpers, with the
operator's product as each slot's candidate, landed through `storage.CreatePlan`. A location
template's systems take the console's pre-selection, each single pin chosen. The route is
gated as a system template create is, and the standard is created from its template in the same write
when the caller holds none of that name. `TestCreateSystemFromStandardAPI` and
`TestPlanSystemFromStandardStaffsTheChosenProducts` pin it (ADR-3287).
