## watermark-at-the-newest-id (fixed for both rule reconciles; found by #3650 and #3652)

- **Cue:** a pass that reads rows of a sequence-fed table "since its watermark" and then moves the
  watermark to the newest id it saw (`select max(id)`, a sequence's last value), while the
  transactions writing that table can still be open when the pass runs.
- **Failure:** an id is taken when the insert runs, but the row is seen only when its transaction
  commits. A landing that took id 541 and is still open when id 548 commits is invisible to the pass;
  the watermark moves to 548, and when 541 commits it is below the watermark for good. The system
  rule reconcile skipped such rows, so a member's fault whose due mark was also lost was never
  evaluated and its whole alarm was missing (#3590). Rereading a fixed overlap (the last two passes)
  only narrows it: a transaction open longer than the overlap is still missed.
- **Fix:** move the watermark only to an id every transaction that could own a row at or below it has
  ended (a snapshot's `pg_snapshot_xmin` at or past the `pg_current_xact_id` of the pass after the one
  that saw the id; not its `pg_snapshot_xmax`, which is one past the newest finished transaction and can
  be an open one's own id, #3710), and note the rows read above the
  watermark so the next pass reads only the late ones: `reconcileHorizon`
  (internal/storage/reconcile_horizon.go), used by `reconcileStandardMarks` and `ReconcileEventRules`,
  pinned by `TestTheReconcileReadsARowThatCommitsAfterAHigherOne` and
  `TestTheReconcileEvaluatesAMetricSampleThatCommitsAfterTwoPasses`.
