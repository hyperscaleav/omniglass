---
title: "A value is last observed at its poll's last complete read"
date: 2026-12-03
status: Accepted
summary: "Every value read serves observed_at. A metric's is its shown sample's time. A property's, stored transition-only, is the last complete read of the poll that emits it, from a per-task stamp (poll_read) the ingest batch writes, coalesced, when the outpost marks a run complete (read_complete on the task group); a faulted or partial run stamps nothing. A calculated or system value has none."
refs: [3091, 3061, 933, 943, 2886]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [metrics and properties](/architecture/properties/#when-a-value-was-last-observed)
- **Decision:** (#3091) A property is written only when it changes, so its row's time is when it
  last changed. To say when it was last seen, the architect ruled a per-poll last-read stamp
  (2026-12-03), over a per-series stamp, proxies, or narrowing the column to "last changed".
  1. **The stamp is per task.** `poll_read` holds one row per task, keyed by the task's id: a task is
     one poll (or the reachability probe) of one endpoint, which belongs to one component, so the key
     is the ruling's (component, endpoint, poll). Keying on the task keeps the write the coalesced
     live stamp every other last-seen table is (`liveStamp`, #943), one statement per batch. A driver
     update that re-derives a poll retires its task and its stamp with it; the new task stamps on its
     first complete run.
  2. **The outpost says what a complete read is.** The server cannot tell a partial run from a whole
     one: a run's faults ride a separate group, only when they change. So the task group gains
     `read_complete`, set on a poll's or probe's run that met no fault. A faulted run lands what it
     did read unmarked; a listener's or session's samples are never marked; an outpost older than the
     field marks nothing, so its properties carry no `observed_at` until it is upgraded.
  3. **A property reads its emitting poll's stamp.** Its observed value's origin names the endpoint
     and the polls that emit the key (#2864); `observed_at` is the latest of their stamps, on the
     conduit's endpoint for a fanned value. A value at a table row takes the last read that saw the
     row (`table_instance.last_observed_at`), so a missing row never reads fresh. A probe's readings
     take the endpoint's probe stamp, but a responsive reading a refusal freezes takes none.
  4. **A calculated or system value has none**, since no evaluation time is stored, and the docs say
     so. A metric needs no stamp: it keeps every reading.
