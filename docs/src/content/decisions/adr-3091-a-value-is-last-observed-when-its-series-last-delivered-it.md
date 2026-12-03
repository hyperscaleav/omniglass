---
title: "A value is last observed when its series last delivered it"
date: 2026-12-03
status: Accepted
summary: "Every value read serves observed_at. A metric's is its shown sample's time. A property's, stored transition-only, is a per-series stamp (property_observed) the ingest writes for every series a batch delivers, changed or not, in one coalesced upsert under the transition guard's locks. A partial poll stamps what it delivered, and a fanned value its conduit stops reporting keeps its last time. A calculated value has none."
refs: [3091, 3061, 455, 2877, 1282, 38]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [metrics and properties](/architecture/properties/#when-a-value-was-last-observed)
- **Decision:** (#3091) A property is written only when it changes, so its row's time is when it
  last changed. To say when it was last seen, the architect ruled (2026-12-03) a stamp per series,
  over a per-poll last-read stamp, proxies, or narrowing the column to "last changed". A per-poll
  stamp was built first and replaced: it needed the outpost to mark a run complete, and it timed a
  fanned value its conduit had stopped reporting, and a table row its read no longer saw, as fresh.
  1. **The stamp is per series.** `property_observed` holds one row per series, the transition
     guard's (owner, type, instance, provenance, observer) (#455, ADR-2877). Its observer is the
     row's source, or for a fanned row its conduit's uuid and endpoint, so a renamed conduit keeps one
     stamp. Deleting the owner or the property type deletes the stamps.
  2. **The ingest writes it, changed or not.** Every series a batch delivers is stamped in the
     batch's transaction, in one multi-row upsert, under the series locks the guard already holds. A
     series stamped within a few seconds is skipped, as the endpoint's `last_seen` is (#943), so a
     series costs at most one row write per window. A value is stamped only when delivered: a partial
     poll stamps what it read, a missing table row and a fanned owner its conduit dropped are not
     stamped, and listener and push values get real times. No wire field is needed.
  3. **A read takes the series' stamp.** The properties read times its observed value (is) by that
     value's series; the reachability read times each probe reading by its own, but withholds it from
     a responsive reading while a refusal holds that rung, since the probe no longer climbs to it. A
     value's `observed_at` is the later of its stamp and its row's time, since a change lands at once
     while the stamp may stand coalesced behind.
  4. **The outpost delivers the reachability verdict on every judged run.** ADR-0038 had it remember
     the last verdict and emit only a flip, which would leave the verdict's series unstamped while it
     stood still. The stored series stays transition-only: the ingest guard keeps a repeat out, so a
     repeat lands no row and judges no rule, and only its stamp moves.
  5. **A calculated value has none**, since a calc rule's output is no observation, and a metric
     needs no stamp: it keeps every reading.
