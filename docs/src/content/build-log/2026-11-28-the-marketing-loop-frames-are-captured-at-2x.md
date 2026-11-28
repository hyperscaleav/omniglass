---
title: "The marketing loop frames are captured at 2x, so a zoom stays sharp (#2876)"
date: 2026-11-28
refs: [2876, 2868]
---

The loops rendered at 2880x1800 (#2868), but their frames were still taken at 1440x900, so a camera zoom
of 2.4 stretched each captured pixel 2.4 times. The recorder takes its frames through a CDP session of
its own, and Playwright applies the context's scale only on its own session, so that one screenshot at
CSS pixels. The capture session now sets the page's metrics at the render's scale (and again if it
reopens), and a loop whose first frame is not at the render size fails the run, naming the size it got.
