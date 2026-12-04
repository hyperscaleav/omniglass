---
title: "The Telemetry docs are audited, the dead code is gone, and the Timeline shares the value palette (#3098)"
date: 2026-12-04
refs: [3098, 3061]
---

The design-system page now lists the six telemetry primitives in one table (`FlatTable`, `Menu`,
`TelemetryTrend`, `lib/state_palette`, `DrawerPlot`, `ValueDrawer`), and the visualization inventory
retires the metrics grid row. Nothing in the docs sends a reader to a component's Activity tab any
more: the command walkthroughs and the commands admin page point at the Timeline's Commands lane.
The metrics grid, `lib/system_history.ts`, `systemAlarms`, and the unused instance helpers
(`staleTables`, `expiryWords`, `instanceValueText`) are deleted. The Timeline's Properties lane drew
its own alternating grey bands; it now draws in `lib/state_palette`, so a property's value is one colour
in the Telemetry list, the value drawer and the Timeline. The `fleet-history` shot masks the Timeline
whole, and its steps spec now tests the step grammar alone.
