---
title: "The marketing loops draw their pointer in the camera pass (#2879)"
date: 2026-11-28
refs: [2879, 2876]
---

At 2x under a 1,000-system lab the recorder captured 6 to 7 frames a second (a median of 156 ms a frame
for the teaser), so the pointer it drew into the page jumped between frames and its click ripple played
in about four steps. The recorder now logs the pointer instead: each glide's start, point and length, and
each press. `pointerTrack` retimes that log through the lapses, and the camera pass draws the arrow and
the ripple inside the zoomed stage at the render's 25 frames a second. The capture also ran on a test VM
with nothing else on it, to raise the rate for the console's own animations.
