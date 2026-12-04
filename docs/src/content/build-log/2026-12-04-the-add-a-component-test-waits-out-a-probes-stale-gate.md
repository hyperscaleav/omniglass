---
title: "The add-a-component test waits out a probe's stale gate (#3144)"
date: 2026-12-04
refs: [3144]
---

The add-a-component flow tests a device the simulator has only just taken on. The new endpoint's
probe can read it down twice before the device answers, which closes the gate, and the gate reopens
only on the probe's next up verdict. The flow's one automatic run, made in that gap, reported the
stale gate ("the endpoint is unreachable since ... it reopens on the probe's next up verdict") as the
device's answer, so the console showed a failure for a device that was about to read fine and the
walkthrough failed intermittently. The test now runs again, every second for up to 15 seconds, when
its refusal is the endpoint's own probe gate, and reports the refusal only if the gate stays closed
that long. A refused credential or any other refusal still stands at once.
