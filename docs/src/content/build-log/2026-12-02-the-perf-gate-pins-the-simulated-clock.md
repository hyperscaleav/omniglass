---
title: "The perf gate pins the simulated clock (#2874)"
date: 2026-12-02
refs: [2874]
---

The gate's property-row figure moved with the hour it was run in. The lab calendar gives the
corporate rooms office hours (08:00 to 18:00 UTC) and properties are written only on change, so four
gate runs on 2026-11-28 read 0.15, 0.49, 0.00 and 0.00 property rows a minute per system purely from
when they started. `--sim-clock-offset` existed only on `lab run`; `lab perf check`, `lab perf
baseline` and `lab measure` never set it.

Each lab those commands bring up now gets an offset that puts its simulated clock at 10:05 UTC at
bring-up, computed from the real clock at that moment by the shortest way round (within 12 hours, so
the simulated date stays the real one's neighbour and the stamps a lab writes stay near real time).
10:05 is well inside the hours and leaves 25 minutes before the next half-hour boundary for the
bring-up, warm-up and window. The pin is a time of day, not a date: a weekly scripted problem still
depends on the weekday a run lands on, which this change leaves alone.

A baseline records the pin in its inputs (`sim_clock`), a check brings its labs up on the baseline's
pin, and a run pinned elsewhere than its baseline (including a series from before the pin, against a
pinned baseline) is invalid and not compared. The two committed baselines predate the pin, carry none,
and keep checking unpinned until they are regenerated; the property-row figure stays gated as it was.
That re-baseline is its own step, as the ticket's out-of-scope says.
