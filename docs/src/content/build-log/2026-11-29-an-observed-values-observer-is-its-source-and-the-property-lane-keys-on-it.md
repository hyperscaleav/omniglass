---
title: "An observed value's observer is its source, and the property lane keys on it (#2884)"
date: 2026-11-29
refs: [2884, 2877]
---

The first slice of the table-instances epic, ADR-2877 points 1 and 6. The property lane's transition
guard now compares a row against the latest of its own series, keyed on `(owner, type, instance,
provenance, source)` as the metric lane's series rows already were, so two endpoints reporting one value
on one component are two series: neither one's unchanged reading is written as a flip of the other's,
and neither hides the other. A new index, `property_source_series_idx` (component, type, source,
instance, ts), partial on observed rows, answers the guard's probe and the owner-level read's walk.

The owner-level read (reconciliation's `is`, settlement, the effective metrics) reduces across every
live perspective, an instance and the source that observed it, worst case for `is`, any-agrees for
settlement, newest for display. Liveness reads the observer from `source`: a series ends when the
endpoint its source names is deleted or its driver stops emitting the key, and a value a conduit fans
out (source `<conduit>/<endpoint>`) is live while that endpoint exists, its driver emits the key, and
the conduit's binding for the owner exists, so unbinding an identity retires what it last fanned out,
which before stayed live forever at the empty instance. A fanned row's observer is compared by its
conduit's id and endpoint, never the conduit name its source text was written under, so a renamed
conduit stays one observer. The node lane stamps a task's endpoint name as
`source` (its transport before, the same string for any endpoint the API made).

**Breaking: the push lane checks `source`, not `instance`.** A push batch whose `source` names a
transport the owner has no endpoint of is refused with a 422 listing the owner's endpoints; a sender's
own name, or none, lands as before. An observation's `instance` names which value of the key it is, so
one no endpoint carries (`rx-2`) now lands; one naming a transport is still read as that endpoint's
until #2885, so it must still name an endpoint of the owner.

Plain driver values still land under their endpoint's name as instance; moving them to the empty
instance, with the backfill, is #2885.
