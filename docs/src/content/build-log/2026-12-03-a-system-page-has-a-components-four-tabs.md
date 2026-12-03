---
title: "A system page has Overview, Telemetry, Timeline and Configure, and Activity retires (#3097)"
date: 2026-12-03
refs: [3097, 3061]
---

A system page has the component page's four tabs. Telemetry is the component's list on the system's own
metrics and properties, each with Last observed from `observed_at`, and its row menu offers Source and
History but no Alarm on this, since an alarm needs a component; the members' values are #3070. Activity
is gone: its events, logs and health history are Timeline lanes, `?tab=activity`, `history`, `events`
and `logs` open the Timeline and `?tab=data` opens Telemetry, and Uptime with its 30-day strip moved to
Overview, where it sits beside the record it is measured from rather than on a tab the range picker
governs. Overview's metrics grid retired into Telemetry, so the lab's system page load makes three
fewer reads. ADR-3097 records the decisions.
