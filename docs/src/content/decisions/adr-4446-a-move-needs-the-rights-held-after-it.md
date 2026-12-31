---
title: "A move needs the rights held after it"
date: 2026-12-30
status: "Accepted"
summary: "Moving something needs the rights you would have over it after the move. The check compares every permission the caller's grants give, over everything that comes along, before and after the write. Creating something is not a move. Extends ADR-0088"
refs: [4446]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#what-a-move-needs), [core entities](/concepts/fleet/core-entities/), [entities](/user-guide/fleet-setup/entities/), [API design](/developer/architecture/api/)
- **Context:** where a system, a component or a location sits decides which grants reach it. Moving is its own
  permission ([ADR-0088](/developer/architecture/decisions/adr-0088/)). This adds what the person who moves
  something must hold over it.
- **Decision:** moving something needs the rights you would have over it after the move.
  1. **Every permission, over everything that moves.** That is the thing itself, what is inside it, and the
     components that take their location from a system that moves. The permissions are the ones routes ask for, so
     a new one counts from its first route.
  2. **A change of system is a move** for a component with no location of its own: joining its first system, a new
     primary system, leaving one, or the delete of its primary system.
  3. **One check in the Storage Gateway,** inside the write and under its lock. A test reads the source, so a new
     write that changes where something sits has to ask.
  4. **The refusal is a 403 that names no row.** Some of what would move may be out of the caller's sight.
  5. **Creating something is not a move,** and keeps its own checks.
- **Rejected:** asking for one chosen permission at both ends: a list to keep, and it says nothing about the rest.
  A check in each handler: a new route could forget it.
- **Breaking:** a move that would add to what the mover may do is refused. Someone who holds the same rights at both
  ends can make it.
- **Amended ([ADR-4464](/developer/architecture/decisions/adr-4464/)):** every membership counts, so every component in a system that moves counts too, with a location of its own or without. Joining, or creating a component in, any system is held to the check in the same way.
