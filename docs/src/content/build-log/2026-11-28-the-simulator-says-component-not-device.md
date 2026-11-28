---
title: "The simulator says component, not device (#2860)"
date: 2026-11-28
refs: [2860, 2826]
---

The simulator's own vocabulary is now the glossary's: the families live under `sim/component/`, the
engine's type is `sim.Component` (with `ComponentSnapshot`, `spec.Component`, `LoadComponents` and the
rest), and the docs say "simulated component" where they said "simulated device". The glossary gains
**family** and **simulated component**, and the docs lint refuses "simulated device".

A simulated product's own wire did not move. A fake vendor's `GET /api/devices`, a `devices` array, a
`device_id` key or a `device.status.changed` event is the product's protocol and stays a string literal,
held by the driver contract test and by new tests on the UCC platform's list, the Newtron panel's status
document, the world file's rooms and the outpost's lists, which fail if a key says component. The
outpost and server lists keep their `devices` JSON keys, so no released surface changed.

A guard in `internal/build` walks the simulator's Go source (`sim/`, `cmd/familygen`, `cmd/simgen`) and
fails on a package name, import path, identifier or comment that says device, naming the file, line and
the word to use. A product's wire vocabulary passes through string literals, or through a quoted token in a
comment; an explicit allowlist with a reason per entry holds any other exception.
