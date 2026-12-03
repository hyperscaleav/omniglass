---
title: "Every value in the console says which driver, poll and conduit it came from (#2864)"
date: 2026-12-03
refs: [2864, 1396, 1282, 2877]
---

A property row, a vital, a metric card, an instance table row and an event row now carry a
`value_origin` block from the API and one `ValueOrigin` mark in the console. The surfaces that hold a
value among others are quiet: a small source mark over the house Tooltip, whose accessible name is the
one-sentence "what collection did"; the instance table's Read by column, the reconciliation and the
detail lines state it in full. A value only observed has no standing value, so its origin sits on the
reconciliation, not on a blank row. Telemetry a demo scene seeded reads as seeded by the training scene,
never by the seeding tool's own name. The server
works it out in `internal/valueorigin` from the sample's source and the driver catalog: a declared
value says declared, a calc rule's output names its rule, a polled value names the driver and the
poll that emits the key and the endpoint that read it, and a value a conduit fanned out names the
conduit it came through. A conduit the caller cannot read is named and nothing more.

A sample stamps its observer (ADR-2877), not the function that produced it, so the poll or listener
is the driver's function that emits the key; a driver with several for one key has each named. A
table's row names the exact poll that read its table. Stamping the function on the sample is the
exact form and is left for when the ambiguity bites. #1396's owner-side conduit list is its own page-level half.

Known limits, left for a follow-up: a fanned sample names its conduit by the name it renders, so two
conduits that share a name at different places resolve to the one this owner is bound to (a binding
since removed can show the other's driver and poll); carrying `source_conduit_id` through the reads
makes it exact. A system's events list loads each member's endpoints once per member.
