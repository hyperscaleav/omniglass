---
title: "A trend row records when its first and last samples fell"
date: 2026-12-04
status: Accepted
summary: "metric_trend gains first_ts and last_ts, the instants of its hour's first and last samples, so a calc fold over a window (#3103) places a trend hour's first and last against other series' samples and a rate divides by the exact seconds between them. 16 bytes a row: 3,850 bytes per series per day, was 3,482. A row folded before them reads its hour's start and end."
refs: [3170, 1276, 3103]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [storage](/developer/architecture/storage/), [calculations](/concepts/rules/calculations/)
- **Decision:** `metric_trend` (ADR-1276) gains two nullable columns, `first_ts` and `last_ts`, the
  instants of the hour's first and last samples, written by the compaction and its recompute beside the
  other aggregates (`min(ts)`, `max(ts)`). A reader of a row folded before the migration takes the hour's
  start for `first_ts` and its last instant for `last_ts`.
- **Context:** the epic's ruling made `first`, `last` and a rate from them combinable across hours, read
  from the trends for whole hours. A rate is the last sample less the first over the seconds between
  them, and a trend row did not say when in its hour either fell, so a month's rate read from trends
  would be off by up to an hour at each end. An owner can also hold more than one series of a key (two
  sources, or an observed series beside a calculated one), and the span's first or last sample is the
  earliest or latest across them: placing a trend hour's first and last by their own instants orders them
  against another series' samples exactly, where the hour's bounds could not. The alternative, reading
  every such span from the samples, would bound these folds by raw retention, which the ruling lifted.
  The cost is 16 bytes a row, measured at 3,850 bytes per series per day after VACUUM against 3,482
  before (`TestTrendFootprint`, its bound raised to 4,000).
