---
title: "The evaluation forecast is hidden until it passes its accuracy check"
date: 2026-12-13
status: Accepted
summary: "The capacity page shows only measured figures for the rule evaluation queue, the database pool and the server CPU, which lean on the same unproven costs: their forecasts, where it fills and falls late, the systems one server holds, the server and database cores that lean on them, the calibrated reference ceiling, their forecast alarms and its admission warning are left out, each with the reason, until a model passes the gate in #3612"
refs: [3613, 3612, 3281]
---

- **Date:** 2026-12-13 | **Status:** Accepted | **Pages:** [capacity](/concepts/platform/capacity/)
- **Context:** A review found that a forecast of the rule evaluation worker, built from unit costs, can
  be wrong by 3 to 5 times on a small fleet, and no forecast of it has been checked against a measured
  run. The page showed that forecast as if it were a fact, and sized servers, raised alarms and warned
  writes from it.
- **Decision:**
  - **Leave the figures out, and say why.** The evaluation queue's row on `GET /platform/capacity` and
    `POST /platform/capacity:size` carries `forecast_withheld` in place of its forecast, headroom,
    `full_at_systems` and `late_at_systems`. The systems one server holds, the server's cores in the
    plan and the sizing table (`cores_state` `not_proven`, `server_cores_reason`), and the plan's
    evaluation gap are left out the same way. The reason reads: not proven: the forecast has not passed
    its accuracy check.
  - **Keep what is measured.** Actual utilization, the backlog flag, the measured target, the saturation
    alarm and the plan's system count limit stand. A growing backlog still makes the evaluation queue the
    bottleneck. Without one, the bottleneck is the queue nearest its target among those whose forecast
    is shown.
  - **No forecast alarm and no admission warning on it.** The forecast job writes no forecast figure for
    the evaluation queue or its kinds, so `queue-forecast-high` has nothing to fire on, and a write that
    adds load neither warns on that queue nor is refused by a `max_utilization` set for it.
  - **The model still prices the queue.** The bench reads that price to check it. Only what a reader
    sees is changed (`capacity.Proven`), so the gate in #3612 can compare the forecast with a run and
    lift this by removing one call.
  - **The database pool and the server CPU are hidden with it** (Fred, on #3613). Both lean on the
    evaluation unit costs. The database's cores and each server's pool come from the database's time a
    second, which is priced from the evaluation rate, so they are left out too, as is the calibrated
    reference ceiling, which is the evaluations a second at which the bottleneck fills. The live ceiling,
    from a measured utilization, stays. An evaluation, database pool or server CPU forecast alarm
    already open is closed on the next forecast pass, with the reason, and kept as history.
  - **The ingest queue, the calc tick and the sweep keep their forecasts.**
- **Rejected:**
  - Showing the forecast with a warning beside it: the figure still gets read, and copied into a plan.
  - Scaling the forecast by a guessed correction: it would be a second unproven number.
- **Amended (#3621):** the evaluation queue's forecast comes back as a range priced from the install's
  catalog ([ADR-3619](/developer/architecture/decisions/adr-3619/)) once its cost model passes the
  held-out check and was measured on the evaluation code in the build
  ([ADR-3620](/developer/architecture/decisions/adr-3620/)). The database pool and the server CPU stay
  hidden as described here.
