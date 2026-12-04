---
title: "The Timeline's Properties and Metrics lanes start on starred keys, and Pick offers what changed (#3061)"
date: 2026-12-04
refs: [3061, 3069]
---

The Properties and Metrics lanes no longer fill themselves with every property that changed or every
metric an alarming rule watches. A lane starts on the keys the driver stars (`starredKeys` in
`lib/lane_picks.ts`, which returns none until driver stars land in #3069), so today it shows its header,
a count of 0 and Pick. Pick lists what changed in the range ("N changed in this range"), one click to
add each and an Add all changed action; the Metrics lane offers the metrics an alarming rule watches the
same way. The picks live in the page's address (`?properties=`, `?metrics=`) the way the Telemetry list's
grouping does, and in a blade's own state. A change is now a value that differs from the one before it:
`changedPropertyKeys` reads the same bands every view draws, so a series' first reading in the range, and a
repeat of the value held, never count as one.
