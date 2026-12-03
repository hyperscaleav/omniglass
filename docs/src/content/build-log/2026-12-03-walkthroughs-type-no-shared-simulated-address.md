---
title: "Walkthroughs type no shared simulated address (#3054)"
date: 2026-12-03
refs: [3054, 2970]
---

Since #2970 a driver attach aimed at a simulated address another component's attach on the same
outpost already targets is a 409. The probe replays every walkthrough on one stack, and
`fix-an-endpoint-in-place`, `set-up-monitoring` and `test-an-endpoints-poll` all typed 127.60.9.9, so
the later two were refused, collected nothing, and timed out waiting for Uptime in Vitals (the
explorer saw `set-up-monitoring` fail at step 16). Each now types its own address (9.11, 9.9, 9.10),
and `TestWalkthroughsDoNotShareASimulatedAddress` fails when two scripts type the same one.
