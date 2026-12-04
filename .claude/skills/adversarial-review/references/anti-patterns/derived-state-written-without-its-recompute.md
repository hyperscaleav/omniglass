## derived-state-written-without-its-recompute (fixed; found by the #3102 review)

- **Cue:** a write of a field a derived record reads (an alarm's `root_alarm_id` or `promoted_at`,
  which the recorded health's cause reads) on a path other than the one the derivation was built
  around (a delivery tick, a sweep, a backfill).
- **Failure:** the field moves and the derived record does not: the delivery tick rooted a racing
  alarm and committed with no health recompute, so the live read said impacted while the recorded
  series, which service levels read, kept the outage as the component's own.
- **Fix:** every writer of the field either recomputes in its transaction or marks the owner for a
  recompute that runs on its own (`markHealthDue`, internal/storage/alarm_correlation.go;
  `TestADeliveryThatRootsARaiseRecordsTheComponentImpacted`). Grep the field's writers when adding
  a reader that derives from it.
