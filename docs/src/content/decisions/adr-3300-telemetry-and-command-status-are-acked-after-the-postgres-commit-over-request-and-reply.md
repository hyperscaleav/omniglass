---
title: "Telemetry and command status are acked after the Postgres commit, over request and reply"
date: 2026-12-06
status: Accepted
summary: "An outpost sends each telemetry batch as a core NATS request and keeps it in its spool, one batch in flight, until a server in the control-plane queue group replies after the batch's Postgres commit; the push path lands in the request and answers after the commit; a command's status is a request answered after it is recorded. Each server lands through a bounded pool and answers busy when it is full. This supersedes the lanes of ADR-1896 and the JetStream publish of ADR-0453 in part."
refs: [3300, 3218, 311, 1641, 1896]
---

- **Date:** 2026-12-06 | **Status:** Accepted | **Pages:** [messaging](/developer/architecture/messaging/#ingest-a-batch-is-a-request), [storage](/developer/architecture/storage/#ingest-lands-a-batch-in-one-transaction), [outposts](/concepts/collection/outposts/#delivery-a-batch-lands-once)
- **Decision:** (#3300, #3303, under #3218.)
  1. **The reply follows the commit.** An outpost sends each batch as a core NATS request on its own
     telemetry subject, under its `Nats-Msg-Id`. A server in the queue group `omniglass-server` lands it
     through the one landing function the lanes used, in one transaction with its receipt
     ([ADR-0311](/developer/architecture/decisions/adr-0311/)), and replies only after the commit: `ok`
     (landed, held to a no-op by an existing receipt, or refused for good with the refusal recorded),
     `busy`, `retry`, or `refused` (no batch id). The outpost drops the batch on `ok` or `refused` and
     sends it again on anything else. A server killed before its commit leaves the batch in the spool; one
     killed after it and before the reply leaves a copy the receipt holds to a no-op. Either way the batch
     lands once, on whichever server takes the retry. One known edge, reachable only at the spool's caps
     (12 hours or 10,000 batches): a batch the spool drops by age or overflow while a stalled server may
     still commit it can land after the batch sent next. The caps are unchanged.
  2. **One batch in flight per outpost.** The spool sends its head and waits for its word, so an
     outpost's batches land in the order it sent them across servers and retries, as the one batch in
     flight of a lane held (ADR-1896), and the 32-batch window is gone. Throughput per outpost is one
     commit round trip a batch, so batch size is the lever. Ordering by the spool's ledger sequence, with
     server-side gap checks, is the later option if a soak shows backlogs draining too slowly (about 20
     minutes for a full 10,000-batch spool at 120 ms a batch).
  3. **Retries back off with jitter.** The wait doubles from a quarter second to 15 seconds and is jittered
     over its upper half, and a connection that drops with the request in flight ends the wait at once
     rather than at its 30-second timeout. A request the queue group handed to a server that then dies,
     while the outpost's own connection stays up, is answered by no one, so that outpost waits out the
     30 seconds before it sends the batch again; the queue group does not prefer the receiving server's
     own subscriber, so this is any outpost's case when any server dies with its batch. A server that
     restarts does not meet every outpost's backlog in one burst. A busy or failed landing holds the spool as a lost reply does, and the outpost keeps the
     batch until it is acked.
  4. **A bounded landing pool, and `busy`.** A server lands at most as many batches at once as its
     database pool holds less one connection (**amended by [ADR-3302](/developer/architecture/decisions/adr-3302/):**
     it was the `ingest.partitions` setting, 4 by default, held under that pool). A request that finds every slot taken is
     answered `busy` at once, queued nowhere, so a database stall backs up into the outposts' spools and
     not into the server or the bus. The callback of the subscription never lands: its callbacks run one
     at a time, so it takes a slot and hands the batch to a goroutine.
  5. **The landing is unchanged.** The request's reply is the old JetStream message's ack: an ack after the
     landing, a Term (a batch refused for good, its Term receipt recorded under its cause, ADR-1641) the
     same `ok`, a Nak the `retry` word. So the delivery ledger and the loss accounting
     ([ADR-1641](/developer/architecture/decisions/adr-1641/)) record the same outcomes on this path, and
     the receipt's key, the subject and the batch id, is the one the lanes wrote. The delivery bound moves
     from five deliveries to 100 failed landings, which the outpost counts in an `Og-Attempt` header and
     counts only on replies that said a landing failed while the database answered: a landing that fails because the
     database is away (a connection or acquire failure, a shutdown or recovery, a read-only
     failover, resources exhausted, bad credentials or a missing database, classified by `storage.DatabaseUnavailable`) or because the server is stopping is answered `busy`, never
     counted, so an outage of any length loses nothing the spool holds. Each landing runs under a two-minute
     deadline, so a database cut off at the network frees its slot instead of holding it for the operating
     system's TCP timeout; a landing that runs out its own deadline is answered `retry` and counted (a batch
     too big to land in time must not answer `busy` for ever and hold its outpost's spool head), while a
     failure to connect or acquire stays `busy`. One batch that can never land is still recorded `abandoned` and acked rather than held at the
     head of an outpost's spool for good.
  6. **A reply goes only to the outpost's own inbox.** The reply is sent by the server's full-permission
     client, so, as the worklist's, it is honored only when it lands inside `_INBOX.<outpost>.`; a
     request with another reply subject is dropped unread. The outpost's publish grant is unchanged.
  7. **The push path lands in the request.** `PublishTelemetry` lands a pushed or webhook batch through the
     same function and pool, under a fresh batch id kept across its up to three attempts, and the route
     answers `202` after the commit and `503` when no attempt committed. The push ledger keeps its turn
     (one push at a time), so its seq follows the commit order.
  8. **Command status is a request.** The outpost sends a command's status as a request and the server
     replies after recording it: `ok` for a recorded status, and for one whose command is already stamped
     (a copy of a recorded status, so recording is idempotent on the command id) or is not the outpost's;
     `refused` for one it cannot parse; `retry` when the store failed; and, for a report the store refuses as
     data (a reply it cannot hold), `ok` once the failure is recorded on the command in text that stores, or
     `refused` when even that cannot be, so a resend that would repeat for ever is never asked for. The outpost sends it again, backing
     off, for up to 30 seconds, and past that the command's redelivery, which the outpost's memory of its
     outcome turns into a report without touching the device, is the next try.
     [ADR-3266](/developer/architecture/decisions/adr-3266/)'s queue group stands.
- **Context:** Round 4 of #3218 made every server a peer on one bus. JetStream's ack proved the stream
  stored a batch, not that Postgres did, and a stream is state a server's death must hand over. With the
  reply after the commit the spool is the only buffer, a dying server loses nothing, and the stream, its
  durables, their partitions and their replication have no part in ingest. Alternatives rejected: keeping
  a replicated stream (a quorum to run, and an ack that still precedes the commit); pipelining batches
  with a window (a failure behind a later batch's landing breaks the order the property lane's transition
  guard needs, which the in-order test shows); and a deadline-bound wait on a full pool (it queues the
  backlog in the server, where `busy` leaves it in the spool). The lane code stays in the tree, unused by
  an outpost or the push path, until #3302 removes JetStream from the bus. The stream does not stay unused
  on an install upgraded from before this decision: it still holds `OG_TELEMETRY`, which would capture
  the telemetry subject and answer each request with its own ack ahead of the server's, and the batches
  it held would never land. So the boot, before it subscribes the request handler, moves the stream's
  subjects to a space no publisher uses (`og.v1.legacy-telemetry.>`, which JetStream allows on a work-queue
  stream that holds messages, each keeping the subject it was stored under), lands what it holds through
  the lanes' own landing code on its existing durables (idempotent on the batch id through the receipt),
  and deletes the stream once empty. One bus member does it, under a Postgres advisory lock the others
  wait on. JetStream stays enabled in this release only for that drain. The outpost, for its part, ignores
  any reply that is not one of the four words, so a stray reply is never counted as a failed landing.
