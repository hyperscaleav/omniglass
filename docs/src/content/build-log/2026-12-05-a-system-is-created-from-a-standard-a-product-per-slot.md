---
title: "A system is created with the components of its slots (#3289)"
date: 2026-12-05
refs: [3289, 3287]
---

`POST /systems` and each request of `POST /systems:batchCreate` take an optional `slots`, a product per
slot of the standard the system is built to (with an `outpost` for attaching): each slot given a product
gets a component of it, filled to the slot's quorum and assigned, in the same transaction as the
system, a batch staying one transaction. The product must be one of the slot's pins when it pins any,
else of a type it accepts, or the create is a 422 naming the slot; a slot left out lands empty and is
listed in `empty_slots`. The standard must already be held, and nothing is chosen for the caller. The
component permissions are asked only when `slots` is given. The planner is the one system templates
used, split into shared helpers, with the operator's product as each slot's candidate, landed through
`storage.CreatePlan`'s per-system step (a new `BatchCreatePlannedSystems` runs it per request).
`TestCreateSystemWithSlotsAPI`, `TestBatchCreateSystemsWithSlotsAPI` and
`TestPlanSystemFromStandardStaffsTheChosenProducts` pin it (ADR-3287). A standard's slots now list in the order they were declared (its template's own order, then
any added after), not by name, so the console's slot walk reads as the standard reads
(`TestStandardSlotsListInDeclaredOrder`).
