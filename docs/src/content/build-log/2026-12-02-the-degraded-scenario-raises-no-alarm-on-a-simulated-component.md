---
title: "The degraded scenario raises no hand alarm on a simulated component (#2468)"
date: 2026-12-02
refs: [2468, 2434]
---

Beside the simulator, the degraded and storm scenarios no longer hand-raise an alarm on a component the
simulator serves. Those components collect healthy, so the alarm had no rule behind it and contradicted
what the component reported, the same contradiction #2434 removed from the dev fleet. The hand-raised
alarms now land only where nothing simulates the component: the storm's replica copies, which keep it
above its floor of open alarms, and any run without the simulated fleet (the docs screenshots), which
is unchanged.
