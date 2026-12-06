---
title: "A location template places systems by their standard and products (#3290)"
date: 2026-12-05
refs: [3290, 3287]
---

A location template's systems name a **standard**, a system type, a label and the **product of each
slot**, explicitly, instead of a system template; a slot named no product lands empty, and nothing is
inferred. Creating from the template builds each one through the same planner as `POST /systems` given
slots. The answer lists each system's `empty_slots`, `GET /templates` shows each system's `standard`,
`system_type` and `slots`, the load refuses a slot the standard does not declare, a product it does not
pin or a choice answered two ways, and the build's dry run holds each named product to a type its slot
accepts and a named system type to the boot seed. The lab's `meeting-floor` names every slot's product.
`TestCreateLocationsFromTemplateAPI` pins it (ADR-3287).
