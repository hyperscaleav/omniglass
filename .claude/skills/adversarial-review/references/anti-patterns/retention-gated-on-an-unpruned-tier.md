## retention-gated-on-an-unpruned-tier (fixed; found reviewing #2887)

- **Cue:** a retention delete guarded by `not exists` over a tier that has no prune of its own
  (`metric_block`) or a window far longer than the lane claims (`metric_trend`, two years by default).
- **Failure:** the guarded rows are reclaimed only after the longer window, or never, while the code,
  the docs and the lane's window claim bounded growth. A test that clears the raw tier by hand and
  never folds a day or an hour passes anyway.
- **Fix:** gate on the tier the lane's window actually prunes and let the derived tiers go with the
  row (`PruneEndedInstances` in internal/storage/table_instances.go waits on the raw samples through
  `metricNewestRawSQL`; its trend hours and blocks cascade with the series), and test with a derived
  row present (`TestRetentionDropsAnEndedInstancesRowsAndKeepsALiveOnes`).
