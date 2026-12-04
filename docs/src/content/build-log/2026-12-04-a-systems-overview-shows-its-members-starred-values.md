---
title: "A system's Overview shows its members' starred values At a glance (#3163)"
date: 2026-12-04
refs: [3163, 3069]
---

A system's Overview gains **At a glance** below Why: a card per member filling a slot, under the
member's name and in the order the Components section lists them, each the member's own At a glance
(its running drivers' starred values as Telemetry rows). The members come from the system's slot
reads, so an occupant hidden from the reader is never named. A card refetches on its member's
`component:` notice, which today a health recompute sends and a property or metric write does not,
so a member's value can trail on the system page until #2781 notes value writes; its Last observed
age says how old it is. A cold open of the
system page now reads the endpoint list (what each member runs), and the lab's system page load
(`lab measure`) lists it. Members' values are not aggregated here; that is #3070.
