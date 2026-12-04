---
title: "The last-observed stamp table is unlogged"
date: 2026-12-04
status: Accepted
summary: "property_observed is an unlogged table, so the stamp's rewrites write no WAL. A crash empties it, and a read of a series then carries no observed_at until the next poll that delivers it stamps it again; a streaming replica sees it empty. At 3,000 systems it cut WAL from 84.8 to 61.6 GiB a day. The longer coalescing window stays unbuilt: the lane measurement was bound by host contention on both builds"
refs: [3127, 3091, 3061]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [metrics and properties](/architecture/properties/#when-a-value-was-last-observed)
- **Decision:** (#3127, amending point 5 of [ADR-3091](/architecture/decisions/adr-3091/).) The
  3,000-system gate for #3061 found the stamp table healthy but the database's largest writer, taking
  WAL from 61 to 108 GiB a day, so the first of its fallbacks is taken.
  1. **The table is unlogged.** A forward migration sets `property_observed` unlogged; its indexes
     follow. Its rewrites write no WAL, so they add nothing to backup, replication or disk volume.
  2. **A crash empties it, harmlessly.** Postgres truncates an unlogged table on crash recovery. A read
     of a series with no stamp carries no `observed_at`, as for a series never stamped, keeping the
     value and its `ts`; the next poll that delivers the series stamps it again, with no new sample row
     (held by a storage test that truncates the table). A clean restart keeps it.
  3. **A streaming replica sees it empty.** No reader needs it there: only the Storage Gateway reads
     it, on the primary.
  4. **Measured on a 3,000-system lab** (corporate scenario, 30 sites, 9,262 components, production
     cadence, 15 min windows after a 3 min warm-up), the same lab before and after the table was set
     unlogged:

     | Measure | Logged | Unlogged |
     |---|---|---|
     | WAL a day | 84.8 GiB | 61.6 GiB |
     | WAL a sample | 508 B | 374 B |
     | Busiest ingest lane | 99.8% busy | 99.8% busy |

     The host showed about 45% CPU steal from neighbouring VMs in both windows, so the busiest lane was
     saturated on both builds and its lag grew through both: the lane figure says nothing about the
     stamp here. The earlier uncontended gate run put main at 84.5% and the stamp at 90.8%.
  5. **The longer coalescing window is not built.** Raising the per-series window past the poll
     interval would cut the stamp's writes two to five times at the cost of a coarser `observed_at`.
     Whether the lane needs it is open until a run on an uncontended host measures it.
