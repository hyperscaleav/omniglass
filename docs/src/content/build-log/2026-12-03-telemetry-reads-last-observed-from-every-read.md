---
title: "Telemetry's Last observed reads observed_at from every value read (#3091, #3094)"
date: 2026-12-03
refs: [3091, 3094, 3061]
---

The Telemetry list's Last observed column now reads the `observed_at` that the metric, property and
reachability reads serve, through the same one accessor (`lib/last_observed.ts`): a property reads as
seen at its last delivery and a probe's result at its last run, not when either last changed. The
per-metric newest-sample reads that stood in for a single-series metric's time are gone: a value whose
read carries no time shows a dash.
