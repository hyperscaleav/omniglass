---
title: "Location templates retire; the standard template is the one kind (#3307)"
date: 2026-12-06
refs: [3307, 3290, 3287]
---

The `location_template` kind leaves the catalog with a hard cut, with the lab's `meeting-floor`: location
types are customer data, so a shipped subtree assumes a layout many fleets lack, and copying a subtree a
fleet already has is #1330's. `POST /locations:createFromTemplate` and its CLI command are removed,
`location_template` is no longer a kind `GET /templates` accepts, and the console's New location offers
the scratch form alone. What served only the location templates goes with them: the location create's
per-system `empty_slots` answer (a system create given slots keeps its own), the build's location dry run, the planner's creating of a standard from its
template in the same write (and the plan's standards step, `storage.Plan.Standards`). The standard
template is now the only kind: `GET /templates` lists the example standards, the Templates page drops
its kind filter and column, and the Catalog keeps one Templates slot, with the standards. (#3290 first
reshaped location templates to name standards and products; this supersedes it within the same
rollup.) `TestTheRetiredTemplateRoutesAreGone` pins the 404, the 422 and a catalog of standard
templates alone (ADR-3287).
