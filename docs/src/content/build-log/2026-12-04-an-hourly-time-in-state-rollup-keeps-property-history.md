---
title: "An hourly time-in-state rollup keeps property history past its retention (#3169)"
date: 2026-12-04
refs: [3169, 3103]
---

The architect's tier-aware ruling on named windows (#3103) reads a long availability window from a
rollup rather than from transitions, which are kept only 90 days. This lands the rollup: a new table,
`property_state_trend`, holds per property series, value and UTC hour the seconds the series held the
value, exact to the microsecond, from its observed and calculated transitions. It is sparse: a series
has rows only for the hours something happened to it, each row says whether its value was held as the
hour ended, and an hour without a row holds that value whole, so the table grows with the transitions
rather than with the hours, which matters at the 3,000-system scale over a two-year trend window. The
retention pass closes its hours a day after they end, as it closes the metric trends, and keeps them
`retention.trend_days`, each series keeping its newest hour before the cutoff as the carry into the
first hour kept. A statement trigger on `property` marks the closed hour a late transition lands in,
whatever path wrote it, and the next pass folds that hour again together with every closed hour up to
the series' next transition, which is how far the late value held. A delete that leaves a series no
transition records its end, so an ended table instance stops counting its last value. The property
prune now waits for the rollup's mark. A gateway read answers a span's whole compacted hours per value
and says which hours it answered; wiring it into the `time_in_state` fold is the next half of the
slice. Tests pin the seconds per value per hour (a sub-second transition included) and the
transition-free hours read whole, a late transition re-folding through the next transition, a
transition in flight waited for, a series' end, the rows leaving with the trend window around their
carry, the read's sums and marks, and the property prune holding back. No demo: this half adds no API
or CLI surface.
