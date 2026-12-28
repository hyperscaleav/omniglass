---
title: "A location and a system each have their own page"
date: 2026-12-28
status: "Accepted"
summary: "A location's address always opens the location, and a system's always opens the system. The location page says what is in a place and is where it is configured; the system page says how the system is doing. Explore still shows a location and its only system on one row that opens the system. This undoes #872's rule that a one-system location opens its system."
refs: [4129, 4154, 4114, 872]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [Explore](/user-guide/basics/fleet/), [work with an entity](/user-guide/fleet-setup/entities/), [core entities](/concepts/fleet/core-entities/), [UI](/developer/architecture/ui/)
- **Decision:** A location's address opens the location, however many systems it holds, and a
  system's address opens the system. The location page lists the systems there and everything
  physically there, and is where the location is configured. The system page says how the system is
  doing and links to its location through the Location card; it has no Location section on
  Configure and no Beneath list. In Explore a location and its only system still share one row, and
  that row still opens the system.
- **Context:** [ADR-0139](/developer/architecture/decisions/adr-0139/) (#872) gave a location
  holding exactly one system no page of its own: its address opened the system, which then stood
  for the location too. A component in no system could not be seen from that location (#4114), and
  adding a second system changed what the address opened. This undoes that one rule of ADR-0139,
  and the matching part of point 5 of [ADR-0140](/developer/architecture/decisions/adr-0140/) (such
  a place is "addressed and configured as that system"). The rest stands, including how a system is
  named after its location. Considered and rejected: listing the loose components on the system's
  page, which keeps one page trying to answer two questions.
