---
title: "Costs measured on older evaluation code hide the forecast and never block make gen"
date: 2026-12-28
status: Accepted
summary: "The server binary carries the hash of the evaluation code it was built from, stamped at build time, and the capacity gate compares it with the hash the bench runs measured. When they differ, or the binary has no stamp, the capacity page and the forecast alarm job hide the evaluation forecast as not current until the bench is run again. `make gen` never blocks on it, and the unit-cost table changes only when the bench runs again"
refs: [3620, 3612, 3613, 3621]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [capacity](/concepts/platform/capacity/), [Capacity](/user-guide/platform/capacity/), [scaling](/developer/architecture/scaling/)
- **Context:** The phase model prices the evaluator the bench ran. A change to the evaluation code can
  make each pass faster or slower, and a forecast priced from the old costs would then be wrong without
  anyone seeing it. Every bench run records a hash of the evaluator's source (`evaluator_hash`), so a
  build can tell whether its costs still describe its own code. Issue #3620 first proposed that
  `make gen` refuse such costs.
- **Decision:**
  - **Record it, do not refuse.** The phase model keeps the evaluator hash its runs measured, in its
    source builds. Runs of two evaluators in one campaign still fail `make gen`.
  - **The build works out whether it is current.** Every build stamps the server binary with the hash
    of the evaluation code it was built from (`cmd/evaluatorhash` prints it, and the build sets
    `internal/capacity.evaluatorHash` with `-ldflags -X`, as it sets the version). The gate compares
    the stamp with the hash the model measured. Equal is current. Different is not current, and so is
    no stamp at all (a plain `go build`, `go test` or `go run`): unknown is not current.
  - **Hide the forecast instead.** The capacity gate checks it before the held-out result: a model
    not measured on the binary's code reads *not current: measured on older evaluation code*, whatever
    its result. The evaluation row shows that reason instead of its forecast. The forecast alarm job
    closes an open evaluation forecast alarm with the same reason.
- **Amended 2026-12-29:** the first version had `capacitygen` hash the evaluator in the tree and write
  `current_evaluator_hash` and `measured_on_current_evaluator` into the table, with a warning. Every
  change to an evaluator file then changed the generated table, so such PRs drifted on `make gen` and
  conflicted with each other. The two fields and the warning are gone: the build stamps the hash
  instead, and the table changes only when the bench runs again.
- **Rejected:**
  - Writing whether the costs are current into the generated table (the first version, above):
    every evaluator change then changed a generated file.
  - Failing `make gen`: any change to the evaluator would then need a bench campaign of several days
    before it could merge, which blocks fixes for a figure that can simply be hidden.
  - Showing the stale forecast with a warning: the figure still gets read and copied into a plan
    ([ADR-3613](/developer/architecture/decisions/adr-3613/) rejected the same for an unproven one).
