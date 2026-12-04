---
title: "A location's health drill-down names only the systems its reader can open"
date: 2026-12-02
status: "Folded into [Health](/concepts/health-and-alarms/health/)"
summary: "GET /locations/{name}/health lists the systems beneath the location that the caller's system:read admits, so it names exactly what the system list and get serve, whatever grant shape admitted the location. The verdict stays the location's own, folded over every system beneath it, the same for everyone who may read the location."
refs: [2487, 1774, 2459]
---

- **Date:** 2026-12-02 | **Status:** Folded into [Health](/concepts/health-and-alarms/health/) | **Pages:** [identity and access](/concepts/access/identity-access/#scopes-and-scope-operators), [health](/concepts/health-and-alarms/health/#reading-health)
- **Decision:** A location's health read takes two scopes: its `location:read` admits the location,
  and its `system:read` decides the drill-down. A system beneath the location that the caller cannot
  list or open is never fetched, so never named. The verdict is the location's own health, folded
  over every system beneath it whether the caller may open it or not, so it can read worse than every
  system the drill-down shows.
- **Context:** The drill-down named every system beneath the location with no system-tier filter.
  Since #1498 a `subtree` location grant reaches the systems placed under it, so for that shape the
  two agreed (#1774); a `self` location grant is a leaf-lock that reaches no system, so its holder read
  annex's health naming `av` while `GET /systems` listed nothing and `GET /systems/av` was a 404: a
  name and a verdict disclosed to a caller who could not open the system (#2487). Filtering by the
  system read scope closes it for every grant shape, present and future, rather than for `self`
  alone. The verdict is kept whole because it is a fact about the location, which the caller may read,
  and because the report's recorded transitions and `carried_in` trace that same whole health: a
  verdict over the shown systems alone would contradict the history printed beside it. It is the
  rule a system's report already follows for its members
  ([ADR-2459](/developer/architecture/decisions/adr-2459/)).
- **Not chosen:**
  - **The verdict over the shown systems only.** It would hide an impaired system's effect, but the
    location's recorded transitions would still show the edge, so the report would disagree with
    itself, and the location would read differently to two callers who both may read it.
  - **A self location grant reads the systems placed exactly at its location.** It widens a
    deliberate leaf-lock (`TestTheCrossTierReachIsOnlyASubtreeLocationGrants`) to close a leak the
    filter closes without widening anything, and leaves the next grant shape that reads a location
    without its systems open to the same leak.
- **Amended (#3040):** the rule reaches every field that names a related row, on every read
  ([ADR-3040.2](/developer/architecture/decisions/adr-3040-2/)).
