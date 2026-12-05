---
title: "A system template may leave a slot empty"
date: 2026-12-05
status: Accepted
summary: "A system template's slot fill may name neither a component template nor a product (`{}`): creating from it lands the system built to its standard with no component in that slot, short its quorum until the operator fills it, as any system missing gear is. A slot left out of the template is still refused at load, and a slot the template fills with a product the standard cannot take still refuses the whole create. Every install offers the Meeting Room system template, built to the Simple Meeting Room standard with both slots empty; the lab's Meeting Room 55 and Digital Sign 55 system templates retire."
refs: [3284, 3250, 827]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [templates](/concepts/fleet/templates/), [create from a template](/user-guide/fleet-setup/templates/), [standards](/admin-guide/catalog/standards/)
- **Decision:** (#3284) A system template may leave a slot empty.
  1. **An empty slot is declared, never left out.** A fill of `{}` (no component template, no
     product) is an empty slot. The loader still refuses a template that leaves an unconditional slot
     out, or answers a choice in part, so a forgotten slot is caught as before, and refuses a slot
     written with no value (`video-bar:`); `{}` says the author meant it.
  2. **It lands with no component, and reads short.** Creating from the template builds the system to
     its standard (created from its template when the fleet lacks it) and assigns nothing to the empty
     slot. Nothing special marks it: the slots read reports it understaffed by its quorum, and health
     reads it as any system missing gear. Attaching to an empty slot in the request is refused, as
     attaching to any slot the template does not fill is.
  3. **A slot the template fills must still be filled.** A filled slot the plan cannot staff refuses
     the whole create, naming the slot and why: its product of a type the slot refuses, or its
     alternate not the one the plan takes.
  4. **What every install offers.** The shipped catalog gains the **Simple Meeting Room** standard (a
     display and a video bar, by component type, no pins) and the **Meeting Room** system template built
     to it, both slots empty. The lab's `mr55-system` and `ds55-system` retire; its `meeting-floor`
     location template puts a Meeting Room in each of its two rooms.
- **Context:** Every system template pinned a lab product, so ADR-3250 moved them all to the lab and a
  non-lab install offered no system template at all. No device vendor's product ships, so a shipped
  system template has nothing to fill its slots with. The alternatives were a declared generic product
  per slot (the generic products are typed `generic-device`, which no display or video bar slot
  accepts, so it would need new product rows or looser slot types) or treating a slot left out of the
  template as empty (which loses the load-time check that catches a forgotten slot). A declared empty
  fill keeps the check and needs no new rows: the system starts as an operator's real, half-built
  room does, short until the gear is in.
