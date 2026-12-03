---
title: "Every value read says when its value was last observed (#3091)"
date: 2026-12-03
refs: [3091, 3061]
---

The metric, property and reachability reads now serve `observed_at`. A metric's is its shown sample's
time. A property is stored only when it changes, so its own time is when it last changed; its
`observed_at` is when its series last delivered the value, which advances on every poll, probe run,
listener report or push while the value stands still. A probe's readings on the reachability read
take their own series' times.

Behind it is a new stamp, `property_observed`, one row per series (the transition guard's owner, type,
instance, provenance and observer). The ingest writes it for every series a batch delivers, changed or
not, in one upsert in the batch's transaction under the guard's series locks, skipping a series stamped
within a few seconds. A partial poll stamps what it delivered, and a fanned value its conduit stops
reporting keeps its last time. To keep a standing verdict's time current, the outpost now delivers the
reachability verdict on every judged run; the guard still stores only a flip.

Measured on the default lab (the corporate world at 20 systems), every table's inserts, updates and
deletes over one minute: 10,576 rows, of which `property_observed` wrote 4,882, so 5,694 before the
stamp and 10,576 after, an 86% rise (a second minute: 10,670 and 4,938). The polls read faster than
the stamp's few-second window, so it coalesces almost nothing and each series costs a row write per
run. The per-poll stamp this replaced wrote 1,100 rows a minute on the same lab (18.6%). A calculated
value carries no `observed_at`. Why the stamp is per series is
[ADR-3091](/architecture/decisions/#adr-3091-a-value-is-last-observed-when-its-series-last-delivered-it).
