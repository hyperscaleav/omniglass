---
title: "A system inside another keeps its own location, tags, variables and service hours"
date: 2026-12-31
status: Accepted
summary: "Nothing passes from an outer system to an inner one, by parent or by membership. The upgrade writes on each inner system what it took until then. Access, notifications and names still follow the parent."
refs: [4569, 3780, 4061, 3888, 4172, 22, 96, 3624, 506]
---

- **Date:** 2026-12-31 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/), [cascade](/concepts/values/cascade/), [core entities](/concepts/fleet/core-entities/), [identity and access](/concepts/access/identity-access/)
- **Decision:** A system inside another takes no location, tag, variable or service hours from it, by parent or by membership, and neither do its components. The upgrade writes each value an inner system took from a system above it, the nearest one winning, never over a value of its own, and logs each in the audit log. A system made inside another with no location gets the outer one's location written once. A system can be a member of another with no slot, and then never affects its health.
- **Context:** A system can be a member of several systems, so "take it from the outer one" has no single answer (#3780). Writing the values once keeps what each system resolves to. A value from a location was not copied, since it still arrives from the location. One effect differs: an inner system given a location can start getting a tag or variable that location holds, and the upgrade logs each. Access, who is told and names still follow the parent until the last part of #3780, so the same people reach each system before and after. The database function that finds a system's place up the parents stays for approvals and record matching, which decide who may act. A generated label reads a system's own location, which an inner system now has. So the labels there can change the next time they are written, for example to "Boardroom Audio". The upgrade does not write labels, since part 3 changes no name. A system made inside another gets its new label at once.
