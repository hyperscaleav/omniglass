---
title: "The rule editor reads a chosen component by id (#2909)"
date: 2026-12-02
refs: [2909, 2889]
---

A component's name is unique only within its location, so the lab's two `power-1` PDUs made the rule
editor's read of the chosen component's metrics and properties by name answer 409, and its "On
<component>" list came up empty. [#2889](https://github.com/hyperscaleav/omniglass/issues/2889)
moved the instance read to the component's id; the metrics and properties reads now go by id too,
so no request the editor makes names a component by a name that can be ambiguous.
