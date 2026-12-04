---
title: "A rule reads the default window through the variable cascade (#3172)"
date: 2026-12-04
refs: [3172, 3103]
---

The sixth slice of named windows (#3103) gives the platform one default window. A fold input may name
`window: default`, and each computation resolves it for the rule's owner from the `calc-window` variable
(json, `{"window": "month", "zone": "America/Denver"}`) through the variable cascade: the component's
own binding, else its primary system's, else its location's, else the platform's, and the built-in
`last_30d` with none bound. A system owner resolves down its own system and location trees, from the same
cascade query, which now takes either owner. The state records the span the default resolved to, so a
figure still says exactly what it covers. Writing a `calc-window` at any rung checks it as a window (a
422 when it is not one) and re-marks every rule reading the default on every owner it selects, taking
those rules before their marks so a concurrent rule write cannot deadlock with it. A rule naming the
default is checked at write against the platform's window and its fold's tier, a platform `calc-window`
past a reading rule's tier is refused naming the rule, and a lower rung's binding past the tier is
recorded as the rule's error on the owner that reads it. The variable is `calc-window`, not the design's
`calc_window`, because a variable's name is an entity name (ADR-3172).
