---
title: "A calc input folds a metric over a window from hourly trends (#3170)"
date: 2026-12-04
refs: [3170, 3103]
---

The fourth slice of named windows (#3103) folds metrics. A fold input on a metric key binds one number:
`avg`, `sum`, `count`, `min`, `max`, `first`, `last` or `rate` (last less first per second), which
combine across hours, so an observed series reads its hourly trend row for each whole compacted hour of
the span and its samples only for the partial hours at the edges, the hours not yet closed and an hour a
late sample has dirtied; each hour is read once, and the result equals the same fold over the samples,
proven over fixed data with the compacted hours' raw rows purged. A month's mean now outlives the 14 days
samples are kept. `p50`, `p95`, `p99` and `time_above(<number>)` cannot be rebuilt from trends, so they
read the samples alone and are refused at write past the samples' retention (#3166 adds per-hour
partials). A trend row now records when its first and last samples fell (ADR-3170), so first, last and a
rate place a trend hour exactly against another series' samples. The tier refusal names the fold and the
setting that limits it: `retention.trend_days` for a combinable fold, `retention.metric_days` (or the
type's own) for a raw-only one, and the samples' retention for a key a calc rule writes.
