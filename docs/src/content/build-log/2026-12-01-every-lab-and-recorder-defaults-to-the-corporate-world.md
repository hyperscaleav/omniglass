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
walkthroughs, the tapes, the probe, the browser tests' simulator run and the explorer's missions ride
the world, and every walkthrough and tape now names the world's rooms and components (a test refuses
a name the default world does not place). A lab with a scene plays the default omnibot recording,
which now reads the Hubble room's video bar. The dev fleet stays selectable with `--scenario dev`
until it is deleted; the docs screenshots still photograph it until the docs re-point.
