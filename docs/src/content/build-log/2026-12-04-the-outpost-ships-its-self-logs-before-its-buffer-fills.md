---
title: "The outpost ships its self-logs before its buffer fills (#3131)"
date: 2026-12-04
refs: [3131, 1692]
---

The outpost drained its self-log buffer once per report window and held 1,000 lines, so a busy outpost
(about 24% of lines at corporate 3,000, per the #3091 scale gate) dropped lines at the cap before any
batch carried them. The sink now asks the run loop for a drain when it holds 250 lines, and its cap is
2,000, so the cap is a backstop for a stalled drain. A line dropped there is still counted as
`self-log-overflow` and named by a warning line on the lane. `TestLogSinkAsksForEarlyDrain` pins the
early drain and `TestLogSinkNoDrainStillCounts` pins the bounded, counted backstop.
