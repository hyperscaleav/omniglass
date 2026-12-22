---
title: Workers
description: "How the server does its background work: the telemetry consumer, the ticks that drain Postgres rows, how each reports keeping up, and the consumer machinery, backtest and reconcile still to come."
sidebar:
  order: 304
---

The server's background work is everything that happens without a request waiting on it: landing
telemetry, computing calc rules, sending notifications, settling commands, holding event rule streaks
for their sustain, and pruning what has aged out. Two shapes carry it today. Telemetry arrives on the
bus, so a server's **landing pool** lands it, answering the outpost after the commit. Everything else is born as a Postgres row, so a **server
tick** drains it: a loop on a fixed interval. The ticks that claim work rows (calc marks,
notifications, snoozes) claim them with `FOR UPDATE SKIP LOCKED`, so two servers against one
database share the work, and a restart resumes where the last pass stopped.

## One machinery, several consumers

The landing pool is the one consumer built
([messaging](/developer/architecture/messaging/#delivery-a-batch-lands-once)). An outpost sends each
batch as a core NATS request, and a server in the queue group lands it and replies only after the
Postgres commit, so a batch lands once however many times it is sent: the sink is idempotent, a
batch's receipt written in the batch's own transaction
([ADR-0311](/developer/architecture/decisions/adr-0311/)), and a copy of a landed batch is held to a
no-op by that receipt ([ADR-3300](/developer/architecture/decisions/adr-3300/)). There is no stream, durable
consumer or partition for live telemetry. Each server lands through a bounded pool of at most four
slots, under its database pool less one connection ([ADR-3302](/developer/architecture/decisions/adr-3302/)),
and answers `busy` at once when every slot is taken, so a stall backs up into the outposts' spools
and not into the server. An outpost keeps one batch in flight, which is what lands its batches in
order across servers and retries.
Order matters for the property lane, whose transition guard compares a value with the series' latest:
a lock per series stops two batches writing one value twice, but cannot reorder them. A transient
failure is answered `retry` and the outpost sends the batch again after a growing delay, up to 100 failed
landings; the server then gives the batch up and records why ([accounting](/developer/architecture/messaging/#accounting-every-item-the-loss-ratio)).

The rest runs on ticks, each a goroutine of its own in `internal/bus` or `internal/notifier`, so a slow
pass of one never delays another. They fall into three kinds. A **queue tick** drains rows that are
claimed `FOR UPDATE SKIP LOCKED`, so it runs on every server and each row is served once: these are
competing consumers. A **singleton job** must run once per deployment, however many servers there are,
so it runs on [the clock](/developer/architecture/time/#a-loop-per-job)
([ADR-0419](/developer/architecture/decisions/adr-0419/)): one server holds its lease, a survivor takes
it within the lease plus a step if that server stops, and a job is idempotent because a lease lost
mid-run can overlap a successor's. A **per-server loop** reads or writes something that belongs to the
server running it, so it runs on every server by design.

| Tick | Every | Kind | What it does |
| --- | --- | --- | --- |
| rule evaluation | 1 s | queue tick | one pass of the [evaluation pipeline](/developer/architecture/decisions/adr-3359/): the component event rules whose series are due, then the pending calc marks until none is due or half a second is spent, then the system event rules whose systems are due, each in set-based batches, one transaction a batch, passing over an owner whose inputs have not changed; a landing that wrote due marks runs the component event pass at once instead of waiting for the tick ([ADR-0148](/developer/architecture/decisions/adr-0148/), [ADR-3359](/developer/architecture/decisions/adr-3359/)) |
| notification | 2 s | queue tick | sends the queued `notification` rows an alarm transition wrote, and ends the snoozes past their deadline ([ADR-0618](/developer/architecture/decisions/adr-0618/)) |
| table row expiry | 1 min | queue tick | ends the missing table rows past their table's expiry |
| settlement | 5 s | per-server loop | settles commands past their settle window, then acts on the component event rule streaks held for their sustain, up to 200 a transaction (a system event rule's hold is timed on the rule evaluation tick instead; [ADR-0144](/developer/architecture/decisions/adr-0144/)); its stamp is the server's own ([self-monitoring](/developer/architecture/self-monitoring/#self-monitoring-the-servers-account-of-itself)) |
| sweep ages | 10 s | per-server loop | writes each server's own `rule-sweep-age` |
| orphan flush | 1 min | per-server loop | writes the orphaned-batch counts this server saw on each outpost row |
| rule reconcile | 1 min | clock | event rule state against the newest samples, healing a rare race, read from marks kept in Postgres so a survivor resumes where the holder stopped, reading at most a fixed span of ids a pass and catching up over several; it runs when due, not at every boot |
| check-in age | 15 s | clock | every claimed outpost's `checkin-age` |
| heard age | 15 s | clock | `heard-age-ratio` on every component whose driver only receives pushes and declares `expect_every`, all in one pass; a pass that failed counts as time nobody listened |
| record presence | 15 s | clock | marks each live record not reported for its driver's `record_every` as missing, for services that are heard, and writes `listed-by-service` for every record whose presence changed, all in sets; time the server was away is not counted |
| record match | 5 s | clock | links each unmatched record to the one component or system its driver's [match lines](/concepts/fleet/relationships/#when-a-driver-links-things-by-itself) find, reading only what changed since the last pass, up to 1,000 changes a transaction; a transaction that fails is split in half until the change that fails it is found, and that one is set aside and tried again later, waiting longer each time, so it never holds up the rest |
| command queue health | 15 s | clock | the fleet's command queue health, on each outpost's platform component |
| receipt prune | 1 h | clock | telemetry receipts older than a day |
| sample retention | 1 h, or 1 min while a lane is behind | clock | samples past their retention window ([storage](/developer/architecture/storage/#what-a-retention-pass-reports)) |
| single sign-on re-check | the provider's recheck interval | clock | redeems each link's refresh token; a link is also claimed in Postgres first, so a pass the lease cut short never redeems a token twice |
| outbound heartbeat | the heartbeat interval | clock | one signed beat per deployment, sent only after a liveness check passes ([self-monitoring](/developer/architecture/self-monitoring/#what-an-alarm-inside-the-platform-cannot-see)) |
| unfinished add sweep | 5 min | clock | each component still marked as being added 30 minutes after [Add a component](/user-guide/fleet-setup/add-a-component/) made it, endpoints first, through the operator's own delete paths with no actor ([ADR-3546](/developer/architecture/decisions/adr-3546/)) |
| worklist nudge | on change | clock, long-running | listens for worklist changes and nudges the outpost each names; it runs until the lease is lost, so only the holder listens |

A silent outpost produces no message, so its liveness is read rather than drained: the check-in age
timer writes the seconds since each outpost last spoke, and the seeded `outpost-silent` rule reads that
series like any other
([ADR-1707](/developer/architecture/decisions/adr-1707/)).

There is no projector stage: a current value is read from the latest series row
([storage](/developer/architecture/storage/)), and `alarm` holds its own state. Two pieces of work are
deliberately **not** background work. [Health](/concepts/health-and-alarms/health/) rolls up inside the transaction
that changed it, since a rollup a hop later would record its transition at the wrong moment. Parsing
happens at the edge ([collection](/concepts/collection/)).

## Stateless and stateful work

The axis that decides how a piece of work is written:

- **Stateless** (owner resolution, calc): the output is a function of the input, the rules and a
  snapshot. Order does not matter, and the write is an append.
- **Stateful** (the alarm lifecycle): state persists across inputs, so order matters. The alarm
  transition serializes per alarm identity, the raiser's `dedup_key`,
  and the write is a guarded upsert with a partial unique index as the backstop: `alarm_open_identity_key`
  allows one open alarm per component and `dedup_key`.

A pipeline batch decides its transitions (a rule firing or ending) in memory and writes them together, so
the rows a transition writes cost the batch one statement a table, not a handful a transition: its firings,
its alarms with their slots (a raise that lands on an open alarm of its key writes nothing, as before), its
events, then the health of every owner it moved, and a notification only where an action rule watches the
transition. The health is recomputed for the whole batch at once: the components, the systems they sit in
and every location above those systems are each locked, read and recorded in a statement a kind, however many
owners there are and however deep the locations are nested. The locks are taken in the same order as ever
(components, then systems, then locations, each by id). A raise on a component with an upstream is rooted in
sets, and so is a system fire of a rule another rule explains, so the notifications they suppress are written
suppressed. The evaluator's own transitions write no audit row. On the bench's transition-heavy batches the
statements that write transitions stay at about five a tier however many there are, and a batch with
dependency edges, an explained rule, notifying action rules and a place for every system costs the same number
of statements for 12 systems as for 3. The one exception is the tick that clears them: the evaluator
re-reads each series it clears (three statements a component), so that tick still grows with the batch.

Every derived sample carries its lineage on the row: `provenance` says where it came from (observed,
calculated, intended or declared), and a calculated row names its `source_rule` and the rule's id, so its
history outlives the rule ([metrics and properties](/concepts/telemetry/properties/)).

## Measuring the ticks

The consumer and the ticks report how they keep up on the server's own platform component once a
report window (#1628), beside the pipeline figures
([messaging](/developer/architecture/messaging/#measuring-the-pipeline)). Every failure count sits beside its
attempts, so a loss reads as a ratio where 0 is healthy.

- **Calc**: `calc-pending-depth` is the deepest the pending set stood at any pass in the window,
  counting the marks of the evaluation keys the server holds (today every key) and marks still waiting out
  their debounce; `calc-served-count` the marks the window's passes
  computed; `calc-pass-duration` a pass's mean milliseconds. Healthy is a depth that falls back toward
  0 between bursts and a pass well under its second. The windowed folds' cost sits beside them
  (#3103): `calc-fold-count` the fold computations (one per fold input per owner), `calc-fold-rows`
  the rows they read (samples, trend rows, rollup rows, transitions and kept hours), so
  `calc-fold-rows` over `calc-fold-count` is what one owner's fold reads, and `calc-fold-duration` one
  fold's mean milliseconds.
- **Notifications**: `outbox-queued-depth` is the rows still queued at the window's close, due or
  waiting out a retry backoff; `outbox-due-age` how long the oldest due row has waited past its send
  time, 0 when none is due. A failing webhook holds the depth up while the due age stays near 0, since
  a backoff is not a wait; a due age that grows says the sender is not reaching its rows.
- **Settlement**: `sweep-duration`, `sweep-count` and `sweep-failure-count`, each at two instances,
  `command-settlement` and `event-rule`. A pass that succeeds writes its failure count as 0, so
  [Platform health](/user-guide/platform/platform-health/) reads each sweep's failures against its passes.
- **Rule evaluations**: `rule-evaluation-failure-count` is the component event rule evaluations that failed
  in the window (a deadlock, a recompute fault). The sample landed and its due mark stays, so the next
  pass of the evaluation pipeline evaluates the series again; `rule-evaluation-mark-failure-count` is those whose
  retry could not be recorded either, which only a later sample or the reconcile pass picks up. Both stay
  0 when healthy.
- **Evaluation wakes**: `eval-wake-publish-count` is the wakes this server published to the server
  holding their partition in the window, and `eval-wake-publish-failure-count` the ones NATS refused;
  `eval-wake-over-cap-count` the wakes too large to publish, which the due mark carries; and
  `eval-wake-received-count` the wakes this server received for the partitions it holds. A refused or
  over-cap wake costs latency, never an evaluation. Failures and over-cap stay 0 when healthy
  ([the wake](/developer/architecture/messaging/#the-evaluation-wake)).
- **Evaluation lag** (#3363): `eval-mark-oldest-age` is how long the oldest unspent due mark of each
  kind (`calc-component`, `calc-system`, `component-event`, `system-event`) has waited, by kind, 0 when
  a kind has none; it grows when the evaluator is stopped or behind. `eval-pass-lag` is how long ago a
  holder last completed a pass over each partition, by partition: the holder stamps its last pass per
  partition it holds at most once every five seconds, and a pass that only skipped stamps too, so
  freshness is shown without a write per skipped evaluation. `eval-pass-count`, `eval-evaluated-count`
  and `eval-skipped-count` are the window's passes, the rule evaluations they ran and those the
  fingerprint skip passed over, so evaluations per pass is the second over the first. The capacity
  model reads them.
- **Queues** (#3281): each measured queue is one registration with the queue reporter
  (`internal/platformmetric`), which writes four figures a window at the queue's name as the instance:
  `queue-arrival-rate` (items a second), `queue-service-time` (the mean ms one worker spent on one item,
  not written for a window with no arrival), `queue-workers` and `queue-utilization`, arrival times
  service over workers (1 is every worker busy, above 1 the queue grows). Five queues are measured.
  *Ingest* is the landing pool: a landed batch is an arrival, the time it held a landing slot its
  service, the slots its workers. *Evaluation* is read once per rule kind (`evaluation:component_event`,
  `evaluation:system_event`, `evaluation:component_calc`, `evaluation:system_calc`) from the pipeline's
  cost reports: evaluations are the arrivals, the time of every unit of the kind the service, one worker,
  because the pipeline serves on one goroutine. The *calc tick* (`calc_tick`) counts a pass as an arrival
  and its duration as the service, on one worker. The *outbox* counts a notification delivered as an
  arrival and its take, send and record as the service, on the one drain worker. The *database pool*
  (`database_pool`) counts a connection use as an arrival and the time it was held as the service,
  against the pool's size. The worklist and the outpost poll pools are not measured.
- **Forecast** (#3281): a platform job on the clock (every five minutes, on the server holding its lease)
  reads the platform metric history through the gateway and writes two figures per queue.
  `queue-forecast-utilization` is the utilization expected at the driver tasks' configured cadence: the
  ingest queue's latest utilization scaled by the samples a second the tasks ask for (each task's last
  observed samples per poll over its shortest poll interval) against the samples a second landing now,
  never below the measured reading; a task never polled has no observed yield and is not forecast; the
  other queues read their latest utilization. `queue-saturation-days` is the days until the straight line
  through the queue's daily mean utilization over the last 14 days reaches 1 (0 when it is there, 365 when
  it never gets there); it is written only once the queue has 3 days of history, and a day's mean is taken
  per server and the busiest server read. Two seeded rules read them, `queue-forecast-high` (at the
  `capacity-forecast-threshold` variable, 0.8, clear 0.05 under it) and `queue-saturating` (within the
  `capacity-saturation-horizon-days` variable, 7, clear a day past it), so a threshold is a variable write.
  The variables are platform variables the boot seed creates and never overwrites.
- **Live cost** (#3281): `eval-rule-duration` and `eval-rule-evaluated-count` are the mean ms one
  evaluation of a rule took and its evaluations, by rule id, for the 200 rules that cost the most in the
  window; a unit's time is shared among the rules it evaluated by their evaluations. The rules below
  that cut roll up per rule kind in `eval-tail-duration` and `eval-tail-evaluated-count`.
  `task-poll-samples` and `task-poll-count` are the mean samples one poll returned and the polls that
  landed, by driver task id, for the 200 tasks that returned the most, the rest rolled up by transport in
  `task-tail-poll-samples` and `task-tail-poll-count`. `series-bytes` is the stored bytes one metric
  series costs, from the series table, the hot partitions and the rollups over the series held.

These read the server's clock against its own database, so unlike ingest lag no outpost clock is in
them ([ADR-1628](/developer/architecture/decisions/adr-1628/)).
The rules that alarm on the server itself, `rule-sweep-stalled` among them, are on
[self-monitoring](/developer/architecture/self-monitoring/#self-monitoring-the-servers-account-of-itself).

## Limits today

- **A job the lease cut short runs again.** A lease can move mid-run, so a job on the clock is idempotent and a run cut short is not recorded as done; a nudge announced while the worklist forwarder's lease moves is lost, and costs that outpost only the wait until its scheduled pull.
- **No consumers on the bus for derivation, actions or persistence.** Ingest, rules and notifications run inline or on ticks, not as competing consumers on the bus. Tracked in [#2611](https://github.com/hyperscaleav/omniglass/issues/2611).
- **No backtest or reconcile.** A changed calc or event rule cannot be re-run over retained samples and diffed against its old output, and no loop compares declared values with observed ones and acts on drift. Tracked in [#526](https://github.com/hyperscaleav/omniglass/issues/526).
