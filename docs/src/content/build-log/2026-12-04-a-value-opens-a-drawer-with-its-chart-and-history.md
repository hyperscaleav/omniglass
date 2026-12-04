---
title: "A value opens a drawer with its chart and history (#3095)"
date: 2026-12-04
refs: [3095, 3061]
---

Clicking a Telemetry row, or its menu's History, now opens the value in a wide drawer addressed by
`?value=key` or `?value=key:instance`, with a time range of its own that starts from the page's.
Its header reads the value now, when it was last observed, its Source sentence, Alarm on this and
Show on Timeline. Every chart in it is one new primitive, `DrawerPlot`, over a time axis and a
nice-step value axis (`lib/axis.ts`): a metric's line, or for a key with instances a Range (the
median over a band) or Each instance's line; a property's strip, or a swimlane per instance under an
All share row. One cursor runs through every chart in the drawer, snaps to samples and transition
edges and names the edge it lands on, and steps from the keyboard. Pointing at an instance highlights
it in the chart and both tables. History is newest first, fifty rows a page: a metric's samples with
their change, a property's changes with how long each held. Closing closes the dialog first and
returns the focus to the row. History no longer switches to the Timeline; Show on Timeline does.
