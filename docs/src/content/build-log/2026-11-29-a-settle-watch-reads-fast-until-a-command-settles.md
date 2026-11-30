---
title: "A settle watch reads a command's target fast until it settles (#2891)"
date: 2026-11-29
refs: [2891, 2877]
---

By the architect's ruling of 2026-11-29. **A delivered command watches its target.** A command with
a target and a settle window is delivered with a settle watch: each task that emits its target on the
component's endpoints on the delivering outpost, read every second until issue plus the window, never
faster than a `min_interval` the poll may declare (a new optional poll field, above zero and no slower
than its schedule). The outpost arms the watch once the command runs; its dispatcher pulls the task's
next due in to the watch's next read, keeps the poll's own slots where they were, and holds one due
per task, so two commands on one poll share one watch (the later end, the faster interval) and a watch
read never doubles a scheduled one. Past the watch's end the poll is on its own cadence again.

**The shipped 30 s walk sees a 5 s reboot.** Watch reads are complete reads landed through the normal
batch, so the table confirmation and the through-off check work unchanged: a `set-outlet` reboot on
the shipped `ferrite-pdu-snmp` now sees the outlet off and then on and settles within seconds, where
before it mostly timed out. The outpost learns nothing of settlement, so a watch reads to its end.
