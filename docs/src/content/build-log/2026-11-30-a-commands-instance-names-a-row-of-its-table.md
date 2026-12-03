---
title: "A command's instance names a row of its target's table, not a fixed range (#2891)"
date: 2026-11-30
refs: [2891, 2877, 2910]
---

The architect's ruling of 2026-11-30 on the table-instances PR. `set-outlet`'s params schema bounded
its outlet to 1 to 4, so a larger PDU refused outlet 5. The bound is gone, and the issue now checks
the instance against the table instead: when a table read of the component emits the command's
target, the instance must name a row it holds, live or missing; an unknown or ended row is a 422
(`ErrCommandInstanceUnknown`) naming the target and the rows, the first 20 then how many more.
Before any complete read the rows are unknown and nothing is refused; static and pushed instances
are unchanged. The console's issue form offers the instance as the table's rows, a missing one
marked, the field named by the row noun.
