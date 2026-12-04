---
title: "An hourly time-in-state rollup keeps property history past its retention (#3169)"
date: 2026-12-04
refs: [3169, 3103]
---

The architect's tier-aware ruling on named windows (#3103) reads a long availability window from a
rollup rather than from transitions, which are kept only 90 days. This lands the rollup: a new table,
`property_state_trend`, holds per property series, value and UTC hour the seconds the series held the
value, exact to the microsecond, from its observed and calculated transitions, with the value carried
into an hour counted from the hour's start and an hour with no transition held whole. The retention
pass closes its hours a day after they end, as it closes the metric trends, and keeps them
`retention.trend_days`. A statement trigger on `property` marks the closed hour a late transition lands
in, whatever path wrote it, and the next pass folds that hour again together with every closed hour up
to the series' next transition, which is how far the late value held. The property prune now waits for
the rollup's mark. A gateway read answers a span's whole compacted hours per value and says which hours
it answered; wiring it into the `time_in_state` fold is the next half of the slice. Tests pin the
seconds per value per hour (a sub-second transition included), a late transition re-folding through
the next transition and to the newest closed hour when none follows, the rows leaving with the trend
window, the read's sums and marks, and the property prune holding back. No demo: this half adds no API
or CLI surface.
