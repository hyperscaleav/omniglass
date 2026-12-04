---
title: "A combinable fold keeps its closed hours, invalidated by generation, and time_in_state keeps none"
date: 2026-12-04
status: Accepted
summary: "A combinable metric fold keeps each closed hour's partial per (rule, input, owner) in an ordinary logged table, current while its hour's generation (written by any late sample's insert, read before the hour's data) is unchanged, so each computation reads one row per closed hour plus its edge and open tail. time_in_state keeps none: the rollup is sparse, and a row per hour would cost a steady series more. Percentiles and `time_above` stay raw, their cost stated"
refs: [3103, 3187]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [calculations](/concepts/rules/calculations/), [storage](/developer/architecture/storage/), [workers](/developer/architecture/workers/)
- **Decision:** (#3103, the architect's ruling of 2026-12-04 that incremental folds ship in #3187.)
  1. **Kept hours, durable.** `calc_fold_hour` holds each closed UTC hour's combinable partial (count,
     sum, least, greatest, first and last and when they fell, first instant covered) per rule, input
     and owner: an ordinary logged table, no unlogged or in-memory state. A partial is its hour's
     alone, so a sliding window, a calendar rollover and a changed default window reuse it. A
     computation folds its partial edge hour and open tail as the whole read would, merges the kept
     hours, folds and keeps the hours it lacks, and drops its rows outside its span's whole hours, so
     a (rule, input, owner) keeps at most its window's hours. The rows cascade with the rule's inputs
     and the owner, go on a rule's reset and an owner's deselection, and the retention pass drops
     hours past every window.
  2. **Invalidation by generation, not by mark.** A late sample writes a new generation (a sequence)
     for its owner's key at its hour in `calc_fold_dirty`, in the insert statement; a series deleted
     whole writes one at `-infinity`; the trend compaction writes one for every dirty hour it takes,
     recomputed or dropped past raw retention, since the folds read that hour from its trend from then
     on. A fold reads the generations in a statement before any hour's data and keeps each partial
     with the hour's and the series-gone generation, each compared for equality, so a change committed
     after that read leaves a mismatch the next computation refolds. Taking the greater of the two was
     rejected: a sequence value is allocated when its statement runs, not when it commits, so a late
     sample's older value committed after a series delete's newer one would hide under it. Consumable dirty marks (the trend's shape) were rejected:
     several rules share one key's marks, and the first to clear one would leave the others stale.
     Deleting kept rows from the insert was rejected: it misses a partial another transaction is
     writing but has not committed.
  3. **The trend's lock and row, and a grace before an hour closes.** The fold marks are two columns
     on `metric_trend_mark`. The insert reads `metric_fold_announced()`, the later of the trend's and
     the folds' announced marks, under the trend lock (one row, one lock, as before), and reads the
     trend's own mark only for a sample late to the folds. The calc tick moves the announced mark once
     an hour, five minutes after the hour ends (longer than ingest's ordinary lag, so a sample of an
     hour's last minutes is on time and writes nothing), drains the inserts that read the old one
     (holding the metric inserts for at most the drain's 5 seconds, as a compaction's announce does),
     then moves the closed mark; a fold keeps only hours before it. A drain that times out is retried a
     minute later, logged, not on every one-second tick. A sample later than the grace writes one
     generation row per owner, key and hour, whether or not a fold reads its key: filtering on the
     enabled fold inputs was rejected, since a rule written while such an insert is open would not be
     seen by it, and the rule's first fold could keep the hour without the sample and no generation to
     say so. A generation is pruned once no kept row of its owner, key and hour is left and it is an
     hour old, so generations are bounded by the kept hours. A separate lock and mark row were rejected:
     a second lock and read on every insert.
  4. **time_in_state keeps none (a divergence from the ruling).** The ruling named time_in_state
     among the kept folds. Built and measured over six days (144 closed hours), a row per closed hour
     reads 144 rows every computation. The whole read, rollup rows and transitions counted, reads 16
     for a series that changed once a day, and 133 for one that changed every hour and a half: the
     time-in-state rollup is already sparse (a row only for an hour something happened in), so the
     whole read grows with the series' changes, not its hours, and reaches the cache's cost only when
     nearly every hour holds a change. The rollup read now takes the span's rows and the one carried
     in, not every row the series has kept.
  5. **Percentiles and `time_above` stay raw.** Neither merges per hour without a sketch (#3166); their
     cost is the window's samples, stated as a limit with its bound.
- **Context:** Before this, every fold recomputed its whole window each minute; since the compaction
  closes an hour a day after it ends, a month's mean read at least a day of raw samples per series
  plus 744 trend rows, on every owner, every minute. The kept path is held to the full recompute over
  fixed data in tests (cold, warm, a late sample before and after the compaction's mark, raw purged, a
  series deleted, a sliding window and a rollover), and the calc tick reports `calc-fold-count`,
  `calc-fold-rows` and `calc-fold-duration` so a scale lab measures one owner's fold cost.
