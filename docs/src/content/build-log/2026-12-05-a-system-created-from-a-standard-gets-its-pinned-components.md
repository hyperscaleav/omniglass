---
title: "A system created from a standard gets its pinned components (#3289)"
date: 2026-12-05
refs: [3289, 3287]
---

`POST /systems:createFromStandard` creates a system built to a standard and, for every slot that pins
exactly one product, a component of that product filled to the slot's quorum and assigned, in one
transaction under the caller's scope. A slot with no pin, or several, lands empty and understaffed and
is listed in `empty_slots`; an attach naming one is a 422. The planner is the one the system templates
use: the template package's slot resolution and staffing split into shared helpers, with the
standard's single pins as each slot's candidate, landed through `storage.CreatePlan`. The route is
gated as a system template create is, and the standard is created from its template in the same write
when the caller holds none of that name. `TestCreateSystemFromStandardAPI` and
`TestPlanSystemFromStandardStaffsOnlySinglePins` pin it (ADR-3287).
