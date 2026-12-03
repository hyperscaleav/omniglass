---
title: "The marketing loops render at twice the viewport, and the teaser walks back to the room (#2868)"
date: 2026-11-28
refs: [2868, 2299, 2752]
---

The marketing loops were 1440x900 at 0.4 to 0.9 Mbps, so on a desktop the console's text blurred into
blocks: the recorder took its frames at 2x, but the camera pass rendered at the viewport's size and the
encoder raised the crf until the clip fit 1.5 MB per 15 seconds. The camera pass now renders at twice the
viewport (`renderSize`, the scene in viewport pixels under a 2x root), and the budget is 4 MB per 15
seconds, about 2 Mbps at that size. H.264 only, so the landing page needs no player change.

The teaser's return from the fixed display to its room was a `press: Escape`, which moved no pointer and
no camera, so the drawer swapped under the zoom with nothing on screen to show why. It now clicks the
drawer's Back, which the camera follows, and the shot list refuses `press: Escape` at parse time.
