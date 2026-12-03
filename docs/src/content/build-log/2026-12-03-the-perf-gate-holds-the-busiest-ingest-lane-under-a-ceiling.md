---
title: "The perf gate holds the busiest ingest lane under a ceiling and fails a growing backlog (#1896)"
date: 2026-12-03
refs: [1896]
---

The 3,000 soak's ingest lane ran at 85 % busy and saturated when a batch grew about 18 % costlier,
and nothing in the perf gate would have said so before it shipped: the gate compared costs with a
baseline but held no headroom. `lab perf check` now fails a run whose busiest ingest lane spends more
than 70 % of its window landing batches (`consumer_lane_busy`, a new ceiling class, on any host), and a
run whose telemetry stream backlog rose at every report across the window by more than ten seconds of
the fleet's batches (`ingest_backlog_growth`, exact). `lab measure` prints the backlog as its own row
(`ingest backlog`, `ingest_backlog` in the JSON). ADR-1896.2. Tests: `TestBacklogTrend*`,
`TestComparePerfLaneBusyGatesAgainstItsCeiling`, `TestComparePerfGrowingBacklogFails`,
`TestGenerateBaselineRefusesALanePastTheCeiling`, `TestScaleReportReadsTheIngestBacklog`.
