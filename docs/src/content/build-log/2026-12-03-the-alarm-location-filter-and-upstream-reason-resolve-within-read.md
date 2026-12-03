---
title: "The alarm location filter and the upstream reason resolve within read (#3040)"
date: 2026-12-03
refs: [3040]
---

`GET /alarms?location=` now resolves the location it names among those the caller's
`location:read` admits, so a location the caller cannot read narrows the queue to what a location
that does not exist does, body for body. The reachability read's upstream gate reason keeps its
kind and drops the upstream component's uuid, as it already dropped the name, where the caller
cannot open that component (ADR-3040.2), and the Dependencies panel still states such a hold without naming its holder. Tests: `TestAFilterNamingALocationOutsideReadMatchesNothing`
and `TestReachabilityNamesTheUpstreamAGateIsHeldBy` (over HTTP, real Postgres).
