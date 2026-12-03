---
title: "An alarm on a missing instance is held, and clears with a reason when the instance ends (#2888)"
date: 2026-11-29
refs: [2888, 2877]
---

The seventh slice of the table-instances epic, ADR-2877 point 5. **An open alarm on a table row that
goes missing stays open.** A missing row has no live sample, so nothing judged it clear, but nothing
said so either: the alarm read now carries `instance_missing_since`, derived from the instance's
rows so it lifts the moment the row returns, and the timeline gains a `hold` line from the platform
when a complete read makes the row missing and a `resume` line when it comes back.

**An ended instance clears its alarm with the reason.** The sweep that ends rows each minute (its
table's expiry, its table no longer read) now also ends the rules' firings on every instance whose
rows have all ended and clears their alarms, the clear's audit row carrying the reason (`expired`,
`table_gone`) and the timeline a sentence ("instance 7 expired"). An operator's `:end` releases its
instance at once, the clear audited as the operator (`operator`).

**A deleted endpoint's alarm no longer stays open.** No path ended a firing whose observer went away,
so deleting an endpoint left its reachability alarm, and any alarm on a value it alone observed, open
for ever. The delete now releases those series in its own transaction, with the reason
`endpoint_gone`; a series another endpoint still observes is re-judged by it, and an instance still
missing on another endpoint keeps its hold.

**Still ahead.** Commands naming their instance (#2890), the PDU's outlets as instances (#2891), and
the console's instance table (#2889).
