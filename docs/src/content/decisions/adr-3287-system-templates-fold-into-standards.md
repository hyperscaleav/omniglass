---
title: "Two template kinds remain: a system is created with its components, a component from its product"
date: 2026-12-05
status: Accepted
summary: "Each template kind keeps one job no other kind does: a **standard template** is an example standard to create your own from, a **location template** a subtree of locations whose systems name their standard and the product of each slot. The **system template** retires into the standard: `POST /systems` (and `:batchCreate`) take an optional `slots`, a product per slot chosen by the caller (nothing is inferred), and land the system and its components in one transaction; the standard must already be held. The **component template** retires into the product. Both retire with a hard cut: `POST /systems:createFromTemplate` and `POST /components:createFromTemplate` are removed. Amends ADR-0071 and ADR-2033"
refs: [3287, 3288, 3289, 3290, 3291, 3295, 3284]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [templates](/concepts/fleet/templates/), [start from a template](/user-guide/fleet-setup/templates/), [standards](/admin-guide/catalog/standards/), [glossary](/reference/glossary/)
- **Decision:** (#3287, with the architect's rulings of 2026-12-05 and 2026-12-06.) An operator meets as
  few template kinds as do real work, each with a job the others do not do:
  - **Standard template** (stays): an example standard to create your own from. A standard is the live
    contract; the template is the example it starts from.
  - **Location template** (stays, reshaped): a subtree of locations whose systems name the **standard**
    they are built to, their system type and label, and the **product of each slot**, explicitly. A slot
    the template names no product for lands empty; nothing is inferred.
  - **System template** (retires): it was a standard plus a product per slot. A standard already names
    each slot's accepted component types and can pin products, so the system create itself takes the
    product per slot: `POST /systems` and each request of `POST /systems:batchCreate` carry an optional
    `slots: {slot: {product, attach}}` (and an `outpost` for attaching). Given slots, the create plans the
    system and a component of each chosen product, filled to the slot's quorum and assigned, and lands
    them in one transaction (a batch stays one transaction, a refused request named by its position),
    through the plan path system templates used (`internal/systemplan`, the template package's planner,
    `storage.CreatePlan`'s per-system step): one primitive, no second implementation. A product must be
    one of the slot's pins when it pins any (pinning several is normal), else a product of a type it
    accepts; anything else is a 422 naming the slot, as are products chosen in two alternates of one
    choice. Any slot may be left out: it lands empty and the system reads short on it until filled. One
    product per slot.
  - **Component template** (retires): it was a product plus an attach preset and declared values. A
    product already carries its driver and its defaults, and settings shared across components come from
    variables and secrets, so a component is created from its product (`POST /components`).

  **Route shape.** The slots ride the existing create rather than a new verb: they are part of creating
  a system, not a different act, and one create serves the single and the batch call. The gate stays
  `system:create`; the component permissions (`component:create`, `component:update`, `system:read`,
  `system:update`) are asked only when `slots` is given, and `endpoint:create` only when something
  attaches. The answer adds the components created and the slots left empty, which a create without
  slots never carries.

  **The standard must exist.** A system create given slots builds only to a standard the fleet holds; one
  it lacks is the create's own unknown-standard 422. Nothing is created from a standard template in the
  same write. (A location template still creates the standards its systems name from their templates
  when the fleet holds none, as it did before this decision.)

  **No inferred pick.** The server chooses nothing: no single pin and no alternate is picked for the
  caller. Only the console's slot walk pre-selects a slot that pins exactly one product (and of a choice,
  one alternate's), for the operator to change.

  **Hard cut.** `POST /systems:createFromTemplate`, `POST /components:createFromTemplate`, their CLI
  commands and the `system_template` and `component_template` kind values are removed in the same
  change, under a `BREAKING CHANGE` footer, with no deprecation alias. A location template's systems read
  back as `{standard, system_type, label, slots}` where they read `{template, label}`. The console's New
  system offers **From a standard** (the slot walk) where it offered **From a template**, and New
  component offers no template. Because a pin is what a system is filled with, the build's dry run holds
  every pinned product, and every product a location template names, to a type its slot accepts.
- **Context:** The architect questioned what a system template adds over a standard (#3284, 2026-12-05)
  and ruled on #3287 to fold it in, then ruled the questions it left open: the create walks the slots
  with the operator's product per slot, and component templates retire too; and, on the first rollup,
  that the slots ride `POST /systems` rather than a new verb, that the standard must already exist, that
  nothing is inferred server-side, and that the retired routes go with a hard cut. Holding a system
  template beside a standard made an operator choose between two things that describe the same room,
  which could disagree; folding the fills into the create leaves one place to say what may fill a slot,
  the operator's own standard, and the create says what does. The cost is the preset: a component
  template carried driver input presets (a port) the bare product does not; the driver spec's defaults,
  variables and secrets carry what is shared, and an attach supplies the rest. Rejected: keeping the
  system template as "a standard plus a bill of materials" (two kinds for one room); a new custom method
  `POST /systems:createFromStandard` (a second create for one entity, built on the first rollup and
  withdrawn by the ruling); an automatic pick of single pins (the first approval's interim rule);
  creating the standard in the same write (a create would quietly author a contract); and deprecation
  aliases (ruled a hard cut).
