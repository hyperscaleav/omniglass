---
title: "Every section of a detail page reads the one time range, opening on 24 hours"
date: 2026-12-03
status: Accepted
summary: "A system's or component's detail page reads one time range on every tab but Configure, and opens on the last 24 hours when none is given, reversing ADR-2741's 30-day opening for a system's Activity. The events and logs reads take since and until (RFC 3339), default to the last 24 hours when neither is given and answer since after until with a 400, as the health read does; the cap and newest-first order stay. Uptime stays the fixed 30-day availability KPI. The range primitive drops its explicit write and its 30-day history default."
refs: [2750, 2741, 2304, 2751, 3061]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [explore your fleet](/user-guide/basics/fleet/), [alarms](/user-guide/daily-work/alarms/)
- **Decision:** (#2750, ruled by the architect while reviewing #2745.) The events and logs reads of a
  component and a system take `since` and `until`, counted on the same range the health read takes:
  with neither, the last 24 hours measured on the database's clock; with only `until`, the 24 hours
  before it; `since` after `until` is a 400. The cap (200) and newest-first order are unchanged, and the
  outpost self-log read keeps its fixed 24 hours. The console's `OccurrenceList` reads the page range and
  labels itself from it ("4 in the last hour"). A component's Activity offers the picker the system's
  does, and every tab on both pages opens on the last 24 hours with no range in the address, so switching
  tabs never changes the window. `HISTORY_DEFAULT_RANGE` (30 days) goes, and with it the `explicit`
  write: no tab has a different default to tell a pick from. Uptime is unchanged from ADR-2741's
  amendment and #2751: the availability KPI over a fixed rolling 30 days, whatever range is picked.
- **Context:** ADR-2741 gave a system's Activity a 30-day opening and left its events and logs on a fixed
  24 hours, so one page showed "4 in the last 24h" under "of the last hour", and a component's Activity
  offered no picker at all. Two windows on one page cannot both be the page's.
- **Reverses:** ADR-2741's 30-day default for Activity, and its "events and logs keep their 24-hour
  lists for now".
