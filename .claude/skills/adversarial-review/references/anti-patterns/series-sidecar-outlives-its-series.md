## series-sidecar-outlives-its-series (fixed; found by the #3091 review)

- **Cue:** a new table keyed by a series' identity (owner, type, instance, observer) with no
  foreign key to the series' rows, beside an existing prune or delete that removes those rows by
  the same identity.
- **Failure:** the prune drops the series and leaves its sidecar row behind. The property observed
  stamp (`property_observed`) cascades on its owner and type, but an ended table instance is pruned
  by `PruneEndedInstances`, which deleted the instance's property rows and kept their stamps. A
  driver whose identities rotate leaves a stamp per identity it ever read, and the table grows
  without bound while nothing reads the orphans.
- **Fix:** delete the sidecar in the same statement as the rows it describes (a `stamps as
  (delete ...)` CTE beside `props`, `internal/storage/table_instances.go`), and hold it in the prune's
  own test (`TestRetentionDropsAnEndedInstancesRowsAndKeepsALiveOnes`).
