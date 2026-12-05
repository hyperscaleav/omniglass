---
title: "Non-durable hot-path state lives in JetStream, and durable state in Postgres through the Storage Gateway"
date: 2026-12-05
status: Accepted
summary: "State that must survive goes to Postgres through the Storage Gateway. Hot-path state that need not survive (caches, input fingerprints, coalesced work marks, ownership and epochs) goes to NATS JetStream, in a key-value bucket or a stream with per-subject limits; losing it may only cost repeated or delayed work, never an outcome, so anything guarding an external effect stays in Postgres. Each use is versioned by Postgres, coordinates by compare-and-swap, re-epochs on restore, is bounded and visible, and is server-only."
refs: [3216, 3200, 3156, 529]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [storage](/developer/architecture/storage/), [messaging](/developer/architecture/messaging/), [where state lives](/developer/architecture/state-placement/)
- **Decision:**
  1. **Durable state goes to Postgres, through the Storage Gateway.** Anything an outcome depends on
     after a restart (samples, alarms and their transitions, audit, configuration, queues whose loss
     would lose work) is a Postgres row written by the gateway, replicated with the database. No
     `UNLOGGED` table and no non-replicated store carries it, whatever the write cost saved
     (durability over cost, #3156).
  2. **Non-durable hot-path state goes to JetStream.** State that only makes the hot path cheaper or
     coordinates work, and can be rebuilt from Postgres, lives in NATS JetStream rather than in a
     Postgres table: a key-value bucket (history 1, a TTL where entries age out) for caches,
     input fingerprints and ownership or epoch records; a stream with `MaxMsgsPerSubject` for
     coalesced work marks (many changes to one subject collapse into one pending mark). In a NATS
     cluster it is replicated, so it is highly available without being Postgres-durable. Memory or
     file storage is chosen per use by how costly a cold start is.
  3. **Losing it only costs work.** Non-durable state may let a judge skip an unchanged input or say
     what is due; it never decides an outcome alone. Every use states how its loss is recovered from
     Postgres (a cache miss recomputes; a lost mark is caught by a reconcile pass over written data),
     and a test drops it to prove the outcome still lands.
  4. **What stays in Postgres anyway.** A mark that must be atomic with a Postgres write stays in
     Postgres with it (the calc pending set, [ADR-0148](/developer/architecture/decisions/adr-0148/)),
     because a publish after commit can be lost between the two. So does anything that guards an
     external effect: a dedup window, an already-sent marker or an idempotency key for a notification,
     a command or a webhook. Losing one would send twice, which is an outcome, not repeated work, so it
     stays with the outbox in Postgres.
  5. **Every use meets five requirements.**
     - *Postgres wins.* A cached value is keyed by a version Postgres owns (a rule's revision, an
       assignment's version, an ownership epoch), or the write that changes it publishes an
       invalidation after commit; when the two disagree, Postgres is right.
     - *Coordination is linearizable.* Ownership and epochs are taken by create or compare-and-swap on
       the key's revision through the bucket's leader; a direct-get read, which a follower may serve
       stale, is for caches only.
     - *A restore re-epochs.* The server records the database's restore generation in each bucket it
       uses; on boot, a different generation flushes or re-epochs the bucket, so state from a world the
       restored database never saw is not trusted.
     - *Bounded and visible.* Each bucket and stream sets a maximum size and, where entries age, a TTL;
       its size, hit rate and evictions are reported on platform health.
     - *Reachable only by the server.* The buckets and streams are server-side subjects; the bus grants
       keep outpost and push credentials away from them.
     And a use whose loss is caught by a reconcile pass names what that pass reads, an indexed read
     bounded by what changed since its watermark, never a scan.
  6. **Available as NATS is.** A NATS cluster replicates the buckets; a single-node install (a lab, an
     appliance) holds one replica, which is fine because the state is rebuildable.
- **Context:** the architect, 2026-12-05, while #3200 designed standard-rule judging: an input
  fingerprint cache, due marks coalesced per system, and judge ownership across server replicas all
  sit on the hot path, and a Postgres table for them would add a write per evaluation (the cost
  #3114 and #3123 hunt). "If there is cache information we need to store that doesn't necessarily need
  to be durable but is very efficient, it should probably go in JetStream. Anything that has to be
  durable goes to the database through the storage gateway." Config, locks and leader election on
  JetStream KV stay tracked in #529.
