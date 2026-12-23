---
title: Storage
description: "How storage is built: Postgres as the system of record behind one Storage Gateway, dbmate migrations in three buckets, the narrow metric lane and its folded tiers, and retention."
sidebar:
  order: 301
---

Postgres is the system of record: entities, telemetry, events, alarms, audit, catalogs and
settings. Every read and write passes through one layer, the **Storage Gateway**, which injects
the caller's scope, writes the audit row, and holds each key to its one writer. This page covers the
patterns every other subsystem's tables land on. The columns themselves live with the feature that
owns them, rendered from the migrated schema: [samples](/concepts/telemetry/properties/),
[events](/concepts/telemetry/events/), [audit](/concepts/access/audit/), [files](/concepts/values/files/), and
[identity and access](/concepts/access/identity-access/#storage).

Postgres is **bring your own**: an install points the server at a database it runs.

## The Storage Gateway and tiering

`internal/storage` is the only package that may open a database connection. A guard test
(`internal/build/import_boundary_guard_test.go`) fails on any non-test file outside it that imports
`pgx` or `database/sql`, except four named schema and bench tools (`internal/erd`,
`internal/compressbench`, `internal/statebench`, `cmd/erdgen`), and fails again if an allowlisted directory stops needing its entry. A second guard
keeps the outpost binary from importing the storage or API packages at all. There is no row-level
security and no PostgREST: the gateway is the only door, and the API is its only caller.

The gateway holds the second of the two authorization layers. Every scoped method takes the caller's
resolved scope as an explicit `scope.Set` argument, one per action it performs (a read scope and,
for a write, the action's own), and turns it into a parameterized row filter on the row's owner. A
caller cannot forget to pass it: it is a required argument, and seed and system callers pass an
all-scope set on purpose. A write whose scoped predicate matches no row is never a silent success:
it surfaces as the 403 or 404 the [three-way status split](/concepts/access/identity-access/#the-three-way-status-split)
owes. Every mutation writes its [audit](/concepts/access/audit/) row in the same transaction as the
change.

The gateway also takes a **query tracer** (`storage.WithQueryTracer`) on the pool's connection
config, so it sees every statement whichever method issued it. The server installs
`storage.SlowQueryTracer`, which counts and logs any statement slower than `database.slow_query_ms`,
and the test harness counts round trips through the same seam, which is how a list is held to a
constant number of queries rather than one per row
([counting round trips](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/test-driven.md#counting-round-trips-not-timing-them)).

Opaque bytes (a firmware image, a configuration dump) live in the content-addressed
[blob store](/concepts/values/files/), a `blob.Store` seam behind the same gateway. The built backend
holds the bytes in Postgres, and a row references a blob by its `sha256`, never inline.

Queries are built with hand-written SQL and bound parameters.

### Every key has one writer

Scope says which owners a write may reach. The **writer class** says who may write a key at all
([ADR-0161](/developer/architecture/decisions/adr-0161/)).
Every metric, property and event type has exactly one, resolved from code and the catalogs and never
stored (`internal/writerclass`), and the type reads report it as `writer_class`
([who writes a key](/concepts/telemetry/properties/#who-writes-a-key-the-writer-class)). Two classes are
reserved: an outpost's own probe keys, and the keys only the Omniglass process writes. An operator
cannot create a type in either.

Every gateway function that writes a sample or an event names its writer (an outpost's task, the
push lane, a calc rule, the health rollup, a command, an operator) and admits every row against its
key's class (`admitWrites`) before anything lands, refusing the write with `ErrKeyWriterRefused`, a
422 naming the key and who writes it. Like scope it is structural: a source guard fails on a
function that writes a sample or event row without being a registered path that runs the check. An
outpost's writer binds both halves of what it holds, the component its task collects for and the
endpoint it ran against, so every row of a task lands on that component.

Rows written before the ruling are held to it too
([ADR-1100](/developer/architecture/decisions/adr-1100/)).
A one-time backfill moved every reserved-key row the ruling refuses into `retired_sample`, with its
lane, id and reason, so no read serves it and its record survives.

## What goes in Postgres, and what does not

Postgres holds what must survive: every row an outcome depends on after a restart is written through
the gateway and replicated with the database, and no `UNLOGGED` or non-replicated store carries it.
Hot-path state that need not survive, and can be rebuilt from these rows (a cache, an input
fingerprint, a coalesced work mark, which server owns which work), lives in process memory,
or in Postgres when replicas coordinate on it: a current install runs JetStream only to drain an old
telemetry stream, and round 4 of #3218 supersedes [ADR-3216](/developer/architecture/decisions/adr-3216/)'s
JetStream placement in part. Losing it
may only repeat or delay work, never change an outcome. [Where state lives](/developer/architecture/state-placement/)
walks the choice between Postgres, JetStream and process memory, with worked examples and measured
costs.

## Conventions

- **Identity is three columns.** `id` is a uuid: immutable, the primary key, and what every foreign
  key stores ([ADR-0056](/developer/architecture/decisions/adr-0056/)).
  `name` is the renameable identifier an operator types; `storage.ValidateName` is the one validator
  for it. `label` is an optional friendly string. A rename moves only `name`.
- **A location, system or component name is unique within its placement**, not across the fleet: a
  set of partial unique indexes, one per placement bucket, so a dotted address resolves one hop per
  segment
  (scope then narrows a bare name, see
  [a reference resolves within a scope](/concepts/access/identity-access/#a-reference-resolves-within-a-scope)).
- **No `tenant_id`.** A tenant is a database: there is no tenant column anywhere
  ([scaling](/developer/architecture/scaling/#multi-tenancy-per-database-per-account-per-deployment)).
- **A catalog key is a namespace and a name**. `builtin`
  is the platform's, written only by the boot seed and always `official`; `local` is an operator's
  default. An operator's edit of a shipped row forks it into `catalog_shadow`, keyed on the shipped
  row's own uuid, and reads resolve the fork over the shipped row, so no foreign key or URL learns
  about it ([ADR-0095](/developer/architecture/decisions/adr-0095/)).
- **Ownership is an exclusive arc**: an owner kind plus one typed foreign key and a CHECK that exactly
  one is set ([core entities](/concepts/fleet/core-entities/#ownership-the-exclusive-arc)).
- **Lineage lives on the derived row.** A property row carries its provenance (`observed`,
  `calculated`, `intended`, `declared`) and a CHECK enforces which lineage pointer each must carry: an
  intended value names its command while that command exists, and a calculated one its rule. When a
  command's row is deleted (with its component), the link is cleared and the value is kept. A derived
  row is the evidence of the run that wrote it; there is no separate execution table.
- **A write struct takes the `Write` suffix**, the bare noun is the row (`MetricSampleWrite` in,
  `MetricSample` back)
  ([ADR-0072](/developer/architecture/decisions/adr-0072/)).
- **Logic lives in Go.** The schema carries one deliberate exception: the owner invariant, a
  deferred constraint trigger that refuses to commit a database with no `owner @ all` grant, since
  only commit time can see two transactions each revoking the second-to-last one
  ([the owner invariant](/concepts/access/identity-access/#the-owner-invariant)).
- **Current state is derived on read.** `alarm` and `action` hold their state in real tables;
  everything else "current" (a series' latest value, a system's health) is an indexed read of the
  series, with no SQL view and no maintained cache in the schema. A maintained table has to be earned
  by a measured read profile, and each bulk read is held to its index by an access-path assertion
  ([ADR-0094](/developer/architecture/decisions/adr-0094/)).
- **A transaction takes its health locks once.** The health recompute locks every owner it visits in
  one order: components, then systems, then locations, each by id
  ([owners lock by id](/concepts/health-and-alarms/health/#owners-lock-by-id-in-one-order)). The order
  holds inside one recompute only, so a transaction that may recompute more than once (an evaluation
  batch writing many transitions, an unassign that clears alarms, a severity level edit, the
  evaluation bench's reference landing that evaluates each sample as it lands) defers each recompute
  its writes ask for and runs one at its end, over every owner they moved.
  Two recomputes in one transaction take the second one's locks after the first one's locations, and
  deadlock with any writer taking the same pair the right way round. The order is the same in every
  process, so two evaluation holders on disjoint keys that share a location (or the fleet) wait on
  each other's health locks and never deadlock on them.

## Migrations: three buckets, kept separate

Schema is managed with **dbmate**: migrations under `db/migrations/`, embedded into the binary and
applied by the `migrate` run mode. A migration runs exactly once (dbmate keys on its timestamp
version, not its contents), so an applied migration is never edited, only followed by a new one, and
its DDL is idempotent. `make migration NAME=<snake_case_name>` stamps the version; `make test` fails
on two files sharing one, and `make migration-check` fails a migration not newer than the newest on
`main`, and a change to one `main` already has.

Migrations only move forward, so a binary refuses a schema newer than it knows: `migrate`, the
server's boot and every direct-database command compare the database's newest applied version with
the binary's own and stop with `ErrSchemaAhead`, naming both. Only `migrate` applies a migration: the
server's boot and the direct-database commands stop with `ErrSchemaBehind` when one is pending
(`migrate.Check`, [ADR-3402](/developer/architecture/decisions/adr-3402/)). Migrators take turns: every
run holds a Postgres advisory lock (`migrate.LockKey`) from its check through its last migration, so two
runs started by one upgrade apply each migration once.

A change that reshapes the schema and needs rows for the shape to be usable never mixes the two:

- **Schema migrations** (`db/migrations/*.sql`): pure DDL, no seed rows, since a schema dump or a
  squashed chain silently drops any row a migration inserted.
- **The boot seed** (`internal/seed/*.yaml`, on every server start): ship-with reference data,
  upserted into the `builtin` namespace on `(namespace, name)` with `ON CONFLICT DO UPDATE`, so a release
  can correct or withdraw a shipped row and never writes an operator's. Three tables with no operator
  write path, whose leftover rows would not sit inert, reconcile to the declared set and delete what
  dropped out: `choice_alternate`
  ([ADR-0087](/developer/architecture/decisions/adr-0087/)),
  `reserved_key`, which mirrors the names `writerclass` reserves, and `port_type`, the port types
  the driver spec checks a `port` against
  ([ADR-3808](/developer/architecture/decisions/adr-3808/)).
- **One-time data backfills** (dbmate, data only): transform existing operator rows to meet a new
  constraint, run once, and change nothing on a second run.

The usual order is nullable column, then the seed and backfill that make every row satisfy the
coming constraint, then the constraint. A fresh database and an upgraded one converge on the same
end state.

## The narrow metric lane

The metric lane carries every observation of a quantity, so its row is the one the volume is made
of. It is narrow
([ADR-1275](/developer/architecture/decisions/adr-1275/)):

- **`metric_series`**: one row per series, keyed by an integer: the type, the owner, the instance,
  the provenance, the source and the collecting outpost. Its unique key leads with the owner, so it
  is also the index every reader asks through.
- **`metric`**, the hot tier: `(id, series_id, ts, value)`, plus a calculated sample's rule lineage.
  Range partitioned by UTC day on `ts`
  ([ADR-1527](/developer/architecture/decisions/adr-1527/)), with one
  btree on `(series_id, ts desc, id desc)` and block range indexes on `id` and `ts`.
- **`metric_declared`**: a command's intended rows, with their command lineage, never pruned.

**Partitions roll by the server.** At boot, before ingest starts, and on every retention pass, the
server keeps a partition for yesterday, today and the next three days, then reads them back and
refuses to start ingest unless they cover that span. A sample whose day has no partition is not
refused: its day is made and the batch lands. A partition is created detached and then attached, so
the parent is held only briefly. `property` is not partitioned: its rows are transitions, sparse by
construction.

**Hourly trends.** `metric_trend` holds one row per observed series per UTC hour (count, minimum,
maximum, sum, first, last, and when the first and last fell), so a chart beyond the hot window still draws every hour
([ADR-1276](/developer/architecture/decisions/adr-1276/)), and a calc fold over a long window reads its whole hours
exactly ([ADR-3170](/developer/architecture/decisions/adr-3170/)).
The retention pass closes each hour a day after it ends, behind two marks (announced, then
compacted) and an advisory lock that every metric insert reads, so a pass interrupted anywhere skips
no hour and a late sample recomputes its hour. A read wider than 48 hours is raised to whole hours and
takes its closed hours from the trends.

**Hourly time in state.** `property_state_trend` is the trend tier's twin for properties, kept
sparse (#3169). A property series (owner, type, instance) has rows only for the closed UTC hours
something happened to it, one per value it held in the hour, holding the seconds it held it, exact to
the microsecond. It folds the observed and calculated transitions, what calc reads as truth; a
declared or intended value is not a state. A value carried in from an earlier transition counts from
the hour's start, and each row says whether its value was the one held as the hour ended. An hour with
no row holds that value whole until the series' next row, since a state holds until it changes, so
the rollup grows with the transitions, not with the hours. The first hour folded writes a row for every
series with a value, the carry every later hour starts from. When a delete leaves a series no
transition (an ended table instance, pruned), a trigger records its end, and the hour it ended in
counts its value only up to the end and carries nothing past it.

The same retention pass closes its hours behind the same horizon, with marks and an advisory lock of
its own that a statement trigger on `property` takes, so every write path marks the closed hour a late
transition lands in. That hour folds again with every closed hour after it up to the one the series'
next transition lands in: the late transition changed the held value until then, and no further. The
property lane's prune waits at the rollup's compacted mark, by at most seven days, so a stuck hour delays property retention but never stops it. A row is keyed by the value's SHA-256, so a value of any length folds. The rows are kept
`retention.trend_days`, so time in state outlives the 90-day transition window; the prune keeps each
series' newest hour before its cutoff, whose end value is the carry into the first hour kept. The
gateway read `PropertyStateHeld` answers, per value, the time held over a span's whole hours the
rollup answers for, and says which hours those are, so a caller reads transitions only for the rest.
The first pass starts at the oldest transition kept, or the longest property window back if that is
later.

**Kept fold hours.** A combinable calc fold (`avg`, `sum`, `count`, `min`, `max`, `first`, `last`,
`rate`) keeps its span's closed periods' partials in its tier's table, `component_calc_rule_fold_hour` or
`system_calc_rule_fold_hour`: a row per whole UTC day the trend
compaction has closed (`span_hours` 24) and per other closed hour (1), per (rule, input, owner), so a fold
over a month or a year reads its kept rows and only the samples of its open tail and partial edge hour,
not every trend row and a day of raw samples each minute
([ADR-3103](/developer/architecture/decisions/adr-3103/)). A period it lacks is filled in one statement,
one read of each run of missing periods (its trend rows and one grouped read of its samples), and the
hour rows of a day now kept whole go in the same statement. A partial is the fold of its period alone,
whatever the window, so a window that slides or changes reuses the periods it still covers. Two marks on
`metric_trend_mark` guard it the way the trend's own do: a sample dated before
`fold_announced_through` writes a new generation for its owner's key at its hour (`calc_fold_dirty`, in
the insert statement), and a fold keeps only hours before `fold_closed_through`. The calc tick moves both
once an hour, five minutes after the hour ends, draining the inserts that read the old mark in
between; a failed drain is retried a minute later, not every tick. The insert reads the folds' mark
under the same lock and from the same row as the trend's, so a sample landing within five minutes of
its hour's end reads one row as it always did and writes nothing; a sample later than that writes one
generation row per owner, key and hour its statement carries, whether or not a fold reads the key. A
fold keeps each partial with the generations it read in the statement that read its data (each hour's
of the period, and the key's series-gone generation, compared apart), so a kept period a late sample
changed folds again on the next computation. A metric series deleted whole writes a series-gone generation, and
the trend compaction writes a generation for every dirty hour it takes, recomputed or dropped past raw
retention, since the folds read that hour from its trend from then on. A computation drops its rows
that are no period of its span, so a (rule, input, owner) keeps at most its span's whole days, the 23
hours before its first midnight and the hours since the compacted mark's day (about 72): about 100 rows
for a month and 440 for a year, so a year rule over 6,357 owners keeps about 2.8 million rows (about
0.8 GB with its key), not the 56 million a row an hour came to. The rows go with the rule's inputs and
the owner, and the retention pass drops periods past every window. A generation goes once no kept row
covering its owner, key and hour is left and it is an hour old, so the generations stay bounded by the
kept rows.

**Lossless blocks.** Each closed day of a series also folds into `metric_block`: one row per span,
the samples' millisecond offsets and values in two arrays, every sample exact, about 7 to 9 bytes a
sample against about 133 for a raw row
([ADR-1528](/developer/architecture/decisions/adr-1528/)).
The span follows the sample count: a dense day is cut into hour blocks, a moderate one is one day
block, and a sparse week folds into one week block. A block carries one rule lineage, so a calculated
series splits where its rule was edited
([ADR-1534](/developer/architecture/decisions/adr-1534/)),
and a late sample merges into the block that covers it.
A day folds only once its own close and the trend horizon have passed, so the shortest metric window
that folds is three days, and a shorter one is refused at every write path.

**One series read.** Every reader of a series' samples (the raw and bucketed reads, the API and the
CLI, calc inputs, the event rule judge, rule preview and backtest, settlement, the current value)
goes through one gateway read that takes a folded day from its blocks and the rest from raw rows, so
each answers the same before a day folds and after.
`TestNoDirectMetricReads` fails on any read of the raw table outside a short allowlist, each entry
with its reason.

The blocks are written beside the raw rows, which no pass drops.

## Ingest lands a batch in one transaction

An outpost sends one batch a tick, a group per task, as a request. The landing lands every lane of it
(`metric`, `property`, `event`, `log_line`, `outpost_log`) in **one transaction** whose first
statement inserts the batch's receipt (`telemetry_receipt`), keyed by the subject and the batch's
`Nats-Msg-Id`, and the server **replies to the outpost only after that transaction has committed**: the
outpost keeps the batch until then, and sends it again if no reply comes. A batch that already landed
lands nothing and counts one more delivery, and is answered all the same, so a retry, to this server or
another, lands each row once
([ADR-0311](/developer/architecture/decisions/adr-0311/),
[ADR-3300](/developer/architecture/decisions/adr-3300/)). Each server runs this in a bounded pool of
landings, sized under the database pool and at most four, and answers `busy` when it is full
([messaging](/developer/architecture/messaging/#ingest-a-batch-is-a-request)).
The receipt also carries the batch's accounting, what became of every item, which is how a loss is
read ([accounting](/developer/architecture/messaging/#accounting-every-item-the-loss-ratio)). Receipts are
pruned past a day.

The transaction's statement count does not grow with the groups: the gateway preloads every owner's
arcs once, admits each group against its writer in Go, takes its locks once over the union, and
writes each lane as set inserts
([ADR-1928](/developer/architecture/decisions/adr-1928/)).
A value only Postgres refuses (an overflow, a CHECK) sends the batch through an isolate pass, one
savepoint per group, to find the group to drop; the batch then lands without it.

A batch takes its locks in one order. After the receipt it takes the **instance-cap lock** of every
component its complete table reads land on (an advisory lock keyed on the component's id, sorted, in
one statement), because the [instance cap](/concepts/telemetry/properties/) counts what a component holds
and admits new rows in one compare-then-act; two outposts landing on one component at once would
otherwise each see room. Only a landing takes it, and before any other, so its holder never waits on
a lock whose holder waits on it. Then come the calc marks, then the property series'
transition locks, and the due marks last: they are written in the batch's own transaction just before
it commits, in one sorted order. The landing takes no event rule rows and evaluates no rule: the holder's pipeline
evaluates them on its tick ([ADR-3359](/developer/architecture/decisions/adr-3359/), and the #3359
amendment to [ADR-0148](/developer/architecture/decisions/adr-0148/)). Only the bench's per-mark-serial
reference landing takes the rule rows. A deadlock abort still retries the whole batch.

The server's landing pool confines and persists inline, and answers the outpost only after the commit
([messaging](/developer/architecture/messaging/#ingest-a-batch-is-a-request)).

## A service's records

A service, such as a UCC platform, reports on many records at once. Each row it reports about a record is
stored on the service, with the record's key and value as the row's `instance` (`<key id>:<value>`, so two
keys that share a value keep apart, and a rename of the key changes nothing) and the endpoint that read it as
its `source` ([ADR-3820](/developer/architecture/decisions/adr-3820/)). It is the same row a component
writes about one of its own ports, so the same indexes find it: `metric_series_key` and
`property_series_idx` lead with the owner, the type and the instance, and `event` and `log_line` each have
an index on (component, instance, time). A sample about a part of a record is stored at
`<key id>:<value>/<part>`.

A manages relationship says which component a record describes, from `created_at` to `ended_at`. A read of
the component adds the service's rows to its own through `recordLinksWhereSQL` (in
`internal/storage/record_links.go`): every read of a component's values, events and lines, every rule
read, and the service's own reported lists go through it, so no reader draws the line elsewhere. The
added rows look like rows the service relayed to the component: an empty instance, the source
`<service>/<endpoint>`, and the service in `upstream_component_id`.

- **Current reads** (the newest value, an instance table, a rule's newest sample) take the live
  relationship and any row of the record, whatever its time.
- **History reads** (a series over a range, events, log lines, a rule's window) take every relationship,
  live or ended, and only the rows inside each one's time.
- **The landing routes the evaluation.** A kept row carries the relationship the batch resolved
  (`KeptRecord`). If that relationship is still live when the batch commits, the row is evaluated as the
  component's own value; if not, no rule evaluates it.
- **The skip sees what the rules see.** A quiet system is passed over while its fingerprint holds. When a
  record links to a member, the fingerprint holds the newest value of each property the service keeps
  under that record, so a new kept value is evaluated on the next tick.
- **A current read of a record never grows with its history.** A rule's newest value, a current value and a
  calc rule's input read only the newest row of each of the record's sources: a walk of its sources, then
  one probe each for the newest row (`seriesNewestSQL`, `linkedPerspectivesSQL`, `newestPropertiesOfSQL`). An ordered read over all
  the record's rows would sort every change it ever kept (`TestQueryCostOfReadingARecordsCurrentValue`).
- **A row at a record's instance is held to the clock.** A metric, property, event or log line that lands at
  a record's instance and is dated more than five minutes ahead is stored at the database's now
  (`sampleClock`), as an outpost-probe key's is: the record's rows are one series
  that moves between components, and a row dated ahead would outrank the next component's reports. Where
  the row lands is what counts, not who wrote it, so a push that names the instance itself is held too
  (`TestARowPushedToARecordsInstanceIsHeldToTheClock`).
- **One observer has one newest value.** A row an older release stored on the component from a service, and
  what the service keeps now, name the same service and endpoint. A rule and a page take the newer of the
  two, never both (`TestAnOlderStoredValueGivesWayToWhatThePlatformKeepsNow`).
- **A link change is one transaction.** Ending a relationship ends the streaks its record held on the
  component, after acting on any whose sustain has already run out (`sweepLinkedDueStreaks`), as the
  sweep would, while the record still describes the component. Then it evaluates each of those series again
  with release (`endLinkedHold`), so an alarm that stood on the record's value alone clears with the
  reason `link_ended`. Deleting the service runs the same steps for its live relationships before the
  delete takes them (`endServiceLinks`), so their history reads ended, then deleted. It reads them in one
  statement a type and ends them in one, not one round trip a link. Both go through `endRecordLinks`.
  It takes every lock once, in order, before it reads what the records hold (`lockLinkedHolds`): the
  rules' keys shared, the rows of the rules on a key the record carries or bound to the component (by it
  or its product), the component's calc marks, the due marks, then all the series locks sorted, and no series
  lock after. Reading after
  the locks means a firing a batch wrote under one of them is seen. The bound rules count even on a key the
  record has not reported yet: a batch that brings its first value of that key while the link ends waits
  on the series lock, then evaluates no value of the ended link
  (`TestALinkEndingAsItsRecordFirstReportsAKeyLeavesNoAlarm`). They are locked, not settled: the end
  touches only what is held on a key the record carries, so a streak the component's own values started on
  another key goes on (`TestEndingALinkLeavesTheComponentsOwnStreaks`). A batch reads its samples before it takes any lock, so after its series
  locks it checks, in a fresh statement, that the link a record's value came through still stands
  (`linksGone`), and evaluates no value whose link ended in between: the end already settled that series.
  Making one marks the record's series due on the component, so its rules read the current
  value on the next pass.
- **No rule comes onto a record's key while its link ends.** A rule create, a rule edit and the boot
  seed's upsert take the rules' keys lock (`lockRuleKeys`) exclusive, before the rule's row. An end holds it shared from before it reads which rules its records
  reach until it commits. Without it, a rule moved onto the key in between could be evaluated on the
  record's value while the link still stood, on a series the end never locked, and its alarm would stay
  open with nothing that could clear it (`TestARuleMadeWhileALinkEndsWaitsForTheEnd`).
- **A service's delete ends its links first, then removes it.** While the service has a live link, a run of the
  delete ends some, as a person ends one, commits, and runs again (`errDeleteInParts`). With none left, a run
  takes the service's row and removes it, with the slots it fills and a mark on its systems
  (`componentBeforeDelete`). Two things follow. The run that ends links holds locks of the linked components,
  and never the service's row against another writer. And a delete that stops half-way leaves the links it ended
  as ended, not gone, so no history is lost and the match does not make them again (`match_ended`). Running it
  again finishes it (`TestAServiceDeleteThatStopsHalfWayKeepsItsHistory`).
  One run locks at most 500 rule series (`linkSeriesCapDefault`). Every series lock is an entry in Postgres's
  shared lock table, sized for about 64 a connection, so thousands in one transaction would fill it, and every
  session would then fail with "out of shared memory".
  Each run reads the next live links through a partial index on the service and id
  (`manages_relationship_live_upstream_idx`, `schedules_relationship_live_upstream_idx`), so it stops after
  the rows it takes instead of sorting every live link the service has.
  Each run makes every check the delete makes before it ends anything, so a
  refused delete ends no link. Each link a run ends writes its own audit row. Deleting an outpost runs the same
  steps for its platform component. Its checks come first too: the platform component filling a slot, and the
  secret:bind its fallen-back endpoints need, tried under a savepoint and rolled back
  (`refuseOutpostDelete`, `TestARefusedOutpostDeleteEndsNoLinkEvenInParts`).
- **Every writer takes its locks in one order.** The order, who takes what, and the few writes that cannot
  follow it are in one note, `internal/storage/locking.go`. `TestEveryWriterTakesItsLocksInOrder` reads the
  statements each writer sends and holds them to it. A change that adds a lock or a writer changes that note
  first. Two writers taking two locks in opposite orders would each wait on what the other holds.
- **A delete takes the rows, and says so first.** A kept row belongs to the service, so it goes with it, and
  with it the history a linked component showed. Before the console confirms a delete it asks
  `GET /components/{name}:previewDelete` (or the outpost's) how many components show such a row, through a live
  relationship or an ended one. It is one read that stops at each record's first row
  (`keptHistoryReadersSQL`, `TestQueryCostOfPreviewingAServiceDelete`), and it names no component.

- **A service's own reads leave its records out.** Its identity, its own values and their history (the charts of them too), its
  events, its log lines and its instance lists skip a row whose instance is one of its records, or a part of one (`ownRecordInstanceSQL`): a record of
  any relationship it is the upstream of, live or ended, or one it has kept a row under. Every write of a
  kept row notes its record in `kept_record`, one row per service and record (its key and value). It says
  too whether a relationship ever named the record, and when the service last reported it. The
  [retention pass](#retention-what-is-kept-and-for-how-long) lets a note go only once the service holds
  nothing under the record. Deleting the property type a record is named by leaves its note. The upgrade notes every record a relationship named, and purging a relationship notes its record there too, so the rows an older
  release left under it (moved onto the service with nothing else to name them) stay out after the
  relationship is gone. The unmatched list drops a record past its bound or its age, and the match
  drops an aged one, but the record's rows stay on the service, so they must never turn back into the
  service's own. Each test is a probe by key and value of the relationship and `kept_record` indexes. This is a
  scope rule as much as a display one: a reader who may read the service but not a component its record
  describes must not read that component's rows through the service. They show on the component, and on
  the service's reported lists, each held to the reader's scope of the component.

A record a relationship links to a system is stored on the system, as any value about a system is.

An older release stored a matched record's rows on the component, with the service in
`upstream_component_id`. The migration `20261222165501_record_values_stay_with_the_service` moves them onto
the service, keeping each row's id, value and time, where the service had exactly one relationship to the
component. It dates that relationship back to the record's first moved value, so the component's history
still holds it. A value dated more than five minutes ahead stays on the component, so it cannot follow the
record to the next one. An update of a row runs none of the triggers that keep the time-in-state rollup, so
the migration moves the rollup with the rows, or marks the hours of both sides to fold again, and it
marks a moved metric's kept hours stale for calc rules. Run again, it changes nothing.

## Retention: what is kept, and for how long

The server prunes each telemetry lane to a window, set in the `retention` settings namespace (any
signed-in caller reads it; an admin writes it on the [Settings page](/admin-guide/values/settings/)):

| Lane | Setting | Default (days) |
| --- | --- | --: |
| metric samples | `retention.metric_days` | 14 |
| property transitions | `retention.property_days` | 90 |
| hourly trends and hourly time in state | `retention.trend_days` | 730 |
| debug log lines | `retention.log_debug_days` | 3 |
| info and notice log lines | `retention.log_info_days` | 14 |
| warning log lines | `retention.log_warning_days` | 30 |
| error and worse log lines | `retention.log_error_days` | 90 |

A metric or property type can keep a window of its own (`POST /metric-types/{namespace}/{name}:setRetention`
and the property twin), which the boot seed never writes. An outpost's own logs may keep a band of
their own (`retention.outpost_log_debug_days` and its siblings), unset by default, and follow the
shared band while unset
([ADR-1350](/developer/architecture/decisions/adr-1350/)).
The pass runs at server start and hourly after, or a minute later while a lane is behind.

Every sample prune goes through **`PruneSamples`**, which carries the floor:
it never deletes a declared or intended row (an operator's assertion is the whole truth however old),
and on the property lane never the newest row of a series at or before the cutoff (the value the
series held as the window opens), since a transition-only series still measured may hold one row for
months and a fold carries that value into its span. On the metric lane the floor is the latest row within the
window. A log line has no floor; an event that named one as its source keeps itself and drops the
link.

**What a service kept under a record that was never linked goes whole** (`PruneKeptRecords`), its last values
too, once the service has not reported the record for that kind's window
([ADR-3820](/developer/architecture/decisions/adr-3820/)). A report counts even when no value changed, and
one of any kind counts for them all. A metric series goes with its trends and blocks, a property with its
stamp and its time in state, and the record's note once nothing is left. A record a relationship names or
ever named keeps its last values, and so does one that waits in Approvals. The pass takes a service at a
time: it reads what is due without a lock, then holds the service's row and checks only those records again.

A prune is bounded so a backlog never holds the database: each statement deletes at most 5,000 rows
in its own short transaction, and a pass spends at most 40 chunks a lane. Before the chunks, a metric
day wholly past every window that reaches it, and past the trend's compacted mark, is detached
concurrently and dropped whole
([ADR-1957](/developer/architecture/decisions/adr-1957/)).

### What a retention pass reports

Each pass lands its figures as platform metrics on the server's own component in the platform
system, written as the process, so no outpost, push or operator can write them (the keys render on
[collection](/developer/architecture/self-monitoring/#self-monitoring-every-outposts-account-of-itself)):

- **`retention-deleted-count`** and **`retention-behind`** per lane the pass pruned, the instance the
  lane's name (`metric`, `property`, `metric_trend`, `property_state_trend`, `calc_fold_hour`, `kept_record`, `metric/<type>`, `log_line/info`). A lane that
  drops out of a pass while flagged is written 0, so its alarm clears.
- **`retention-behind`** for the trend, block and time-in-state compactions, and **`retention-window-days`**.
- **`retention-pass-duration`**, **`retention-pass-failure-count`**, and the partitions the pass
  created and dropped.
- **`metric-trend-mark-lag`** and **`metric-block-mark-lag`**: a healthy trend mark trails by a day
  and an hour or so, a healthy block mark by one to two days.
- From one status read: the partition count, the oldest partition's age, and **`table-bytes`** per
  stored table.

**Behind and failed read differently.** A lane is behind when the pass stopped at its chunk budget
with rows still past the window, normal after an outage or a shortened window. A failure is an error,
counted in `retention-pass-failure-count`, and a fault to read in the server log. The seeded
**`retention-behind`** rule opens a warning alarm on the server's component when a lane stays flagged
for five minutes, and the first pass that reads it 0 clears it. Beside the figures, a pass writes what
it did as `log_line` rows on the same component (facility `retention`), one per kind of work, and a
pass that did nothing writes nothing
([ADR-1708](/developer/architecture/decisions/adr-1708/)).

## Limits today

- **Bring your own Postgres.** The server needs a Postgres database an operator runs; no embedded Postgres ships with the all-in-one run mode. Tracked in [#19](https://github.com/hyperscaleav/omniglass/issues/19).
- **One blob backend.** Blobs live in Postgres only; there is no S3-compatible or disk backend. Tracked in [#248](https://github.com/hyperscaleav/omniglass/issues/248).
- **No cold tier.** Aged metric and log partitions stay in Postgres; nothing tiers out to a columnar or object store, and SQL is hand-written rather than built by a generated type-safe builder. Tracked in [#529](https://github.com/hyperscaleav/omniglass/issues/529).
- **Raw rows are kept after the fold.** The folded blocks sit beside the raw metric rows, which no pass drops early, so raw rows live for the whole metric window. Tracked in [#1574](https://github.com/hyperscaleav/omniglass/issues/1574).
- **Ingest persists inline.** The landing pool confines and persists inline; the samples tables are not an asynchronous sink behind a persistence consumer. Tracked in [#2611](https://github.com/hyperscaleav/omniglass/issues/2611).
- **Other tables retain by delete.** `event`, `log_line` and `outpost_log` are not partitioned by `ts`, so their retention is row deletes rather than dropped partitions. Tracked in [#1417](https://github.com/hyperscaleav/omniglass/issues/1417).
- **A record's events stay.** An event has no retention window, so a record that sent one keeps it, and its
  `kept_record` row, for good. Tracked in [#3773](https://github.com/hyperscaleav/omniglass/issues/3773).
- **Log windows are install-wide.** An outpost has no log window of its own: each band has one install-wide value. Tracked in [#1351](https://github.com/hyperscaleav/omniglass/issues/1351).
