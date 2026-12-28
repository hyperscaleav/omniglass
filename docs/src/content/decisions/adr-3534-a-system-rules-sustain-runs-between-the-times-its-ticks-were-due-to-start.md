---
title: "A system rule's sustain runs between the times its ticks were due to start"
date: 2026-12-28
status: Accepted
summary: "A system event rule's sustain starts at, and is checked against, the time its tick was due to start, on the database's clock, not the moment the tick reached the rule; so it ends on the first tick at or after its due time instead of a second later"
refs: [3534, 3356, 3454]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [time](/developer/architecture/time/#a-system-rules-sustain-runs-from-tick-to-tick), [alarms and actions](/concepts/health-and-alarms/alarms-actions/)
- **Decision:** a system event rule's sustain is timed from tick to tick (architect, 2026-12-28). Its start
  and its due check both use the time the tick was due to start. A tick that starts after later ticks were
  due uses the newest of them. The time is the database's: a server measures only how late it is on its own
  clock. The due times one server uses are whole ticks apart, set again only when the clocks drift by about
  20 ms or the database's clock is set. A sustain never restarts at an earlier time when another server's ticks fall at
  another moment.
- **Context:** the tick reaches the system rules after its other work, and read the clock then. The tick that
  sees a change does extra work, so it reaches the rule late. The tick that should end the sustain does less work,
  so it reaches the rule sooner. It usually read a time a few milliseconds before the sustain was over, so the rule
  waited one more tick. On the evaluation bench, 57% of system rules acted a tick late (#3454). The cost taken on: counted from the moment the first tick reached the
  rule, a sustain can end sooner by as much as that tick ran late, a fraction of a second as a rule and about
  a second at most.
- **Rejected:** calling a sustain over when it is due within half a tick of now, which fires before the
  sustain is over on every clock; and a fresh estimate of the due time each tick, which is off by the time
  the read of the clock took, so the same milliseconds decide again.
