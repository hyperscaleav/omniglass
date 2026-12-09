---
title: "Capacity is measured on five queues and forecast from generated unit costs"
date: 2026-12-07
status: Accepted
summary: "The platform reports arrival, service time, workers and utilization for five queues, forecasts them from a generated unit-cost table, calibrates on read, warns on writes by default and refuses only under a plan limit, and gates every capacity read on platform:read"
refs: [3281, 3340, 3353, 3354, 3371, 3282]
---

- **Date:** 2026-12-07 | **Status:** Accepted | **Pages:** [Capacity](/concepts/platform/capacity/), [Capacity page](/user-guide/platform/capacity/), [the plan limit](/admin-guide/values/settings/#the-plan-limit), [scaling](/developer/architecture/scaling/#capacity)
- **Decision:** capacity is a queue model, built in this epic (architect, 2026-12-05 and 2026-12-07).
  1. **The queue reporter is built here.** Utilization is arrival times service time over workers; #3292 later adds N+1 headroom on it.
  2. **Five queues first:** ingest, evaluation (per rule kind), the calc tick, the outbox and the database pool. The worklist pool and the outpost poll pools are listed as not measured.
  3. **Live per-rule cost for the 200 costliest rules** of a window, as platform metrics with the rule as instance; the tail rolls up by rule kind.
  4. **The unit-cost table is generated** from the bench, the driver costs and the lab baselines. A figure the sources lack reads not yet calibrated and is never a zero; the epic does not wait for the bench rows.
  5. **Calibration is computed on read** as live over calibrated service time, never stored, and withheld below a 10 percent utilization floor, where the ceiling falls back to the labelled reference.
  6. **The evaluations rate is the measured one** (revised 2026-12-09). The forecast counts the evaluations the pipeline runs after it skips unchanged inputs: the install's own rate per system, scaled to the tasks' cadence, else the bench's rate per system. A queue's service time is the cost's wall time, the unit the live utilization is in; the server's cores are sized from the CPU. Counting every sample as an evaluation, as first decided, put the forecast about 20 times over the bench and stays only as the labelled upper bound when no rate is known. A test pins the model to the bench within 2 times.
  7. **The forecast alarm is two seeded platform rules**, no new table: forecast at 80 percent, or a 14-day linear trend that saturates within 7 days (armed after 3 days). Both thresholds are platform variables.
  8. **Admission warns by default.** A write that takes a queue to 80 percent lands with `capacity_warnings`; it is refused with a 409 only under the instance setting `capacity.plan_limit`, empty by default.
  9. **Every capacity read is `platform:read`**, granted to the admin and owner roles, as the platform health page is.
  Placement is named evaluation key, partition and holder.
- **Context:** an operator sizing an install, or adding a system to one, had no figure for how much headroom was left. Calibrating on read keeps one fact in one place, a table that is generated cannot drift from the bench, and warning rather than refusing keeps an install without a sold plan from being blocked by a model. Per-queue thresholds ([#3371](https://github.com/hyperscaleav/omniglass/issues/3371)), action-rule costs ([#3354](https://github.com/hyperscaleav/omniglass/issues/3354)), per-replica figures ([#3282](https://github.com/hyperscaleav/omniglass/issues/3282)) and CPU per evaluation ([#3353](https://github.com/hyperscaleav/omniglass/issues/3353)) are listed under the scaling page's limits.
