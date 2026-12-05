---
title: "Two template kinds remain: a system is created from a standard, a component from its product"
date: 2026-12-05
status: Accepted
summary: "Each template kind keeps one job no other kind does: a **standard template** is an example standard to create your own from, a **location template** a subtree of locations whose systems are named by the standard they are built to. The **system template** retires into the standard: **creating a system from a standard** (`POST /systems:createFromStandard`) walks its slots, the operator choosing a product per slot (a single pin pre-selected) or leaving it empty. The **component template** retires into the product, which carries its driver and defaults. `POST /systems:createFromTemplate` and `POST /components:createFromTemplate` stay as deprecated aliases for released clients. Amends ADR-0071 and ADR-2033"
refs: [3287, 3288, 3289, 3290, 3291, 3295, 3284]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [templates](/concepts/fleet/templates/), [start from a template](/user-guide/fleet-setup/templates/), [standards](/admin-guide/catalog/standards/), [glossary](/reference/glossary/)
- **Decision:** (#3287, with the architect's rulings of 2026-12-05.) An operator meets as few template
  kinds as do real work, each with a job the others do not do:
  - **Standard template** (stays): an example standard to create your own from. A standard is the live
    contract; the template is the example it starts from.
  - **Location template** (stays, reshaped): a subtree of locations whose systems name the **standard**
    they are built to (and their system type and label).
  - **System template** (retires): it was a standard plus a product per slot. A standard already names
    each slot's accepted component types and can pin products, so **creating a system from a standard**
    walks its slots: the operator picks a product per slot, one of its pinned products when it pins any
    (pinning several is normal), else any product of a type it accepts; a slot pinning exactly one
    product comes pre-selected; any slot may be left empty, the system reading short on it until it is
    filled, as any understaffed system does. A product the slot does not take is a 422 naming the slot,
    as are products chosen in two alternates of one choice. It lands in one transaction under the
    caller's scope, through the plan path system templates used (`internal/systemplan`, the template
    package's planner, `storage.CreatePlan`): one primitive, no second implementation. The route is a
    custom method, `POST /systems:createFromStandard` (`slots: {slot: {product, attach}}`), gated by
    `system:create` plus the permissions every piece it writes needs, rather than an option on
    `POST /systems`, whose body the batch create shares and whose answer is one system. A location
    template's systems, which have no operator to walk them, take the console's pre-selection: each
    single pin, and of each choice one alternate (the first by name whose slots all pin one product,
    else the one with the most single pins).
  - **Component template** (retires): it was a product plus an attach preset and declared values. A
    product already carries its driver and its defaults, and settings shared across components come from
    variables and secrets, so a component is created from its product (`POST /components`) and attached
    through its driver.

  Both create routes shipped in v0.1.0, so neither hard-cuts: each stays registered, marked deprecated
  with `x-replaced-by`, for a deprecation period. `POST /systems:createFromTemplate` answers from
  `:createFromStandard` with the pre-selection made for the caller, building to the standard named, else
  to its `template` read as a standard's name; the two system templates v0.1.0 shipped (`mr55-system`,
  `ds55-system`) answer from the standard, system type and slot products they carried, so a released
  call lands the system it always did, and any other name is a 404 naming the replacement. `POST /components:createFromTemplate` creates a component of the product
  named as its `template`, attached through the product's driver; a name that is no product is a 404
  naming `POST /components`. `GET /templates?kind=system_template` and `?kind=component_template` list
  nothing, the values still accepted. A location template's systems are read back as
  `{standard, system_type, label}` where they were `{template, label}`. The console's New system offers
  **From a standard** (the slot walk) where it offered **From a template**, and New component offers no
  template. Because a pin is now what a system is staffed with, the build's dry-run holds every pinned
  product to a type its slot accepts.
- **Context:** The architect questioned what a system template adds over a standard (#3284, 2026-12-05)
  and ruled on #3287 to fold it in, then ruled the two questions left open: the create walks the slots
  with the operator's product per slot, and component templates retire too. Holding a system template
  beside a standard made an operator choose between two things that describe the same room, which could
  disagree (a template filling a slot the standard pins to another product was refused at create time,
  not at authoring). Folding the fills into the standard leaves one place to say what may fill a slot,
  the operator's own standard, and the create says what does. The cost is the preset: a component
  template carried driver input presets (a port) the bare product does not; the driver spec's defaults,
  variables and secrets carry what is shared, and an attach supplies the rest. Rejected: keeping the
  system template as "a standard plus a bill of materials" (two kinds for one room), an automatic pick
  of single pins with no operator choice (the first approval's interim rule, superseded by the ruling),
  and an option on `POST /systems` (its body is shared with `:batchCreate`, its answer is a single
  system, and its gate is `system:create` alone).
