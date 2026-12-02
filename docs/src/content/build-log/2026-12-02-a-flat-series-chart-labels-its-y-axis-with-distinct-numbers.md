---
title: "A flat series' chart labels its y axis with distinct numbers (#2454)"
date: 2026-12-02
refs: [2454]
---

The timeseries chart wrote its three y ticks with one decimal below 100 and none above. A series
that has not changed in the range draws a padded domain only a few percent of its value wide, so the
three ticks rounded to the same text: `2.0 / 2.0 / 2.0` on an occupancy count. The domain was always
right; only the label precision was fixed.

`tickLabels` in `web/src/lib/chart.ts` (the pure core) now starts from that base precision and adds
decimals until every tick reads differently, up to six, so a flat count at 2 reads `1.97 / 2.00 /
2.03`. A span wide enough to tell the ticks apart keeps the old labels. The chart shell draws what
`tickLabels` returns, for both the raw and the bucketed read. Nice-number tick placement and axis
units are unchanged and out of scope.
