---
title: "Two adds of a simulated device never share an address (#2557)"
date: 2026-12-02
refs: [2557]
---

The add-a-component flow takes a new simulated device's address from a plan that reserves nothing,
so two operators committing at once could each be handed `127.60.0.N` and the simulator then
reported one of them failed. The endpoint create now settles it: a driver attach aimed at a
simulated address (127.60.0.0/16) that another component's attach on the same outpost already
holds is a 409 naming the address, and the holder only to a caller who can read that component (a component outside the caller's scope is never named), taken under a transaction lock so two creates at
once see each other's row. An edit (PATCH) that moves a driver attach onto a held address is refused the same way. A reachability probe aimed at a simulated device stays allowed, since
that is the alias of #2461. The flow plans again on that 409, up to three times, and commits the
next free address without the operator retyping anything. Tests: `TestSimAddressClaim` (two
concurrent attaches on real Postgres), `TestSimulationFleetAPI` (the 409 over HTTP) and
`commitReplanning` in `add_component_flow.test.ts`.
