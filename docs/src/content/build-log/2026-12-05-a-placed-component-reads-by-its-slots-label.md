---
title: "A placed component reads by its slot's label, not a generic type label (#3192)"
date: 2026-12-05
refs: [3192, 2934, 2757]
---

A lab's component list read the lectern PC as "Computer" and the capture appliance as "Recorder", the labels
of their component types. The plan now labels a component from the slot it fills (a standard's slot label:
"Lectern PC", "Lecture Capture", "Assistive Listening"), numbered by the slot ordinal when the slot holds
several, and a component outside any slot keeps its type's label (ADR-2934 amendment). The walkthrough and
docs-shot scripts that named the old labels follow ("Touch Control", "Network Switch", "Power Conditioner"),
and the label guard now knows slot labels too. `TestPlannedComponentsReadBySlotLabel` pins the rule.
