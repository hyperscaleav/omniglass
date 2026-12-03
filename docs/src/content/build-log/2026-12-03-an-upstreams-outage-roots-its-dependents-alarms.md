---
title: "An alarm under an upstream's outage is consequential, and pages nobody (#3100)"
date: 2026-12-03
refs: [3100, 2895, 1318]
---

`alarm` gains `root_alarm_id`. A pure function (`internal/correlate`) names a component's root: the
nearest upstream in outage over every kind of dependency edge, the earliest at one distance, a chain
flattened to one root, cycles finite. A raise is judged when it opens, and an alarm that can explain
others judges every open alarm downstream of its component again, so a child already open when its
parent fails becomes its consequence. A consequential alarm's raise is written `suppressed` with a neutral
reason (the root resolved at read time, within the reader's scope), on every channel, through ADR-1318's seam; its clear is suppressed only when its raise was. The
delivery tick judges a queued raise again before it sends, so two raises racing do not page twice.
Alarm reads carry `consequential` and `root_alarm`, the root named only within the reader's
component read. A down switch with three displays behind it now writes one live notification.
