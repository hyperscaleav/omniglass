---
title: "A forecast alarm left on another server is closed by the server that holds the forecast job"
date: 2026-12-22
status: Accepted
summary: "One server writes the queue forecast on its own component. On each pass it closes the queue forecast and saturation alarms open on every other server's component, with the reason, and keeps them as history, so a job that moves leaves no alarm open for good"
refs: [3435, 3863]
---

- **Date:** 2026-12-22 | **Status:** Accepted | **Pages:** [capacity](/concepts/platform/capacity/#the-forecast-alarm)
- **Context:** One server at a time writes the queue forecast, on its own server component, under the
  forecast job's lease. An alarm is cleared only by a newer forecast on the same component. If the
  lease moved to another server, the old component got no new forecasts, so its alarm stayed open for
  good, even after the load dropped.
- **Decision:**
  - **The holder closes the others' alarms.** On each pass, the server holding the job ends the open
    `queue-forecast-high` and `queue-saturating` alarms on every component except its own. The reason
    reads: the forecast job moved to another server. The alarm stays as history.
  - **A hot queue shows one alarm.** If the load is still high after the move, the alarm closes on the
    old server and opens on the new one, so the history shows a close and an open at each move.
- **Rejected:**
  - Writing the forecast on every server: each server would alarm, and one forecast is meant to be
    written however many servers run.
  - Clearing any alarm whose figure has gone quiet: a new rule behavior for every rule, far past this
    bug.
- **Later:** the forecast is about the deployment, not a server. Writing it on one component no server
  owns is the better model, filed as #3863. It would make this cleanup a one-time step.
