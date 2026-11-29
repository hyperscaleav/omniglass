---
title: "A table row goes missing on a complete read without it, and ends after its table's expiry (#2887)"
date: 2026-11-29
refs: [2887, 2877]
---

The sixth slice of the table-instances epic, ADR-2877 points 4 and 7. A table row is now **live**,
**missing** or **ended**. The first complete read that lacks a row makes it missing since that read's
arrival, its last observed time the read before; a read that failed, faulted or was capped changes no
row and marks the table stale until the next complete one. #2608 has built no staleness to reuse, so
the table carries its own `stale_since`.

**Ending.** A table poll declares its `expiry` (7 days when absent, a minute to a year), and a sweep
every minute ends each missing row whose expiry has passed since it was last observed, stamping the
expiry's own instant, and every row of a table its driver no longer reads. A sweep rather than an
evaluation on read, because an end is a transition the alarm clearing (#2888) and retention act on. An
operator ends an instance early with `POST /components/{name}/instances/{instance}:end`, gated by
`component:update`, scoped as a property write is and audited on the component (`end_instance`). A
row seen again, missing or ended, is live on the series it had.

**The cap.** A component holds at most 4,096 instances of a key from its tables, live and missing
together. A complete read's new rows past it are left out before they land, counted
`refused-instance`, and the read carries a `collection-failed` naming `max_instances` and the rows,
told when the refused rows change.

**Reads and retention.** The metric read gives each instance its `presence`, `last_observed_at` and
`missing_since`, with `missing_count` beside `instance_count`, the shown value still the live ones'.
The retention pass gains a `table_instance` lane: an ended row goes with its series once the metric
window has pruned their raw samples, its trend hours and blocks with them, since waiting on those
tiers (two years, and for ever) would keep a churning table's rows without bound. Building the cap's
test found the metric read of a 4,096-instance key took 58 s (the per-instance list was aggregated once per instance); it now takes 0.1 s.

**Still ahead.** Holding an alarm on a missing instance and clearing it with the end's reason (#2888),
and the console's instance table (#2889).
