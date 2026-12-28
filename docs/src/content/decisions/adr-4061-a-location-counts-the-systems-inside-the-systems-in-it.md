---
title: "A location's health counts a system inside another"
date: 2026-12-28
status: Accepted
summary: "A system inside another, with no location of its own, is where the outer one is, and that location's health now counts it, at any depth, live and recorded. A new parent for such a system therefore moves health, which ADR-0088 and ADR-0092 said it never does. A move recomputes both locations and locks the health of every system it carries along. Health recorded before this is put right by a new transition when a server starts; no old row changes."
refs: [4061, 4030, 3888, 3331, 1562, 642]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [health](/concepts/health-and-alarms/health/#a-location-rolls-up-from-its-children),
  [the fleet](/user-guide/basics/fleet/)
- **Decision:** (#4061; amends [ADR-0088](/developer/architecture/decisions/adr-0088/),
  [ADR-0092](/developer/architecture/decisions/adr-0092/) and [ADR-1562](/developer/architecture/decisions/adr-1562/).)
  1. **One rule for where a system is.** [ADR-3888](/developer/architecture/decisions/adr-3888/) says a system inside another, with no
     location of its own, is where the nearest system above it with a location is. A location's health uses that
     rule, in the live read and in the recorded one.
  2. **A new parent can move health.** The two older decisions said a system's parent never does. It does when the
     system has no location of its own, because the system is then somewhere else. The location it left and the one
     it joined are both recomputed. A move that leaves the system where it was still recomputes nothing.
  3. **The locks.** A move takes the health lock of every system it carries along, with the moved one's, before any
     location's. A change of an inner system's health holds that system's lock while it works out the location, so it
     is wholly before the move or wholly after it, and no location misses it. A system made inside another takes the
     lock a move holds, so it cannot slip in while one runs.
  4. **Health already recorded.** Each server, once in its life, recomputes the locations that hold a system inside
     another, the ones recorded as less than healthy, and the ones above them. The second group is there because an
     older server can move such a system away and leave its old location recorded out. It adds a transition where the last recorded health is wrong. The history
     before that stays as it was recorded.
- **Context:** Explore listed the inner system at the outer one's location, and that location could still read
  healthy while the inner system was down. The architect ruled on 2026-12-28 to fix it in the health code of today and not
  wait for the health epic ([#3331](https://github.com/hyperscaleav/omniglass/issues/3331)).
- **Not chosen:** storing each system's place on its row. Every move of an outer system would have to rewrite the
  rows of all the systems inside it, and a missed one would be wrong with nothing to show it. Also not chosen: a one-time
  migration for the recorded health. While a server is replaced, an older one can still record the old answer after
  the migration has run; a check at each start puts that right too.
- **What stays as it was:** being inside another system does not by itself move the outer one's health.
