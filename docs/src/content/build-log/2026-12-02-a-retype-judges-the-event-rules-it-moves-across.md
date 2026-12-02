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
component of the product against rules read and locked once (`reselectProductRules`, #1920).

Both run the step before the calc marks, keeping the lock order a sample write takes (the event rule rows,
then the marks). The step returns before taking any rule lock when the lineage did not move (a swap
between two products of one type). Tests (testcontainers): `TestUpdateComponentRetypeJudgesRules`,
`TestUpdateProductRetypeJudgesRules`, and `TestUpdateComponentRetypeWaitsForAnIngest`, which holds a rule
as an ingest does and shows the retype waits for it without deadlocking on the component row.
