## composed-transaction-breaks-lock-order (fixed; found by the #311 review)

- **Cue:** several write paths that each follow the platform's lock order (rule rows, then
  marks, then series and health locks) composed into one transaction by running them one
  after the other.
- **Failure:** the composition holds the first path's late locks while the second takes its
  early ones. `LandBatch` judged its property lane (raising an alarm took the owner's health
  lock) and then took the metric lane's rule rows FOR SHARE, so it held health while waiting
  on a rule row a rule edit held FOR UPDATE, and the edit, wanting that health lock next,
  deadlocked with it; a rule write has no deadlock retry, so the operator's edit failed.
- **Fix:** take every path's early locks for the whole transaction first, in the documented
  order, and let each path re-take them (already held) as it writes (`lockInOrder`,
  internal/storage/land_batch.go). Pin it with a test that holds the contended row and
  probes the late lock while the composition waits
  (`TestLandBatchTakesItsRuleRowsBeforeAnyHealthLock`).
- **Instance (#3100):** an outage raise adopts other components' open alarm rows inside an ingest
  that may already hold health locks, the reverse of ClearAlarm's row-then-health order. Fixed by
  taking those rows `FOR NO KEY UPDATE SKIP LOCKED` (the `adopt` step of `roundInputsSQL`, read by
  `rootRoundTx`, internal/storage/alarm_correlation.go): a skipped row is judged again later rather
  than waited on.
- **Instance (#3102):** the outage raise then recomputed the adopted components' health in its own
  chain, waiting on their health locks while still holding the alarm rows it had skip-locked. Fixed
  by marking them (`health_recompute_due`, plain inserts) for the sweep to recompute in its own
  transaction (`TestAnOutagesRaiseDoesNotWaitOnADependentsHealthLock`).
- **Instance (#3171):** a system rule's marks were inserted by two statements, one for the members'
  samples and one for the systems' own (a fold), each in (rule, system) order but not together, so two
  batches marking the same rules could take them in crossing orders and deadlock (retried, but the
  order the lock comment claims was false). Fixed by one statement over the union of both hit sets,
  ordered once (`markSystemRulesBySamples`), the shape of `markCalcPending`'s component insert.
- **Instance (#3172):** a calc-window variable write marks every rule reading the default window in
  rule id order, while a tick serving an upstream rule holds that rule's deleted mark and marks the
  downstream rule as it writes, so the two take marks in opposite orders and Postgres aborts the
  variable write (a 500). Fixed by retrying the write whole on a deadlock (`retryDeadlock`, as a
  component retype does), pinned by `TestDefaultWindowWriteRetriesADeadlock`.
- **Instance (#3200):** a standard-rule evaluation raises one rule's alarm (taking the system's health
  lock) and then clears another's alarm row, while a rule edit or an unassign took that row first
  and the health lock second. A raise's foreign key also takes a share lock on its rule's row, which
  the edit held FOR UPDATE. Fixed with evaluation locks every clearing writer takes before any alarm
  row: an evaluation holds the system's and, shared, its standard's; a rule edit or delete takes the
  standard's exclusive, an unassign the system's
  (`TestEvaluatingAndAnEditThatClearsItsAlarmsNeverDeadlock`).
- **Instance (#3200, round 2):** the first fix left a rule edit and an unassign each holding a lock
  the other never took: the unassign held the health lock and waited on the edit's alarm row, the
  edit waited on the health lock. Fixed by every clearing writer taking, after the system's lock, a
  shared lock on every standard whose rules have an alarm open on it (`lockSystemStandardsShared`),
  which covers an alarm a former standard left too
  (`TestAnEditAndAnUnassignThatClearTheSameMembersAlarmsNeverDeadlock`).
- **Also (#3253):** a lock set read before the rows it guards are re-read. An evaluation took shared
  locks on the rules it found reaching a system, then re-read the bindings in later statements and
  evaluated a rule a binding had just added, unlocked; that rule's edit then deadlocked with it.
  Re-read the set after locking and lock newcomers until it is stable, and evaluate only what is held.
- **Instance (#3489):** the health recompute's order (components, then systems, then locations, each by
  id) holds inside one `recomputeChain` call only. A system batch writing each fire of an explained rule
  on its own recomputed each system's chain at once, so it took system B's lock after system A's
  location lock, while the event rule sweep's raise on a member of system B took system B's lock and
  then the location's: 40P01 on the capacity bench. Fixed by the batch deferring every recompute its writes ask for
  (`deferHealth`, carried on ctx so the single-transition paths it reuses defer too) and recomputing once
  at its end (`TestASystemBatchTakesNoSystemsHealthLockAfterALocations`; the component batch's replay path,
  `TestAComponentBatchTakesNoComponentsHealthLockAfterALocations`). The same shape, found by tracing
  every health lock a transaction takes across the storage suite: an unassign whose replaced-alarm clear
  recomputed the system before the member's own recompute, and a severity effect edit recomputing one
  component at a time (`TestAnUnassignTakesNoComponentsHealthLockAfterItsSystems`,
  `TestASeverityEffectEditTakesNoComponentsHealthLockAfterALocations`). Cue: two `recomputeChain` calls,
  however indirect, in one transaction.
- **Instance (#3367):** the same shape survived in the evaluation bench's reference landing, which
  evaluates each sample in the landing's transaction (`eventsEvaluated`): each raise recomputed its own
  component's chain at once, so the landing took a second component's and system's locks after the
  first one's location. On two evaluation holders with an endpoint on every component, the other
  holder's system evaluation (holding a system's lock, waiting on the location's) deadlocked with it
  on most bench runs, which read as the two holders deadlocking. Fixed by the landing deferring its
  recomputes when it evaluates (`landBatch`), pinned by
  `TestALandingThatEvaluatesTakesNoComponentsHealthLockAfterALocations`. Cue: a mode only the bench
  runs still composes the write paths, and its deadlocks cost the bench retries and lag.
