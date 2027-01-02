---
title: "A location counts a system inside another only when the outer one is elsewhere"
date: 2027-01-01
status: Accepted
summary: "A location counts a system placed there, unless a system it is a member of is at the same location. Then only the outer one counts. Amended by #4588: there is no system parent."
refs: [4061, 4569, 3645]
---

- **Date:** 2027-01-01 | **Status:** Accepted | **Pages:** [health](/concepts/health-and-alarms/health/)
- **Decision:** A location counts a system placed there, unless a system around it is at that same location. "Around" is its parent, or any system it is a member of, in a slot or not. An outer system with no location of its own is where its parent is. An inner system at a different location still counts there. Only the systems directly around it are asked. The live read and the recorded health use one test, and a new parent, a move, or a system added or taken out works the locations out again.
- **Context:** An inner system counted twice at a location: on its own, and again through the outer one. So a fault the outer system rode through still marked the location. Every inner system now holds its own location ([ADR-4569](/developer/architecture/decisions/adr-4569/)), which would have made each of them count on its own. Recorded history is not rewritten. Where a location's last recorded health is now wrong, the server appends the right one at start. The architect ruled this on 2026-12-28.
- **Amended (#4588):** a system has no parent, so "around" is only the systems it is a member of, and an outer system with no location of its own is at none ([ADR-4588](/developer/architecture/decisions/adr-4588/)).
