---
title: "Search reads a component hit's location by name, not slug (#2842)"
date: 2026-12-02
refs: [2842, 2808, 2757]
---

A component hit in the command palette read as the slugs of its location chain and system
("branch-01 / branch-01-main / branch-01-main-1 / branch-01-main-1-01 · in branch-01-huddle-room-1").
`GET /search` now also carries, on a component hit, `location_labels` (one reading for each segment
of `location_path`), `system_label` and `system_location`, read through the caller's own scopes: a
location or system the caller may not read keeps its name, never its label. The palette reads the chain
by label, collapses a long one to its first and last parts, and names the system with the location it
sits at unless the chain already ends there. Without the new fields the row falls back to the slugs.
