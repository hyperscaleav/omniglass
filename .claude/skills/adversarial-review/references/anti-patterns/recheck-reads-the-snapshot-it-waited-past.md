## recheck-reads-the-snapshot-it-waited-past (fixed; found by the #3101 review)

- **Cue:** one READ COMMITTED statement both waits on a row lock (`FOR UPDATE` in a subquery or a
  join) and rechecks state through another scan of the same rows (an `exists`, a join, a subquery).
- **Failure:** the statement's snapshot is taken before the wait; when the lock is granted only the
  locked row is re-fetched, so the recheck still reads the version from before the wait. A promotion
  waiting on an operator's clear read the alarm as open and promoted it, paging raised for an alarm
  already closed (#3101); two replicas' sweeps could both promote one alarm.
- **Fix:** take the lock in its own statement and recheck in the next (a fresh snapshot), and guard
  the write itself on the state it assumes (`update ... where cleared_at is null and promoted_at is
  null returning ...`, no row is no act) (`promoteOne`, internal/storage/alarm_correlation.go;
  `TestAPromotionWaitingOnAClearPromotesNothing`).
- **Also (#3252):** the same stale read across statements. A write that picks the rows to lock from
  a read it took before any lock (the event rule bindings reaching a component, read before its
  product change) then waits on those locks and acts on the pre-wait read: a concurrent binding
  write on the old or new product slips between them, stranding a firing or missing a prime. Serialize
  both writes on one shared row (the product) taken before the read, and act on what is read after
  the wait.
