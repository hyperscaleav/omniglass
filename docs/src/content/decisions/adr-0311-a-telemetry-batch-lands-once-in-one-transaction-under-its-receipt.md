---
title: "A telemetry batch lands once, in one transaction under its receipt"
date: 2026-10-26
status: "Accepted, amended (#1582, #1637, #1896, #1928, #3765)"
summary: "The ingest consumer lands each batch (its log lines and its three sample lanes) in ONE transaction that first inserts the batch's receipt, keyed by its subject and Nats-Msg-Id (`telemetry_receipt`): all or nothing, and an id that already landed writes nothing, so a redelivery after a lost ack, a consumer that died after its commit, or a publisher's retry past the stream's duplicate window lands each row once, log lines included. The property lane's transition guard moves into the insert as a conditional write held per series by a transaction lock (the #455 ruling, ratified with the lock it needs under READ COMMITTED), so concurrent batches never write a consecutive duplicate; the guard still needs each publisher's batches to land in order, which the consumer holds with one batch in flight (a refused batch dropped at once, a transient failure redelivered before anything behind it). Receipts are kept 24 hours. The `(series, ts)` natural key is not the mechanism. **Amended (#1582):** a node lands one batch per tick carrying a group per task, under one receipt; a refused group drops only itself and its siblings land. **Amended (#1637):** the batch is the spool's flush window, not a tick. **Amended (#1896):** the one batch in flight is per partition of the node's name, so order holds per node. **Amended (#1928):** the endpoint's freshness stamp moved inside the transaction. **Amended (#3765):** the property series share 1,024 locks, picked by their owner"
refs: [311, 455, 457, 430]
---

- **Date:** 2026-10-26 | **Status:** Accepted | **Pages:** [messaging](/developer/architecture/messaging/), [workers](/developer/architecture/workers/), [storage](/developer/architecture/storage/), [nodes](/architecture/nodes/), [metrics and properties](/concepts/telemetry/properties/)
- **Decision:** (#311, with #455's ruling and #457's pin folded in.)
  1. **One transaction per batch.** The consumer derives a batch's rows (pure, as before) and lands
     them through one gateway call, `LandBatch`, that writes the node's self-logs, the component's
     log lines, and the metric, event and property lanes in one transaction, retried whole on a
     deadlock abort. A row the gateway refuses fails the batch, so no sink's rows are left behind for
     the redelivery to write a second time.
  2. **The receipt makes it idempotent.** The transaction's first statement inserts the batch's id
     into `telemetry_receipt` (`ON CONFLICT DO NOTHING`); a conflict means the batch already landed,
     and nothing is written. The id is the subject the batch arrived on and its `Nats-Msg-Id`
     ([ADR-0453](/developer/architecture/decisions/adr-0453/)),
     so a publisher can claim only ids under its own subject; a batch with no id is keyed by its
     stream sequence under the stream's creation time, which holds across its redeliveries though not
     across a publisher's retry. Two deliveries of one batch at once serialize on the receipt's key.
     The endpoint's freshness stamp (#933) stays after the transaction, so it adds no lock to it.
  3. **The transition guard is the insert's condition.** A property row is inserted only where the
     series' latest row (by `ts`, then `id`) does not hold the same value, and the batch first takes
     a transaction-scoped advisory lock per property series it writes, in sorted order and before any
     mark or rule lock, so the condition reads the committed latest. #455 ruled the conditional write;
     a conditional insert alone still races under READ COMMITTED (each transaction's statement
     snapshot misses the other's uncommitted row), so the lock is what makes it hold under concurrent
     dispatch. The lock stops duplicate rows; it does not order them. Dropping a value equal to the
     latest is right only if a series lands in the order it was observed (a successor landing first
     is judged against the wrong latest, and the late batch then leaves the series on a value the
     device had left), so the consumer keeps one batch in flight (`MaxAckPending` 1): a batch whose
     landing fails transiently is redelivered, after a growing delay, before anything behind it,
     and one the gateway refuses outright (its owner gone, its key's writer class refusing the
     writer, a value Postgres refuses as data or by a CHECK) is dropped at once rather than holding
     the rest; a foreign key or not-null failure is redelivered, since a row the batch referenced
     may have been deleted under it and the redelivery lands what remains. The cost is stated: a
     batch failing transiently pauses the lane for its backoff, at most five seconds across its
     redeliveries before it is dropped. A
     concurrency pool would need sequencing per publishing subject to keep the same order.
  4. **Receipts are kept 24 hours** and pruned by the server hourly, in chunks. That is far past the
     stream's redelivery, and past a node's retry of a batch it could not ship, which its spool drops
     after 12 hours ([ADR-0453](/developer/architecture/decisions/adr-0453/));
     a copy arriving after it (a push sender's own replay a day later) would land again, the one
     stated residual.
  5. **The shipped registries are disjoint by name** (#457): the boot seed refuses to seed a name two
     of the metric, property and event registries share, and a unit test pins the shipped YAML.
  6. **The batch keeps the platform's lock order, and nothing it carries can fail it.** It takes every
     lane's event rule rows FOR SHARE and then every lane's calc marks before any lane writes, so it
     never holds a lane's series or health lock while waiting on another lane's rule row (a rule
     edit takes the row and then health). And since one refused value fails every row, the gateway
     replaces a NUL in every lane's text and jsonb before the insert, as the log-line lane already
     did.
     **Amended (#3309, #3359):** the production landing takes no event rule rows and evaluates no rule; it takes the instance-cap lock, the calc marks, then the property series' transition locks, and the due marks last, in one sorted order just before commit ([storage](/developer/architecture/storage/)), and the holder's pipeline evaluates the rules on the tick ([ADR-3359](/developer/architecture/decisions/adr-3359/)). Only the bench's per-mark-serial reference takes the rule rows.
- **Context:** The consumer wrote its sinks in separate transactions and acked once, so a failure after
  an earlier sink committed rewrote it on each of up to five redeliveries, and `log_line`, written
  first, multiplied with every one. Two fixes were on the table (#311): one transaction, or
  `ON CONFLICT DO NOTHING` on a natural key. The natural key cannot be the mechanism: `log_line` has
  none (a device emits identical lines in one instant), and the proposed `(owner, key, instance, ts)`
  omits provenance, so an observed row confirming an intended one in the same instant would be
  silently dropped. One transaction alone fixes a partial failure but not a duplicate delivery of a
  batch that already committed (an ack lost, a consumer dying between commit and ack, a node's retry
  past the stream's window), so the transaction carries a receipt: one row per batch rather than a key
  per row, which covers every sink at once and keeps the sample tables free of a uniqueness index the
  partitioning work (#420) would have to carry. The pages' earlier "idempotent on `(series, ts)`" is
  superseded by the per-batch receipt.
- **Amended (#1582): a node lands one batch per tick, not one per task, and a refused group drops only
  itself.** The node's spool coalesces the groups of a tick (a `TaskGroup` per task, each with its own
  observed time and its metric, property, event and task-log lanes) into one `TelemetryBatch`, flushed
  on a timer, at a byte budget, or at once for a session's pushed samples, so one id, one message and one receipt cover every task a node ran in
  the tick, and the consumer lands the whole batch in one transaction with a statement count that does
  not grow with its groups. Point 1 changes from a refused row failing the batch to a refused **group**
  being skipped: a group the gateway refuses (its owner gone, its key's writer class refusing its
  writer, a value Postgres refuses as data or by a CHECK) is dropped, the other groups land, the
  receipt is written once, and the message is acked, so a persistent refusal in one task never costs
  its siblings their samples or forces a redelivery. The gateway refuses the cases it can decide in Go
  before any write; a value only Postgres refuses reruns the batch with one savepoint per group to
  learn which groups it refuses, rolls that pass back, and lands the batch without them, still under
  one receipt. A foreign key or not-null failure, or a deadlock, still fails and redelivers the
  whole batch. Writer identity (ADR-0161) is per group: each group carries its own component and
  endpoint, and the node is shared. The batch's id and bytes are fixed when the spool flushes, so a
  retry ships the same `Nats-Msg-Id` and payload. The receipt horizon stays 24 hours (point 4): it
  outlives the spool's 12 hour drop age plus the redelivery window, so the larger batch adds no new
  residual. The node subject carries groups only; the task lanes at the top of a batch stay on the API
  push subject, and a node-subject batch that carries them is terminated.
- **Amended (#1637): a batch is the spool's flush window, not a tick.** "One batch per tick" above reads as one batch per flush window (1s or 512 KiB, whichever comes first), which the spool already holds without a tick, so the per-kind timers that replace the tick change nothing here ([ADR-1637](/developer/architecture/decisions/adr-1637/)).
- **Amended (#1896): one batch in flight per partition, so order holds per node.** Point 3's "concurrency pool would need sequencing per publishing subject" is built as partitions: the stream files each node's batches under a partition of its name and each partition's durable keeps one batch in flight, so a node's batches land in order while the partitions land side by side ([ADR-1896](/developer/architecture/decisions/adr-1896/)).
- **Amended (#1928): the freshness stamp is inside the transaction.** Point 2's "the endpoint's freshness stamp (#933) stays after the transaction" is reversed: `LandBatch` stamps the endpoints its admitted groups carried as its last write, so a batch commits once, and the stamp's `SKIP LOCKED` keeps its row lock from making a concurrent batch wait ([ADR-1928](/developer/architecture/decisions/adr-1928/)).
- **Amended (#3765): the property series share 1,024 locks.** Point 3's "advisory lock per property series" is now one of a fixed set that the series' owner picks, taken in the same sorted order, so a batch holds at most 1,024 of them however many series it writes ([ADR-3765](/developer/architecture/decisions/adr-3765/)).
