---
title: Messaging
description: "The bus between the server and its outposts: the subject grammar and its grants, how a batch is acked after it lands once, the loss ratio that accounts for every item, and the figures the server measures itself by."
sidebar:
  order: 303
---

Omniglass has two typed contracts. The [public API](/developer/architecture/api/) is HTTP. This page is the
other one: a **NATS subject contract**, carrying the server's traffic with its
outposts. The server embeds the NATS server (`internal/bus`), so there is no broker to run, and the embedded members of several servers can [join as one cluster](#a-clustered-bus).
**Postgres is the system of record; the bus moves, and holds only [hot-path state that need not survive](#non-durable-hot-path-state).** Operators never connect to the bus: the
console reads over HTTP, live included ([below](#the-live-console)).

## Subjects and grants

Every control-plane subject is `og.v1.<verb>.<outpost>`, the outpost's name the last token and
exactly one token.
That lets the server subscribe one wildcard per verb (`og.v1.worklist.*`) and lets an outpost's
credential be an explicit allow-list of its own subjects (`outpostPermissions` in `internal/bus`):

| Verb | Direction | What it carries |
| --- | --- | --- |
| `worklist` | outpost asks, server answers | the outpost's whole worklist, gzipped past 64 KB ([outposts](/concepts/collection/outposts/)); an endpoint-by-endpoint sync against a manifest is the planned design ([ADR-1586](/developer/architecture/decisions/adr-1586/), #2606) |
| `worklist-changed` | server to outpost | an empty nudge to pull now, sent when a commit changes the outpost's worklist ([outposts](/concepts/collection/outposts/#the-change-nudge)) |
| `heartbeat` | outpost to server | the outpost's check-in |
| `telemetry` | outpost asks, server answers after the commit | each tick's `TelemetryBatch`, [acked after it lands](#ingest-a-batch-is-a-request) |
| `command`, `commandstatus` | outpost asks, server answers | the outpost's command queue pull, and its execution reports, each answered after it is recorded ([commands](/concepts/telemetry/commands/)) |
| `run` | server asks, outpost answers | an on-demand run of one task |
| `enroll` | outpost asks, server answers | a certificate request, and the certificate. A connection made with an enrollment token may use this and nothing else |
| `renew` | outpost asks, server answers | the same, for a new certificate over the same key |
| `simlist`, `simhit`, `simop` | both ways | the [simulator](/concepts/collection/simulation/) beside the outpost, which holds its credential |
| `simobs`, `tally` | server asks | what the simulated endpoints observed and what the outpost tallied sending ([simulation](/concepts/collection/simulation/#what-an-endpoint-observed)) |

An outpost may also subscribe to its own reply namespace, `_INBOX.<outpost>`, and send one reply to
each request it receives. The grant is derived from the outpost's identity alone: it is a coarse
transport fence, not a second copy of the access model, which stays in the
[Storage Gateway](/developer/architecture/storage/).

Addressing is **outpost-anchored and batch-granular**: a sample has no subject of its own, and its
name is payload, not topic. A subject per sample would explode the grant grammar without adding a
fence, and the consumer needs the whole batch anyway.

The push path's subject, `og.v1.api.telemetry`, sits in a segment of its own rather than under
`og.v1.telemetry.*`, so no outpost's grant can reach it. It is **trusted by subject**: the server lands
a push under it for `POST /telemetry:push` (whose route already checked the caller's scope) and for
`POST /webhooks/{token}`, and the landing believes the owner a batch names only because of the
subject it carries. Nothing is published there; a batch on an outpost's subject that names an owner is
refused.

## The ingest paths

Three paths carry telemetry in, and they meet at one write path, so none drifts from the others'
semantics (how a sample is landed is [metrics and properties](/concepts/telemetry/properties/)):

- **An outpost** sends one `TelemetryBatch` per tick as a request on `og.v1.telemetry.<outpost>`,
  carrying a task group for each task it ran. The server binds each group's owner from its task's
  endpoint; the outpost names no owner ([collection](/concepts/collection/)).
- **A push**: `POST /telemetry:push` lets a scoped caller push as one component, and the API lands the batch
  in the request, through the landing function and pool an outpost's batch uses, and answers after
  the commit, so a pushed sample lands exactly as a collected one does. A service's `records` are
  placed by [its relationships](/concepts/fleet/relationships/#a-service-that-sends-its-own-records),
  all of a batch in one read.
- **A webhook**: `POST /webhooks/{token}`, whose token names one endpoint, is authenticated by its
  driver's scheme and mapped by its listeners, then landed in the request as a push is, with the
  endpoint's component as owner.

Raw log lines ride any of the three in the same batch and land on their own untyped lane
([ADR-0066](/developer/architecture/decisions/adr-0066/)).

## Ingest: a batch is a request

An outpost sends each batch as a core NATS request on its own telemetry subject, and a server replies
only after the batch's Postgres transaction has committed
([ADR-3300](/developer/architecture/decisions/adr-3300/)). The reply is the outpost's word that the batch
is stored: until it arrives the batch stays in the outpost's [spool](/concepts/collection/outposts/#delivery-a-batch-lands-once),
so a server killed before its commit, or after it and before the reply, loses nothing. The batch lands
on a surviving server, and its receipt holds a copy that already landed to a no-op.

The server subscribes to `og.v1.telemetry.*` in the one queue group, `omniglass-server`, so one server
takes each request. It answers with one word:

| Word | Meaning | The outpost |
| --- | --- | --- |
| `ok` | the batch committed, or its receipt held it to a no-op, or it was refused for good and the refusal recorded | drops it from the spool |
| `busy` | the server cannot take it now and holds nothing against it: its landing pool is full, the database is away, or the server is stopping | backs off and sends it again, uncounted |
| `retry` | the landing failed while the database answered (a constraint or data error), or ran out its two-minute deadline | backs off and sends it again, counted toward the abandon bound |
| `refused` | the request can never be taken (no batch id) | drops it |

**One batch in flight per outpost.** An outpost sends the head of its spool and waits for its word
before it sends the next, so its batches land in the order it sent them, across servers and retries.
Order matters for a property series, whose transition guard compares each value with the series'
latest; a metric or an event lands by its own `ts`, stamped at the edge, in any order. The cost is that
an outpost's throughput is one commit round trip a batch, and batch size is the lever. Retries back off
exponentially from a quarter second to 15 seconds, each wait jittered over its upper half, so a server
that restarts does not meet every outpost's backlog at once. A connection that drops with the request in
flight ends the wait at once; a request the queue group handed to a server that then died, while the
outpost's own connection is up, is answered by no one, and the outpost waits out its 30-second ack timeout
before it sends the batch again.

**A bounded landing pool, and `busy`.** Each server lands at most as many batches at once as its
database pool holds less one connection (four when the pool's size is unknown, never fewer than one),
sized per process, so servers on one database each size their own; `pool_max_conns` in the DSN is the
knob ([ADR-3302](/developer/architecture/decisions/adr-3302/)). The retired `OMNIGLASS_INGEST_PARTITIONS`
is ignored and warned about on every boot it is set. A request that finds
every slot taken is answered `busy` at once and queued nowhere, so a database that stalls backs the
batches up into the outposts' spools, not into the server's memory or the bus. A push waits for a slot
up to five seconds, and a landing that fails is tried again under the push's one id, three attempts in
all, before the route answers `503`.

**An upgraded install's stream.** A release before this path stored every outpost batch in a JetStream
work-queue stream, `OG_TELEMETRY`, and an install upgraded from one still holds it. Left alone it would
keep capturing the telemetry subject and answer each request with its own stream ack ahead of the
server's word, and the batches it held would never land. So the boot, before it opens the request
subscription, moves the stream off every subject a publisher uses (to `og.v1.legacy-telemetry.>`, keeping
what it stores), lands its stored batches through the same landing function (each held to a no-op by its
receipt if it had already landed), and deletes the stream and its durables once it is empty. One server
does this under a Postgres advisory lock; the others wait for it and find nothing to do. JetStream
stays enabled in this release only for that drain, and only on a single member whose store holds the
stream: a store without it, such as a fresh install's or one the drain has emptied, boots with no
JetStream, and so does every clustered member. An outpost also ignores any reply that is not one of the four
words above, so a stray reply is never read as a failed landing: it waits on for the server's word or its
timeout.

The batch carries its id in the `Nats-Msg-Id` header, minted once and kept, with its bytes, across every
retry; a request with none is refused, since a retry of it could land twice. A request's reply subject
is honored only inside the outpost's own inbox (`_INBOX.<outpost>.`): the reply is sent by the server's
full-permission client, so a reply subject naming anything else is dropped unread. The outpost also
sends how many times a landing has failed (`Og-Attempt`); a batch whose landing has failed a hundred
times is recorded `abandoned` and acked, so one batch that can never land does not hold every batch
behind it. A server that is told to stop finishes and answers the batches it took; one that dies answers
none, and its outposts send them again.

The worklist and heartbeat are plain request-reply, so their server side is a subscription, not a
durable. On a shared bus every server holds each subscription, so the rule is per subject
([ADR-3266](/developer/architecture/decisions/adr-3266/)): a handler that writes to Postgres or replies is a queue
subscription in one group, `omniglass-server`, so one server takes each request. That is the worklist pull,
the heartbeat, the command pull, the command status and the sim list's reply. A handler that only fills this
server's in-memory state, which the API on every server reads, stays a plain subscription so every server
hears it: the sim hits, and the sim list's record of the simulator (the sim list is subscribed both ways).
The command pull also claims its rows: the stamp that marks commands dispatched takes them `FOR UPDATE SKIP
LOCKED`, so a retry reaching a second server cannot claim a command a first pull holds: at most one concurrent
claim per command. A claimed command whose reply never reaches the outpost (a request that timed out, a
server lost after its commit) is redelivered after the redelivery wait (30 s), and the outpost's memory of each
command's outcome makes the repeat harmless. A pull that loses the claim returns without the command, so if
the winner's reply was lost the command waits out that wait. A server that stops drops any heartbeat already
buffered to it, which the outpost's next heartbeat recovers. Each of these handlers bounds its database work (10 s; an outpost's
authentication 5 s), because a subscription runs its messages one at a time and a database cut off at the network
would otherwise hold every message behind it: a call that runs out fails as a database error does, so a heartbeat
is dropped, a command pull goes unanswered for the outpost to repeat, a status is answered retry, and the
authentication is refused. A command's status is a request the server
answers after it has recorded it, and the outpost sends it again until it does
([ADR-3300](/developer/architecture/decisions/adr-3300/)); a status for a command already stamped is acked
and changes nothing, so a copy sent to a second server is harmless. A second server takes its share of the telemetry requests by joining the same group
([scaling](/developer/architecture/scaling/)).

## A clustered bus

Each server's embedded member can join the others as one core NATS cluster over routes
([ADR-3267](/developer/architecture/decisions/adr-3267/), reshaped by
[ADR-3302.2](/developer/architecture/decisions/adr-3302-2/)); an external NATS cluster is a later
option and is not built. The cluster runs no JetStream, so it elects no leader and needs no quorum: two
servers are a cluster that survives losing either, and nothing in it is replicated. The variables are in the
[server reference](/deployment/container-image/#configuration):

- `OMNIGLASS_BUS_CLUSTER_ADDR` is the route listener; empty keeps a single member, as one server runs.
  `OMNIGLASS_BUS_ROUTES` names the other members, or one seed, and `OMNIGLASS_BUS_CLUSTER_ADVERTISE`
  the address the others should dial.
- `OMNIGLASS_SERVER_NAME` is the member's name and must be unique and stable when clustered.
- `OMNIGLASS_BUS_CLUSTER_SECRET` is required when clustered: every route presents it and every member
  demands it, so a member with the wrong secret cannot join.

A batch survives a member's loss in the outpost's spool, not by replication: the bus holds no batch
between a send and its commit. A member that boots ahead of its peers serves its own clients at once and
gains the routes as the peers come up, so a boot never waits on the others. An upgraded install that
still holds batches in the earlier release's stream in a member's store cannot start that member
clustered: it refuses to boot, naming the step, which is to drain on a single member first and then
cluster. A member whose stream is empty boots, and the stream stays on disk. Carrying a single
member's store into a cluster is tracked in [#3273](https://github.com/hyperscaleav/omniglass/issues/3273).

An outpost is still handed one URL by the claim exchange and learns the other members from the
cluster's own gossip, so an outpost connected through a member that dies reconnects through another and
its spool's batches land once each, the one in flight sent again to a member that is up. Behind one load-balanced address, set
`OMNIGLASS_BUS_CLIENT_ADVERTISE=none` so the members gossip no client address.

### Every client connection is TLS

The bus takes no plaintext client, and TLS starts before the first NATS message
([ADR-1250](/developer/architecture/decisions/adr-1250/)). All members sign their certificates with the one
certificate authority kept in Postgres, so an outpost that reconnects through another member trusts it too.
An outpost shows a certificate from the same authority, and any member can check it: the hash of its key is in Postgres.
Every 15 seconds each member cuts its own connections whose certificate has been ended.
The server's own clients connect the same way. The routes between members are not encrypted yet
([#3293](https://github.com/hyperscaleav/omniglass/issues/3293)).

### Delivery: a batch lands once

Exactly-once outcomes come from three parts together
([ADR-0453](/developer/architecture/decisions/adr-0453/),
[ADR-0311](/developer/architecture/decisions/adr-0311/)):

- **The ack follows the commit.** A sender lets go of a batch only once a server has committed it and
  said so ([above](#ingest-a-batch-is-a-request)). The push route answers `202` after the commit and
  `503` after three attempts; an outpost holds an unacked batch in its spool and sends it again,
  backing off, until it is
  ([outposts](/concepts/collection/outposts/#delivery-a-batch-lands-once)).
- **A batch id kept across retries.** Each batch carries an id (a UUIDv7) minted once and kept, with its
  bytes, across every retry, so a copy is recognizable to whichever server takes it.
- **An idempotent sink.** The server lands every lane of a batch in **one transaction** whose first
  statement writes the batch's **receipt** (`telemetry_receipt`), and replies after the commit. A
  failure part way writes nothing, and a batch whose receipt exists writes nothing, so a retry after a
  lost reply, to the same server or another, lands each row once. A receipt that exists is answered
  `ok`. Receipts are kept a day, well past the outpost's twelve-hour spool age.

The unit that fails is the task group, not the batch: a group the gateway refuses (its owner gone,
its writer refused, a value Postgres refuses) is skipped and its siblings land under the one receipt.
A transient failure is answered `retry` and the outpost sends the whole batch again after a growing
wait. Every value the database could refuse is cleaned first (a NUL byte in text or jsonb becomes
U+FFFD), so one stray byte cannot lose the rows beside it.

An ack is as durable as Postgres: the reply follows the commit, so a batch acked before a restart is
in the database, and the bus holds no batch between a send and its commit.

### Accounting every item: the loss ratio

A batch landing once does not say every item in it reached the store. The **loss ratio** does, and
reads the same for every telemetry kind (metric, property, event, log) at every hop:
`loss = (in - out) / in`. Healthy is exactly 0, so reading it needs no knowledge of a kind's
internals. A kind with nothing in has no ratio, never a 0
([ADR-1641](/developer/architecture/decisions/adr-1641/)).

The hops, in the order an item crosses them:

1. **Schedule** (counted in runs): an outpost's dispatcher counts each due on a task's schedule in and
   each run it makes out, per kind the run produces. A due it passes over (the last run still in
   flight) is lost as `skipped`.
2. **Outpost**: the spool counts each item it was handed in and each item a server acked out.
3. **Ingest**: each item a landed batch carried takes exactly one outcome.
4. **Sim** (lab only, counted in requests per protocol): what the simulated endpoints settled
   against what the outpost sent.

End to end composes as `1 - prod(1 - loss)` over the hops a kind crosses.

**The ledger rides on the batch.** An outpost's spool stamps each batch with a `DeliveryLedger`: the
spool's `boot` (a UUIDv7 minted at start), a dense `seq`, `resolved` (every earlier batch of the boot
had left the spool when this one was minted), and per kind the items it carries and the items the
boot minted before it. A retry resends the same bytes, so a missing batch leaves a hole in `seq` whose
size the neighbors' offsets give, whatever order they arrived in. The spool names its own losses on
the ledger too: the runs of seqs it dropped, each with its cause (`spool-overflow`, `spool-expired`,
`bus-refused`, `self-log-overflow`, `encode-failed`, `spool-unreadable`), carried until a later batch is acked.
A hole the outpost does not account for was shipped and never landed, and reads at ingest as
`missing`.

**The receipt is the accounting row.** The landing transaction writes the ledger and each item's
outcome on the batch's receipt, so the accounting commits exactly when the data does. The outcomes:

- **out**: `stored` (a value whose record no relationship names is stored too, under the record, and shows in the
  service's [unmatched records](/concepts/collection/#shared-api-collection-one-component-many-owners));
  `coalesced` (an unchanged property value the transition guard skipped on purpose); `unmatched` (only in a
  ledger an older release wrote, which did not store such a value); `task-gone`
  (the batch's task no longer exists: the operator deleted what it measured, so there is nothing to
  store it for and nothing lost).
- **lost**: the refusals (`refused-unregistered`, `refused-writer`, `refused-instance`,
  `refused-invalid`, `refused-empty`, `refused-write`), `orphaned` (its task still exists but is placed on another outpost),
  `unidentified`, `missing`, and the causes a whole batch is given up for (`refused-owner`,
  `refused-task`, `refused-batch`, `refused-metadata`, `abandoned` after its hundredth failed landing).

A refusal counts as loss on purpose: counting it out would let a fleet refusing a third of its samples
read 0. The read names the largest outcome behind a loss as its **cause**. A copy's items, a batch sent again after it landed, are
counted as `deduplicated` beside the ratio, never inside it, so a retry storm cannot dilute real loss.

A batch given up whole still records a **Term receipt** carrying its ledger and every item under the
cause, so the loss says why; a later copy that lands replaces it.
An undecodable batch has no ledger to read, so its items stay `missing`.

**The push lane keeps its own ledger.** The server stamps each pushed batch as it lands it (one
`boot` per server process), and the read gives the push lane rows of its own
([ADR-1696](/developer/architecture/decisions/adr-1696/)).
Pushes land one at a time, so a push waits for its turn, and one that waits past 5 seconds is
refused with `503` before anything is minted. That is the push lane's **publish** row, counted in
pushes rather than items
([ADR-1746](/developer/architecture/decisions/adr-1746/)).

A window counts the receipts minted in it, a gap belongs to the receipt below it (so adjacent windows
sum), and a boot whose gaps could still fill reads **unsettled**, with no ratio.
`omniglass lab measure` prints the table ([lab](/developer/contributing/lab/measuring/#reading-the-delivery-table)), and
[Platform health](/user-guide/platform/platform-health/#lost-work) reads the same hops live.

An outpost's spool is kept on disk, so an outpost that restarts with batches in it sends them on its
next start, under the boot that minted them, and a carried batch the next boot drops is counted as lost
on that boot's ledger ([outposts](/concepts/collection/outposts/#delivery-a-batch-lands-once)). The old
boot still never settles: no batch it minted later says its tail is complete. The read names such a
boot's unshipped tail beside the table. What an outpost held only in memory, because it could not use
its spool folder, still goes with the process, and nothing that landed says how many items it held;
counting that on the outpost hop is not built.

## Non-durable hot-path state

JetStream is where state goes that makes the hot path cheaper but need not survive a restart
([ADR-3216](/developer/architecture/decisions/adr-3216/)); anything that must survive is a Postgres
row through the [Storage Gateway](/developer/architecture/storage/).

| State | JetStream primitive | Why it fits |
|---|---|---|
| A cache or an input fingerprint | a key-value bucket, history 1, a TTL where entries age out | last value wins, read by key, replicated in a cluster |
| Ownership of work and its epoch | a key-value bucket (create or compare-and-swap on the revision) | one writer per key, a changed revision is a new epoch |
| Work marks to coalesce | a stream with `MaxMsgsPerSubject: 1`, one subject per item | many changes to one item collapse into one pending mark |

Every use says how its loss is recovered from Postgres (a miss recomputes, a lost mark is caught by a
reconcile pass that reads only what changed since its watermark, by index) and has a test that drops
it. Every use also: keys a cached value by a version Postgres owns, or invalidates it after the commit
that changes it, and trusts Postgres when they disagree; takes ownership by create or compare-and-swap
on the revision, never from a direct-get read a follower may serve stale; flushes or re-epochs when the
database's restore generation changes; sets a maximum size and, where entries age, a TTL, and reports size, hit rate and
evictions on platform health; and stays on server-side subjects the outpost and push grants cannot
reach. Anything that guards an external effect (a notification's, command's or webhook's dedup or
already-sent marker) is not this kind of state: losing it sends twice, so it stays in Postgres with the
outbox. A mark that must be atomic with a
Postgres write stays in Postgres beside it, as the calc pending set does
([ADR-0148](/developer/architecture/decisions/adr-0148/)).
[Where state lives](/developer/architecture/state-placement/) places each kind of state and measures
what a KV put, a compare-and-swap and a coalescing publish cost beside a Postgres commit.

## The evaluation wake

A landing that carries a sample a component event rule reads writes that series' durable due mark in
its own transaction and evaluates nothing. Once the transaction commits it tells the server that evaluates
the series, so that server evaluates it now and not at its next read of the marks. That wake is a core NATS
publish:

- **Subject.** `eval.wake.<partition>`. A partition is a stable hash of the component's evaluation key
  (FNV-1a of the key, mod a fixed 64, one constant in `internal/storage`), so every series of a system,
  location or the fleet reaches the same partition. The subject is server-internal: an outpost's grant
  does not reach it.
- **One subscriber.** The holder of a partition subscribes to its subject, with no queue group, so a
  wake is delivered once. A server that lands a sample for a partition it holds hands it to its own
  pipeline and publishes nothing. A server reads the partitions it holds every second and subscribes or
  unsubscribes to match.
- **Fire and forget.** The publish waits for no reply and runs after the ingest commit. A publish that
  fails is counted and logged, never fails the landing.
- **Capped.** The wake carries the samples themselves, so the holder evaluates them in order without a
  read. A partition's wakes from one landing that encode past 64 KiB publish nothing and are counted.
- **The due mark is the safety net.** A wake that is dropped, over the cap, published to nobody or
  received by a server that no longer holds the key costs latency, never an evaluation: the holder's
  backstop reads the marks no wake served and evaluates them. Nothing decides an outcome from the wake.

`eval-wake-publish-count`, `eval-wake-publish-failure-count`, `eval-wake-over-cap-count` and
`eval-wake-received-count` are the wake path's [platform metrics](/developer/architecture/workers/).

## The pipeline, end to end

What is built, from the edge to an alarm:

```d2
direction: right
classes: {
  box: { style.border-radius: 8 }
}
outpost: "outpost\npoll · listen · parse" { class: box }
push: "push · webhook\n(server routes)" { class: box }
lanes: "landing pool\nconfine · land under receipt" { class: box }
pg: "Postgres\nmetric · property · event · log_line" { shape: cylinder }
ticks: "server ticks\ncalc · rule sweep · notifications" { class: box }
outpost -> lanes: "request on og.v1.telemetry.<outpost>"
push -> lanes: "landed in the request"
lanes -> pg: "one transaction a batch"
pg -> outpost: "ok, after the commit"
pg -> ticks: "pending marks · rows"
ticks -> pg: "derived samples · alarms · deliveries"
```

The edge parses a device's answer into samples, so no raw payload crosses the bus
([collection](/concepts/collection/)). The landing pool confines each group to the outpost's own
tasks and lands it; the landing transaction writes a due mark for each event rule and calc rule the batch feeds,
and the holder's evaluation pipeline evaluates them on its tick. Everything downstream of the store runs on the server's ticks
([workers](/developer/architecture/workers/)). The landing pool does admission and persistence inline,
and the record lane's work runs on ticks over Postgres rows
([ADR-0618](/developer/architecture/decisions/adr-0618/)).

## Measuring the pipeline

The server measures its own pipeline and lands the figures on its platform component once a report
window (`collection.report_seconds`), beside its request timing
([self-monitoring](/developer/architecture/self-monitoring/#self-monitoring-the-servers-account-of-itself)). Every
failure count sits beside its attempts, so a loss reads as a ratio where 0 is healthy.

- **`ingest-lag`, `ingest-lag-max`**: the server's clock at the batch's commit minus the sample's
  `ts`, so it covers the whole trip from the outpost's spool to the landing. `ingest-lag` is the
  window's mean over each batch's newest and oldest sample, `ingest-lag-max` its worst. Healthy is a
  few seconds. The seeded `ingest-lag-high` rule opens a warning alarm when `ingest-lag-max` holds
  over 30 s for 2 minutes. Lag subtracts two clocks, so an outpost clock ahead of the server's reads
  short, even negative; a negative lag is kept as the evidence of skew
  ([ADR-1628](/developer/architecture/decisions/adr-1628/)).
- **`ingest-batch-count`, `ingest-sample-count`**: the batches committed and the samples they
  landed. A copy its receipt held to a no-op adds nothing.
- **`delivery-in-count`, `delivery-out-count`, `delivery-loss-ratio`**, per item kind: the ingest
  hop's loss over the window, the same three keys an outpost writes for its own hop
  ([self-monitoring](/developer/architecture/self-monitoring/#self-monitoring-every-outposts-account-of-itself)). All three land
  every window, the ratio 0 when nothing came in.
- **`ingest-lane-busy`**: the share of the landing pool's capacity the window's landings held (the
  time they took, over the window times the pool's slots). Near 1, the pool is the ceiling and
  servers answer `busy`; low with a high lag, the lag is upstream of it.
- **`ingest-busy-reply-count`**: the requests the window's pool answered busy because every landing
  slot was taken, written every window, 0 when none. The outpost keeps the batch and sends it again,
  so it counts push-back, not loss; a count that rises at every report is the pool behind its
  arrivals, and the batches it turned away wait in the outposts' spools, which each outpost reports as
  the batches it holds. There is no stream on the request path, so no stream position is reported.
- **`bus-telemetry-ack-failure-count`**: batches whose reply could not be sent after the commit. The
  receipt holds the outpost's copy to a no-op, so this costs work, not rows.
- **`bus-worklist-pull-count`**, per outcome (`served`, `read-failed`, `oversize`, `respond-failed`,
  `expired`, `abandoned`, `busy`), and **`bus-worklist-reply-bytes-max`**: every outcome but
  `served` is a loss, and a reply nearing the bus payload limit is the
  warning before `oversize`.
- **`bus-request-count`, `bus-request-failure-count`**, per path (`heartbeat`, `command-pull`,
  `command-report`).
- **`push-lane-publish-count`, `push-lane-refusal-count`, `push-lane-turn-wait-p99`,
  `push-lane-turn-wait-max`**: the push lane's landing turn.

A count reads its window's sum, then one zero after its last activity, then nothing; a gauge reads
nothing in a window with no observation, so a missing figure means no activity. What the figures say
about scaling is on [scaling](/developer/architecture/scaling/#scale-up-or-scale-out-what-the-figures-say); the
calc, notification and sweep figures are on [workers](/developer/architecture/workers/#measuring-the-ticks).

## The live console

The console follows live data over HTTP, never the bus, so the live path has no authorization model
of its own. `GET /views:watch` is one Server-Sent Events stream per tab that carries every binding's
new rows from the ingest landing point, each binding resuming from the cursor its `POST /views:run`
history was read at, with no gap and no duplicate at the seam. It is gated and scoped as the history
read is, and bounded in lifetime so its scope never goes stale
([views](/developer/architecture/views/)). Beside the rows it names the topics a write moved (a component or a
system whose health recomputed, which an alarm's raise or clear, a slot or a member change makes), as
`changed` notices published after the write commits, so the console refetches a record's read only
when it changed
([ADR-2731](/developer/architecture/decisions/adr-2731/)).

The tail carries what the landing pool lands and the entity changes a health recompute names. Rows a
calc or event rule derives, and a change to a scoped collection (a list page's), are not on it.

## Limits today

- **Partition placement is not built.** Which server holds which partition comes from the evaluation seam: a server holds every partition, so a clustered pair evaluates everything on each and the wake is delivered in process. A test injects a two-server split to exercise the publish. Real assignment, with leases in Postgres and epochs, is the placement leader. Tracked in [#3269](https://github.com/hyperscaleav/omniglass/issues/3269).
- **One NATS account.** The bus is one NATS account, not one per tenant. Tracked in [#529](https://github.com/hyperscaleav/omniglass/issues/529).
- **Unshipped tail is uncounted.** Counting a killed boot's unshipped tail on the outpost hop is not built; the read names the boot but not how many items it held. Tracked in [#1733](https://github.com/hyperscaleav/omniglass/issues/1733).
- **Ingest is inline.** The landing pool does admission and persistence inline, and the record lane runs on ticks over Postgres rows, with no admission consumer, persistence consumer or CDC publisher. Tracked in [#2611](https://github.com/hyperscaleav/omniglass/issues/2611).
- **The live tail is partial.** The live stream does not carry rows a calc or event rule derives, or a change to a scoped collection such as a list page's. Tracked in [#1830](https://github.com/hyperscaleav/omniglass/issues/1830) and [#2732](https://github.com/hyperscaleav/omniglass/issues/2732).
- **Little uses the KV, and no object store.** JetStream KV is the sanctioned home for [non-durable hot-path state](#non-durable-hot-path-state), and nothing uses it today (the clock's leases are Postgres rows, [ADR-0419](/developer/architecture/decisions/adr-0419/)); config, locks, keyed leader election and the permission cache do not use the KV or object store. Tracked in [#529](https://github.com/hyperscaleav/omniglass/issues/529).
- **One batch in flight per outpost.** An outpost's backlog drains at one batch a commit round trip, about 20 minutes for a full 10,000-batch spool at 120 ms a batch; batch size is the lever, and pipelining by ledger sequence is a later option if a soak shows backlogs drain too slowly. Tracked in [#3218](https://github.com/hyperscaleav/omniglass/issues/3218).
- **Routes are not encrypted.** A clustered bus authenticates routes by the cluster secret but does not put TLS on them, so keep the route network private. Tracked in [#3293](https://github.com/hyperscaleav/omniglass/issues/3293).
- **A simulator's first hits can read as silent.** A server whose recorder has not yet listed the simulator can refuse the simulator's first hits, so that server's lab view can read the simulator as silent until its next batch. Lab only. Tracked in [#3266](https://github.com/hyperscaleav/omniglass/issues/3266).
- **The chart does not cluster.** The Helm chart still refuses more than one server replica. Tracked in [#3274](https://github.com/hyperscaleav/omniglass/issues/3274).
