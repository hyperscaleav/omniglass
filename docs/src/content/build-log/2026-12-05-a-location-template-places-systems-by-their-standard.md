---
title: "A location template places systems by the standard they are built to (#3290)"
date: 2026-12-05
refs: [3290, 3287]
---

A location template's systems name a **standard** (with a system type and a label) instead of a system
template, and creating from the template builds each one through the standard's create path from
#3289: a component for every slot pinning exactly one product, the other slots empty. The answer
lists each system's `empty_slots`, `GET /templates` shows each system's `standard` and `system_type`,
and the build's dry-run holds a named system type to the boot seed. The lab's `meeting-floor` now
lands a Digital Sign 55 with its pinned panel and two Meeting Room 55 spaces with their pinned main
displays. `TestCreateLocationsFromTemplateAPI` pins it (ADR-3287).
