## generation-max-across-out-of-order-sequences (fixed; found reviewing #3103)

- **Cue:** a cache or snapshot kept with "the newest change I saw" as the greatest of several
  sequence values (`max(gen)` over rows, `greatest(a, b)`), compared against the same greatest later
  to decide it is still current.
- **Failure:** a sequence value is taken when its statement runs, not when its transaction commits,
  so values commit out of order. A late sample's insert takes 60 for its hour and stays open; a
  series delete takes 61 for the whole key and commits; a fold reads the greatest, 61, and keeps the
  hour without the sample. The sample then commits, and the greatest is still 61: the kept hour
  matches forever and the fold reads a value the data no longer holds. A test that never holds the
  first transaction open across the second never sees it.
- **Fix:** keep each source's value apart and compare each for equality, never a maximum across
  sources. A kept fold period stores every hour's generation as a list (`calc_fold_hour.gens`, each
  `gen * 32 +` the hour's offset, built by `foldGensSQL`) and the key's series-gone generation apart
  (`series_gen`), written by `foldFillSQL` in the statement that reads the period's data and compared
  as a whole by `readKeptHours` (internal/storage/calc_fold_cache.go); one row's value is safe, since
  its updates are ordered by the row lock and every committed update changes it. Pin it with a test
  that holds the older value's transaction open across the newer one and a read
  (`TestCalcFoldKeptHourSeesALateSampleCommittedAfterASeriesDelete`).
