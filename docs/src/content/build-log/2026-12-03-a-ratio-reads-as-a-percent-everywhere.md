---
title: "A ratio reads as a percent everywhere (#3089)"
date: 2026-12-03
refs: [3089, 3061]
---

Every value whose unit is `ratio` now reads as a percent (0.04 reads 4%) through one formatter,
`web/src/lib/value_format.ts` (`formatValue`, `displayUnit`, `valueWords`): one decimal under 10%, none at
or above, and a small nonzero loss keeps two significant figures so it is never rounded to a healthy 0
(0.0002 reads 0.02%). Platform health's `lossPercent` is now a call into it, and the metrics grid card and
the timeseries chart (end label, crosshair readout and y axis) use it. The chart's `unit` prop is now the
bare unit; the chart spaces it itself. Any other unit renders as before.
