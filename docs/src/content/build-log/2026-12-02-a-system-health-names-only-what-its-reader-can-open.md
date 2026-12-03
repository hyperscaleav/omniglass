---
title: "A system's health names only the components its reader can open (#3021)"
date: 2026-12-02
refs: [3021, 2459, 2487]
---

`GET /systems/{name}/health` now holds every component it names to the caller's own
`component:read`: a slot's `assigned_to`, `down` and `alarms` list only readable components, as
`members` already did. The health, the reason and each slot's `satisfying`, `short` and `spare` are
still counted over every assigned component, so they read the same for everyone who may read the
system. ADR-2459 carries the amendment. Tests: `TestSystemHealthSlotsStayInComponentScope` (the
gateway, real Postgres) and `TestASystemHealthNamesOnlyTheComponentsItsReaderCanOpen` (over HTTP, a
system-scoped reader with and without one component grant).
