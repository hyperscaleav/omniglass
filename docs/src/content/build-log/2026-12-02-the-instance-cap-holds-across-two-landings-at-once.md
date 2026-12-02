---
title: "The instance cap holds across two landings at once (#2902)"
date: 2026-12-02
refs: [2902, 2877]
---

The 4,096-instances-per-key cap counted what a component held and admitted a read's new rows in the
landing's own transaction, with nothing between two landings on one component: two outposts reading
its two endpoints' tables each saw room, and together they passed the cap. A landing now takes the
component's instance-cap lock, an advisory lock keyed on its id, right after its receipt and before
every other lock it takes, so the second waits for the first to commit and then counts the rows the
first admitted. Its refused rows are recorded on its table read and told by its fault, the same as a
refusal within one batch. Only a landing takes the lock, so it adds no edge to the lock order the
rule rows, calc marks, series and health locks follow.
