---
title: "A read names a related row only where its reader can open it (#3040)"
date: 2026-12-03
refs: [3040]
---

Every field that names a row beside the one a read serves now carries that row's name and id only
where the caller's own read on its tier admits it (ADR-3040.2): a component's primary system,
location and parent, a system's location and parent, and a location's parent on every list, get,
write and batch create; a cascade band's owner on the effective tags, variables and secrets (the
value stays); the fleet view's parents and placements; a search hit's system; the fleet alarm
queue's location. A system's member alarms, events and log lines are filtered to the members the caller's
`component:read` admits, in the query. One primitive, `relatedReadsFor` in `internal/api/related.go`,
does the check per tier through the gateway's batched `InScopeIDs`; a component placed where its reader cannot read says so with `location_withheld`, so the console no longer stands its system's location in for it. Guard:
`TestNoReadNamesARowItsReaderCannotOpen` calls every GET route with readers scoped to one component,
one system and one location and fails on a body naming a row they cannot open.
