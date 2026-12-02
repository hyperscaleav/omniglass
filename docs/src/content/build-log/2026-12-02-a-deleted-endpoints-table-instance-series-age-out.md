---
title: "A deleted endpoint's table-instance series age out like ended ones (#2903)"
date: 2026-12-02
refs: [2903, 2887, 2877]
---

Deleting an endpoint cascades away its table reads and table instances, and retention drops a table
instance's series by walking its ended instance rows (#2887). With the rows gone, the observed series
and properties of every instance the endpoint read were left for ever.

The delete now records each instance the endpoint read (component, instance, source) with the
instant it ended, its own end when it had ended and the delete's otherwise, in
`deleted_endpoint_instance`, in the same transaction. Retention's ended-instance pass reads it
beside the table instances: once an instance's end is before the cutoff and the lanes have taken its
raw samples, its series, its observed properties and its record go. An instance of the component read
by another endpoint has another source and is untouched. An endpoint recreated under the same name
that reads the instance live has taken the series up again, so the record waits for it; an instance it
never reads stays a record and ages out.

A series of an endpoint deleted before this change has no record and is not found; none is a
production install. The plain (non-table) values of a deleted endpoint are not covered.
