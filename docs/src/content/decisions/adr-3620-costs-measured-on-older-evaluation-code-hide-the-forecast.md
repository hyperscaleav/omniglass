---
title: "Costs measured on older evaluation code hide the forecast and never block make gen"
date: 2026-12-28
status: Accepted
summary: "The unit-cost table records whether its phase model was measured on the evaluation code in the tree (`measured_on_current_evaluator`). When it was not, `make gen` warns and still writes the table, and the capacity page and the forecast alarm job hide the evaluation forecast as not current until the bench is run again"
refs: [3620, 3612, 3613, 3621]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [capacity](/concepts/platform/capacity/), [Capacity](/user-guide/platform/capacity/), [scaling](/developer/architecture/scaling/)
- **Context:** The phase model prices the evaluator the bench ran. A change to the evaluation code can
  make each pass faster or slower, and a forecast priced from the old costs would then be wrong without
  anyone seeing it. Every bench run records a hash of the evaluator's source (`evaluator_hash`), so a
  build can tell whether its costs still describe its own code. Issue #3620 first proposed that
  `make gen` refuse such costs.
- **Decision:**
  - **Record it, do not refuse.** `capacitygen` hashes the evaluator in the tree and writes
    `current_evaluator_hash` and `measured_on_current_evaluator` into the phase model. When the hashes
    differ it prints one warning naming both and how to measure again (`make eval-bench`, then
    `make eval-bench-merge`, then `make gen`), and writes the table anyway.
  - **Hide the forecast instead.** The capacity gate checks it before the held-out result: a model
    measured on older code reads *not current: measured on older evaluation code*, whatever its
    result. The evaluation row shows that reason instead of its forecast. The forecast alarm job
    closes an open evaluation forecast alarm with the same reason.
- **Rejected:**
  - Failing `make gen`: any change to the evaluator would then need a bench campaign of several days
    before it could merge, which blocks fixes for a figure that can simply be hidden.
  - Showing the stale forecast with a warning: the figure still gets read and copied into a plan
    ([ADR-3613](/developer/architecture/decisions/adr-3613/) rejected the same for an unproven one).
