---
title: "A metric's history pages through every sample in its range (#3111)"
date: 2026-12-04
refs: [3111, 3095, 3061]
---

The raw metric series read kept the newest 2,000 samples of an hours-back window of at most 720, so a
busy metric's drawer history stopped short and said so, and a range older than 30 days read empty.
The read now takes an explicit `from` and `to` (inclusive, any age within retention) and a `cursor`:
a full page carries `next_cursor`, and walking it to its absence returns every sample of the range
exactly once, newest first, even where several samples share one instant. The hours-back form is
untouched. The value drawer pages a metric's history to the start of its range and drops the "newest
2,000 samples" note. `TestListMetricSeriesRangePages`, `TestSeriesRangePagesOnTheWire` and the
`series-range-paging` demo pin it.
