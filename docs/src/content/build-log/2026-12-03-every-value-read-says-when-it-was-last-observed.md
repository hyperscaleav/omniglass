---
title: "Every value read says when its value was last observed (#3091)"
date: 2026-12-03
refs: [3091, 3061]
---

The metric, property and reachability reads now serve `observed_at`. A metric's is its shown sample's
time. A property is stored only when it changes, so its own time is when it last changed; its
`observed_at` is the last complete read of the poll that emits it, which advances on every whole run
while the value stands still. A probe's readings on the reachability read take the probe's last run.

Behind it is a new stamp, `poll_read`, one row per task, written by the ingest batch when the outpost
marks a run complete (`read_complete` on the task group, set only on a run that met no fault). It is
coalesced like the endpoint's `last_seen`: one statement per batch and at most one row write per poll
run. A run that faulted stamps nothing, so its values read stale. Measured on the default lab (the corporate world at 20 systems), every
table's inserts, updates and deletes over one minute: 7,008 rows, of which `poll_read` wrote 1,100 (373
polls each stamping about three runs a minute), so 5,908 before the stamp and 7,008 after, an 18.6%
rise. `endpoint_live`, the same coalesced shape per endpoint, wrote 768 in that minute. A calculated value carries no
`observed_at`, since no evaluation time is stored. Why the stamp is per task and why the outpost marks
the run is
[ADR-3091](/architecture/decisions/#adr-3091-a-value-is-last-observed-at-its-polls-last-complete-read).
