---
title: "One simulated world: the scale plan seeds every lab, the dev fleet's lessons join corporate as the training scene"
date: 2026-11-30
status: Accepted
summary: "The lab runs one simulated world. The scale path (a scenario manifest resolved at a size, seeded by devseed.SeedPlan with one outpost per site) is the one loader; the hand-seeded dev fleet retires. A learner's lab keeps its data and re-runs cleanly (the plan seeder reconciles what exists), --fresh discards it; perf and scale labs stay throwaway. The dev fleet's people, config, faults, planted credential faults, method zoo, secret cascade and worked telemetry join corporate as the training scene, content layered onto the world and assigned by room role, with its products and standards. The retired names dev, large, degraded and storm are removed, not aliased. Overrides #2314's thin cut that kept two loaders."
refs: [2863, 2932, 2314, 2859]
---

- **Date:** 2026-11-30 | **Status:** Accepted | **Pages:** [the lab](/developer/contributing/lab/), [simulation](/concepts/collection/simulation/)
- **Decision:** (#2863, the architect's rulings of 2026-11-30.) One world. `lab run`, `make lab` and
  `seed-dev` come to seed the corporate scenario at 20 systems by default, and the scenario and size
  are picked at run. The scale path is the one loader: `labscenario.Resolve` turns a manifest into a
  plan and `devseed.SeedPlan` lays it down, one outpost per site (the topology the scale lab already
  runs). Whatever the hand-seeded dev fleet carried that corporate lacked joins the corporate world,
  declared as the **training scene** (`internal/lab/scenario/scenes/training.yaml`) whose every
  reference is a room role (an archetype's first site, a standard's k-th system there, a slot's n-th
  component), never a hand-typed component name: the people and their scoped grants, variables, tags,
  files, the product contract line and its property values, the calc and event rules, the
  subscriptions, the device faults and the planted credential faults, the method zoo's endpoints, the
  three-tier secret cascade and the worked telemetry. Following #2314's model, the scenario is the
  world and a scene is content layered onto it: scenes are one set, a lab asks for one by name
  (`--scene training`), and the same mechanism can later carry `degraded` and `storm`. The dev fleet's products (polaris-sky-c6,
  lyra-gn-12, boreal-edge-98, generic-device) and standards (auditorium, classroom, training-room,
  mr55) join corporate's headquarters, one room of each standard, so every product is placed at the
  learner's size. **The learner's contract:** the default lab keeps its data and a re-run reconciles
  what exists (the plan seeder looks each row up before it creates it, so seeding twice changes
  nothing), `--fresh` discards it; a perf or scale lab stays throwaway and seeds the plan bare, with no
  scene, so its figures measure the fleet and not a planted fault. **Removal, not aliasing:** the
  scenario names `dev`, `large`, `degraded` and `storm` (all in v0.1.0) are removed under
  `BREAKING CHANGE:` when the hand-seeded fleet is deleted; `empty` stays. The work lands as four
  stacked PRs: parity (this decision's first), the default flip, the docs re-point, the deletion.
- **Context:** Two worlds described one thing differently and drifted: the dev fleet's scheduling
  service covered no rooms while corporate's bound 20 (#2859), and a fix to one never reached the
  other. #2314's thin cut kept the seeded and sized loaders as two code paths; that cut is overridden.
  The ruling names a standard `it` among the dev-only ones; the template catalog holds no standard of
  that name and the dev fleet places none, so the unclassified generic device the dev fleet kept in its
  auditorium joins corporate the same way, as a member of the auditorium filling no slot.
- **Amended (#2935, the last of the four PRs):** the hand-seeded fleet is deleted: `fixtures.yaml`,
  `RunScenario`, `Replicate`, `Degrade`, the identity-by-position re-seed and their tests. The scenario
  names `dev`, `large`, `degraded` and `storm` are removed, not aliased, under `BREAKING CHANGE:`;
  `empty` stays, a fresh install with nothing beyond the boot seed. `lab run`, `lab seed` and
  `seed-dev` refuse a retired name with the scenarios that exist (`lab.CheckScenario`), and `seed-dev`
  no longer lays down a seeded fleet. A scenario that wants more rooms or a bad day is `corporate`
  sized by `--systems` or a scene layered on it, never a second hand-written fleet.
