---
title: "A retype judges the event rules it moves a component across (#941, #1920)"
date: 2026-12-02
refs: [941, 1920, 2475]
---

A component that changed type kept the event rule verdicts of its old type until a new sample arrived,
and an input that reports only on change (an endpoint's `reachable`) might never send one: a display
retyped into a rule's selection while down raised nothing, and one retyped out of it kept its alarm.
The two writes that move a component between types now call the reselect step from #2475 in their own
transaction. `UpdateComponent` reads the component's selection before and after a product edit (#941).
`UpdateProduct` reads the product's type lineage before and after a type edit and re-judges every
component of the product against rules read and locked once (`applyProductReselect`, #1920).

The step now runs in two phases (`lockReselect`, then `applyReselect`) so both writes keep the lock order
a sample write takes: they lock the candidate event rules, then mark the calc rules, then judge, which
takes the series and health locks. The step locks nothing when the lineage did not move (a swap between
two products of one type). A calc tick can still hold a mark while it waits on a rule the retype holds,
the crossing the calc lock order already names, so both writes retry whole on a deadlock abort
(`retryDeadlock`, as a sample write does). Tests (testcontainers): `TestUpdateComponentRetypeJudgesRules`,
`TestUpdateProductRetypeJudgesRules`, `TestUpdateComponentRetypeWaitsForAnIngest` (a rule held as an
ingest holds it), and `TestUpdateComponentRetypeMarksBeforeItJudges` (a calc mark held, with the
component's health lock still free); `TestRetryDeadlock` (unit).
