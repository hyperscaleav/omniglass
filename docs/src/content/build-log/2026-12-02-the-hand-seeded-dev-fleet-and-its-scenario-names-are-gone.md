---
title: "The hand-seeded dev fleet and its scenario names are gone (#2935)"
date: 2026-12-02
refs: [2935, 2863, 3019, 2987]
---

The last of #2863's four PRs deletes the dev fleet: `internal/devseed/fixtures.yaml`, the scenario
registry (`dev`, `large`, `degraded`, `storm`), `RunScenario`, `Replicate`, `Degrade`, the
identity-by-position re-seed and the tests that only tested them. The corporate world with the
training scene is the one simulated world; `empty` stays as a fresh install.

**BREAKING CHANGE:** `--scenario dev|large|degraded|storm` is refused by `lab run`, `lab seed` and
`seed-dev`, each naming the scenarios that exist, and `seed-dev` no longer seeds a fleet of its own.
Use `corporate` (sized with `--systems`) or `empty`. A database kept with the dev fleet is not laid
over by the world: start the lab again with `--fresh`. The explorer's `alarm-storm-triage` and
`automate-from-the-cli` missions now read the training scene's planted faults, and
`enterprise-scale` takes a `systems` size.
