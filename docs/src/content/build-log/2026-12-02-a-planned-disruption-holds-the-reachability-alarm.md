---
title: "A planned disruption holds the reachability alarm while its device boots (#2927)"
date: 2026-12-02
refs: [2927, 2915, 1651]
---

Rebooting a PDU outlet from the console held its fed endpoints' gates until each read up again, but a
codec that boots for 40 s still raised Reachability lost: the probe kept reading it down after the
command's quiet, and the rule judged those readings with no knowledge of the hold. The rule now does.
While an endpoint's published gate holds a planned disruption, a rule on its `endpoint-reachable` waits
instead of firing; the downs still land, and the device's own up reading ends the wait with no alarm.
A device that never comes back alarms once the hold ends, at the outpost's backstop or the server's own
(the command's delivery plus its type's `hold_seconds`), and a refusal, another key or another endpoint
is judged as before ([ADR-2927](/architecture/decisions/#adr-2927-a-planned-disruption-holds-the-reachability-fire-not-the-probe)).
