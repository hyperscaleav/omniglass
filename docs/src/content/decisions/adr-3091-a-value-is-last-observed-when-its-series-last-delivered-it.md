---
title: "A value is last observed when its series last delivered it"
date: 2026-12-03
status: Accepted
summary: "A property's observed_at is its interval end. Change-only storage records what it has held since it changed; a per-series stamp (property_observed), written for every series a batch delivers in one coalesced, in-place upsert, records when it was last confirmed. The outpost sends the reachability verdict on every probe run. A metric's observed_at is its sample's time; a calculated value has none. The table is gated on the 3,000-system soak, with an unlogged table, then NATS KV, as fallbacks."
refs: [3091, 3061, 455, 2877, 1282, 38]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [metrics and properties](/concepts/telemetry/properties/#when-a-value-was-last-observed)
- **Decision:** (#3091) `observed_at` is a property's **interval end**, part of the time-series
  model, not an extra. A property is stored change-only, so its row says "held since `ts`" (when it
  changed); the stamp says "confirmed at `observed_at`". Without the interval end a steady value and
  one nobody has read since it changed look identical. The architect ruled (2026-12-03) a stamp per
  series, over a per-poll last-read stamp, proxies, or narrowing the column to "last changed". A
  per-poll stamp was built first and replaced: it needed the outpost to mark a run complete, and it
  timed a fanned value its conduit had stopped reporting, and a table row its read no longer saw, as
  fresh.
  1. **The stamp is per series.** `property_observed` holds one row per series, the transition
     guard's (owner, type, instance, provenance, observer) (#455, ADR-2877). Its observer is the
     row's source, or for a fanned row its conduit's uuid and endpoint, so a renamed conduit keeps one
     stamp. Deleting the owner or the property type deletes the stamps, and retention prunes an ended
     table instance's stamps with its rows.
  2. **The ingest writes it, changed or not.** Every series a batch delivers is stamped in the
     batch's transaction, in one multi-row upsert, under the property locks the guard already holds. A
     series stamped within a few seconds is skipped, as the endpoint's `last_seen` is (#943). A value
     is stamped only when delivered: a partial poll stamps what it read, a missing table row and a
     fanned owner its conduit dropped are not stamped, and listener and push values get real times.
     No wire field is needed.
  3. **The table is tuned for in-place rewrites.** `observed_at` is in no index, and the table is
     filled to 70%, so a rewrite stays on its page (a heap-only update, held by a storage test); it
     has its own autovacuum settings, triggered by a dead-row count rather than a share of the table.
  4. **The store sits behind the Storage Gateway.** The write is one function on the ingest path
     (`stampObserved`) and every read one lookup (`observedLookupSQL`), both inside the gateway's
     property reads. The only other touches are the gateway's own deletes: the table-instance
     retention prunes and the owner and property type cascades. No reader above the gateway names
     the table, so moving the stamp touches only the gateway.
  5. **It is gated on scale.** The default lab measured the stamp at about 4,900 row writes a minute
     (an 86% rise in the lab's writes). Before the #3061 rollup merges, its write rate and vacuum load
     are measured on the 3,000-system scale soak. If the table does not hold there, the fallbacks are,
     in order, an unlogged table, then NATS KV.
  6. **A read takes the series' stamp.** The properties read times its observed value (is) by that
     value's series; the reachability read times each probe reading by its own, but withholds it from
     a responsive reading while a refusal holds that rung, since the probe no longer climbs to it. A
     value's `observed_at` is the later of its stamp and its row's time, since a change lands at once
     while the stamp may stand coalesced behind.
  7. **The outpost sends the reachability verdict on every probe run** (amending ADR-0038, which had
     it remember the last verdict and send only a flip). The outpost reports what it observed, not
     only what changed; the stored verdict history stays change-only, since the ingest guard keeps a
     repeat out, so a repeat lands no row and judges no rule, and only its stamp moves.
  8. **A calculated value has none**, since a calc rule's output is no observation, and a metric
     needs no stamp: it keeps every reading.
