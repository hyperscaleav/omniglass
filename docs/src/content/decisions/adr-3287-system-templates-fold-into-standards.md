---
title: "System templates fold into standards: a standard's single pins are its components"
date: 2026-12-05
status: Accepted
summary: "Each template kind keeps one job no other kind does: a **standard template** is an example standard to create your own from, a **location template** a subtree of locations whose systems are named by the standard they are built to, a **component template** a product with an attach preset and declared values. The **system template** retires: a standard already names each slot's component types and can pin products, so **creating a system from a standard** (`POST /systems:createFromStandard`) creates a component for every slot that pins exactly one product, and a slot with no pin, or several, lands empty and understaffed. `POST /systems:createFromTemplate` stays as a deprecated alias for released clients. Amends ADR-0071 and ADR-2033"
refs: [3287, 3288, 3289, 3290, 3291, 3284]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [templates](/concepts/fleet/templates/), [start from a template](/user-guide/fleet-setup/templates/), [standards](/admin-guide/catalog/standards/), [glossary](/reference/glossary/)
- **Decision:** (#3287.) An operator meets as few template kinds as do real work, each with a job the
  others do not do:
  - **Standard template** (stays): an example standard to create your own from. A standard is the live
    contract; the template is the example it starts from.
  - **System template** (retires): it was a standard plus a product per slot. A standard already
    names each slot's accepted component types and can pin products, so the bill of materials lives
    on the standard. **Creating a system from a standard** creates a component for every slot that
    pins exactly one product, filled to the slot's quorum and assigned, in one transaction under the
    caller's scope, through the same plan path a system template used (`internal/systemplan`, the
    template package's planner, `storage.CreatePlan`): one primitive, no second implementation. A
    slot with no pinned product, or several, lands empty and understaffed, and the answer lists it in
    `empty_slots`. The route is a custom method, `POST /systems:createFromStandard`, gated by
    `system:create` plus the permissions every piece it writes needs (as the system template's route
    was), rather than an option on `POST /systems`, whose body the batch create shares and whose answer
    is one system. Of each choice it staffs one alternate, the planner's own rule: the first by name
    whose slots all fill, else the one staffing the most; every slot of an alternate not taken is listed
    empty too.
  - **Location template** (stays, reshaped): a subtree of locations whose systems name the
    **standard** they are built to (and their system type and label), each created from that standard
    with its pinned components.
  - **Component template** (left open): a product plus an attach preset and declared values. Whether it
    carries anything product defaults and the driver spec's presets (ADR-0827) cannot is not ruled here;
    it stays as it is. A system created from a standard fills its slots with the bare product, so no
    component template preset applies there.
  - **Several pinned products** (left open): whether the operator chooses one at create time is not
    ruled; until it is, such a slot lands empty.

  `POST /systems:createFromTemplate` shipped in v0.1.0, so it does not hard-cut: it stays registered,
  marked deprecated with `x-replaced-by: POST /systems:createFromStandard`, for a deprecation period,
  and answers from the new path, reading the standard the caller names or, when none, the template
  name as a standard. With no system template left in any catalog, a request naming a retired system
  template (`mr55-system`) is a 404 that names the replacement. `GET /templates?kind=system_template`
  lists nothing, the value still accepted for released clients. The CLI's generated
  `system createFromTemplate` follows the route, and `system createFromStandard` is the new command. A
  location template's systems are read back as `{standard, system_type, label}` where they were
  `{template, label}`. The console's New system offers **From a standard** where it offered **From a
  template**. Because a pin is now what a system is staffed with, the build's dry-run holds every pinned
  product to a type its slot accepts.
- **Context:** The architect questioned what a system template adds over a standard (#3284, 2026-12-05)
  and ruled on #3287 to fold it in. Holding both made an operator choose between two things that
  describe the same room: a standard said what the room needs, the system template said what fills it,
  and the two could disagree (a template filling a slot the standard pins to another product was
  refused at create time, not at authoring). Folding the fills into the standard's pins leaves one
  place to say both, the operator's own standard, which they can edit and whose edits every later
  create reads. The cost is the preset: a system template's component templates carried driver input
  presets (a port), which the bare product does not, so an attach at create time supplies them or the
  driver spec's defaults do. Rejected: keeping the system template as "a standard plus a bill of
  materials" (two kinds for one room), and an option on `POST /systems` (its body is shared with
  `:batchCreate`, its answer is a single system, and its gate is `system:create` alone).
