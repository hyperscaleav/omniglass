---
title: "A ratio reads as a percent through one formatter (#3089)"
date: 2026-12-03
refs: [3089, 3061]
---

A value whose unit is `ratio` now reads as a percent (0.04 reads 4%) through one formatter,
`web/src/lib/value_format.ts` (`formatValue`, `displayUnit`, `valueWords`): none at or above 10%, one
decimal from 1%, and two significant figures under 1%, so a small loss is neither rounded to a healthy 0
nor inflated (0.0002 reads 0.02%, 0.0006 reads 0.06%). Platform health's `lossPercent` is now a call into
it and reads the same figures as before. The component page's vitals and instance table, the metrics grid
card and the timeseries chart (end label, crosshair readout and y axis) use it. The chart's `unit` prop is
now the bare unit; the chart spaces it itself. Any other unit renders as before. The timeline overlay's readout, an
endpoint's last poll reads and the poll test still print a ratio raw.
