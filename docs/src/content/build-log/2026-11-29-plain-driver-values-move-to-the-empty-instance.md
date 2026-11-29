---
title: "Plain driver values move to the empty instance, their open alarms re-raised (#2885)"
date: 2026-11-29
refs: [2885, 2877]
---

The second slice of the table-instances epic, ADR-2877 point 2. An un-instanced driver emit is the
component's own value, so the outpost lane now lands it at the empty instance with the endpoint that
collected it in `source`; a probe key (`icmp-reachable`, `tcp-connect-time`) keeps its endpoint as its
instance, and a driver naming its own instance keeps it. Two endpoints observing one value are two
series of one instance, and a batch's metric series key now carries the source, so they still land in
one statement.

**The backfill.** Migration `20261129014821` rewrote every observed non-probe series a component held
at an instance naming an endpoint to the empty instance with that endpoint in `source` (a pushed row
naming its sender in `source` keeps the sender), in place:
property rows as they were, `metric_series` rows re-keyed, and series the rewrite landed on one key
folded onto one with their samples, declared rows, trend hours and blocks. Derived state was rebuilt
rather than carried (the architect's ruling: no production installs exist): a rule alarm open on a moved
series closed with the reason "re-keyed by ADR-2877", audited as the platform, its firings and streaks
went, and the rule raises afresh on the new key at the series' next sample. Closed alarms kept their
keys. A criterion naming an endpoint as the instance now names it as the source, and the boot
recomputes the health of the components a closed alarm held. A re-run changes nothing.

**Rules judge each observer.** Criteria gain `source`, the observer. A sample is stale only against its
own observer's newer one, and a rule reduces across an instance's live observers worst-case, so one
endpoint's healthy reading never clears, or breaks the streak of, what another reports; the sweep, the
reconcile pass and a rule's prime read each observer's newest the same way.

**Reads.** An instance naming a transport is live only on a probe key, so no owner-level read counts a
plain value at an endpoint-named instance; `LatestProperty` and `PropertyTransitions` read their
instance's live observers only. A reconciliation names its `is`'s observer (`is_source`) beside its
instance, the metrics read names its shown sample's (`source`), and the console's endpoint page finds an
endpoint's readings by source.

**Breaking.** A read that named an endpoint as an instance of a non-probe key finds that history at the
empty instance, the endpoint in `source`; a push naming a transport as a sample's instance is a 422 that
points the endpoint at `source`; and a rule alarm open at the migration closed and was raised again
under the empty instance's key.
