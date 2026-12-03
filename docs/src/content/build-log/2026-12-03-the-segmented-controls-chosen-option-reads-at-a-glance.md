---
title: "The segmented control's chosen option reads at a glance (#3088)"
date: 2026-12-03
refs: [3088, 3061]
---

On the dark theme the chosen segment drew darker than its own track, because the base ramp is three
near-blacks. `SegmentedControl` now borders the track and raises the chosen option as a chip: a fill
mixed from `base-content`, full-strength text and a ring (the `.badge-ghost` recipe). Inactive options
are muted and brighten on hover, and the keyboard focus ring is unchanged. Every consumer inherits it.
