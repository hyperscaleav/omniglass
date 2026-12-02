---
title: "Every lab and recorder defaults to the corporate world at 20 systems (#2933)"
date: 2026-12-01
refs: [2933, 2863]
---

The second of four PRs toward one simulated world
([ADR-2863](/architecture/decisions/#adr-2863-one-simulated-world-the-scale-plan-seeds-every-lab-the-dev-fleets-lessons-join-corporate-as-the-training-scene)).
A bare `omniglass lab run`, `make lab` and `seed-dev` now seed the corporate scenario at 20 systems
with the training scene, stated once in `lab.DefaultScenario`, `DefaultSystems` and `DefaultScene`.
With no `--systems` the lab is the learner's: kept between runs in its own project, an outpost per
site, back with a bare `lab run`; `--systems` still makes a bare, throwaway scale lab, and the
perf, measure and marketing labs stay bare. The recorders' lab takes the binary's default, so the
tapes and the browser tests' simulator run ride the world, and every tape now names the world's rooms
and components (a test refuses a name the default world does not place). A lab with a scene plays
its scene's omnibot recording, `training`, which reads the Hubble room's video bar. The walkthroughs
and the probe that replays them stay on the dev fleet until they are re-pointed, as the docs
screenshots do until the docs re-point; the dev fleet stays selectable with `--scenario dev` until
it is deleted.
