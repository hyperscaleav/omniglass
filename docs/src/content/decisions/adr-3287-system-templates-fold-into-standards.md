---
title: "The standard template is the one kind: a system is created with its components, a component from its product"
date: 2026-12-05
status: "Accepted, amended (#3306, #4147)"
summary: "The catalog keeps one template kind, the **standard template**: an example standard to create your own from. The **system template** retires into the standard: `POST /systems` (and `:batchCreate`) take an optional `slots`, a product per slot chosen by the caller (nothing is inferred), and land the system and its components in one transaction; the standard must already be held. The **component template** retires into the product, and the **location template** retires outright (location types are customer data, so a shipped subtree assumes a layout; copying a subtree is #1330's). All three retire with a hard cut: `POST /systems:createFromTemplate`, `POST /components:createFromTemplate` and `POST /locations:createFromTemplate` are removed. Amends ADR-0071 and ADR-2033"
refs: [3287, 3288, 3289, 3290, 3291, 3295, 3307, 3284, 3306, 4147]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [templates](/concepts/fleet/templates/), [start from a template](/user-guide/fleet-setup/templates/), [standards](/admin-guide/catalog/standards/), [glossary](/reference/glossary/)
- **Decision:** (#3287, with the architect's rulings of 2026-12-05 and 2026-12-06.) An operator meets as
  few template kinds as do real work. One remains:
  - **Standard template** (stays): an example standard to create your own from. A standard is the live
    contract; the template is the example it starts from.
  - **System template** (retires): it was a standard plus a product per slot. A standard already names
    each slot's accepted component types and can pin products, so the system create itself takes the
    product per slot: `POST /systems` and each request of `POST /systems:batchCreate` carry an optional
    `slots: {slot: {product, attach}}` (and an `outpost` for attaching). Given slots, the create plans the
    system and a component of each chosen product, filled to the slot's quorum and assigned, and lands
    them in one transaction (a batch stays one transaction, its first refusing request named by its
    position), through the plan path system templates used (`internal/systemplan`, the template
    package's planner, `storage.CreatePlan`'s per-system step): one primitive, no second
    implementation. A product must be one of the slot's pins when it pins any (pinning several is
    normal), else a product of a type it accepts; anything else is a 422 naming the slot, as are products
    chosen in two alternates of one choice. Any slot may be left out: it lands empty and the system reads
    short on it until filled. One product per slot.
  - **Component template** (retires): it was a product plus an attach preset and declared values. A
    product already carries its driver and its defaults, and settings shared across components come from
    variables and secrets, so a component is created from its product (`POST /components`).
  - **Location template** (retires): a shipped location template must name location types, and location
    types are customer data (the fleet's own vocabulary), so it either assumes a layout many fleets lack
    or is empty. "Copy this subtree" belongs to operator-authored templates and save-as-template, #1330.
    The lab's `meeting-floor` goes with it, and so does what served only it: the location create's
    per-system `empty_slots` answer, its dry run, and the planner's creating of a standard from its template in the
    same write (the plan's standards step).

  **Route shape.** The slots ride the existing create rather than a new verb: they are part of creating
  a system, not a different act, and one create serves the single and the batch call. The gate stays
  `system:create`; the component permissions (`component:create`, `component:update`, `system:read`,
  `system:update`) are asked only when `slots` is given, `endpoint:create` only when something
  attaches, and a secret an attach input names binds under the caller's `secret:bind`, which both routes
  declare so the agent policy treats them as credential destinations. The answer adds the components
  created and the slots left empty, which a create without slots never carries.

  **The standard must exist.** A system create given slots builds only to a standard the fleet holds; one
  it lacks is the create's own unknown-standard 422. Nothing is created from a standard template in the
  same write.

  **No inferred pick.** The server chooses nothing: no single pin and no alternate is picked for the
  caller. Only the console's slot walk pre-selects a slot that pins exactly one product (and of a choice,
  one alternate's), for the operator to change.

  **Hard cut.** `POST /systems:createFromTemplate`, `POST /components:createFromTemplate`, `POST
  /locations:createFromTemplate`, their CLI commands and the `system_template`, `component_template` and
  `location_template` kind values are removed in the same change, under a `BREAKING CHANGE` footer, with
  no deprecation alias. `GET /templates` lists the standard templates alone. The console's New system
  offers **From a standard** (the slot walk) where it offered **From a template**, and New location and
  New component offer the scratch form alone. Because a pin is what a system is filled with, the build's
  dry run holds every pinned product to a type its slot accepts.
- **Context:** The architect questioned what a system template adds over a standard (#3284, 2026-12-05)
  and ruled on #3287 to fold it in, then ruled the questions it left open: the create walks the slots
  with the operator's product per slot, and component templates retire too; on the first rollup, that the
  slots ride `POST /systems` rather than a new verb, that the standard must already exist, that nothing
  is inferred server-side, and that the retired routes go with a hard cut; and on the second, that
  location templates retire as well, for the reason above (#3307). Holding a system template beside a
  standard made an operator choose between two things that describe the same room, which could
  disagree; folding the fills into the create leaves one place to say what may fill a slot, the
  operator's own standard, and the create says what does. The cost is the preset: a component template
  carried driver input presets (a port) the bare product does not; the driver spec's defaults, variables
  and secrets carry what is shared, and an attach supplies the rest. Rejected: keeping the system
  template as "a standard plus a bill of materials" (two kinds for one room); a new custom method `POST
  /systems:createFromStandard` (a second create for one entity, built on the first rollup and withdrawn
  by the ruling); an automatic pick of single pins (the first approval's interim rule); creating the
  standard in the same write (a create would quietly author a contract); location templates naming
  standards and products per slot (#3290, built and then withdrawn: a shipped layout is the wrong
  thing to ship); and deprecation aliases (ruled a hard cut).
- **Amended (#3306):** a create given slots also needs `component:read`, and each permission must reach the system and the components it makes. That is checked before the write, and the refusal names the one that falls short ([identity and access](/concepts/access/identity-access/#what-a-create-needs-to-reach)).
- **Amended (#4147):** a create given slots no longer needs `system:update` or `component:update` over what it makes. Create and read on both are enough ([ADR-4147](/developer/architecture/decisions/adr-4147/)), except where the standard declares connections: making them also takes `component:update` and `command:issue` on both ends ([ADR-3809](/developer/architecture/decisions/adr-3809/)).
