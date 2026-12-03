---
title: "The endpoint create's refusal follows the caller's read scope (#3022)"
date: 2026-12-03
refs: [3022, 1964]
---

`POST /endpoints` now resolves the component it names through `resolveCreateParentRef`, the
three-way split ADR-1964 gave every parent a write names, with the caller's `component:read`
picking the refusal: a component the caller cannot read answers the 422 `component not found` a
missing one gets, word for word, and one it can read but may not attach an endpoint to is a 403
naming `endpoint:create` and the way to recover. A plan's endpoints and the simulated-device add
take the same path. Tests: `TestEndpointCreateRefusalFollowsTheComponentReadScope` (the gateway,
real Postgres) and `TestEndpointCreateRefusalDependsOnlyOnTheCallersReadScope` (over HTTP).
