---
title: "A system has no parent: being inside another is a membership"
date: 2027-01-01
status: Accepted
summary: "The system parent is gone. A system is inside another by membership only, and membership gives nobody a right. A system is reached by a role on it or on a location it is in."
refs: [4588, 3780, 4464, 4569, 4061, 3624]
---

- **Date:** 2027-01-01 | **Status:** Accepted | **Pages:** [core entities](/concepts/fleet/core-entities/), [relationships](/concepts/fleet/relationships/), [identity and access](/concepts/access/identity-access/), [health](/concepts/health-and-alarms/health/)
- **Decision:** A system has no parent. The upgrade turns each one into a membership with no slot, then drops the column, the API field and the CLI flag. A system is reached by a role on it or on a location it is in, and the people told about its alarms are the people who can open it. Making a system inside another adds it there, which takes `system:update` on the outer system. A name Omniglass makes for an inner system has the outer system's name in front, from the first system it joined. Joining or leaving never renames it.
- **Replaces:** the part of [ADR-4464](/developer/architecture/decisions/adr-4464/) that let a role on an outer system reach the systems inside it, and the part of [ADR-4569](/developer/architecture/decisions/adr-4569/) that left access, who is told and names on the parent; the part of [ADR-3624](/developer/architecture/decisions/adr-3624/) that had membership take over access; and the system parent in [ADR-4061](/developer/architecture/decisions/adr-4061/).
- **Context:** A system can be in several systems, so a single parent could not say where it is, and a second way of being inside gave two rules for each question (#3780). The upgrade gives nobody a right they did not hold and copies no role. It writes an audit line for each person or group whose role reached an inner system only through an outer one, and says whether a role on a location still does. Two inner systems with one name at one location get the outer name in front. A parent that would close a loop with the memberships is dropped and logged, and the membership stays. The upgrade rewrites no label, so a generated label can change the next time it is written. An `outer.$sys.name` address no longer resolves, while ids and links stay as they are.
