---
title: "A component's Overview opens At a glance on its starred values (#3162)"
date: 2026-12-04
refs: [3162, 3069]
---

A component's Overview gains **At a glance**, below Why: the keys its running drivers star, in star
order, each as its Telemetry row (value, last observed, stale and default markers, trend over the
page's range, and the row menu), a key with instances as one row with its chips. It is the Telemetry
list in a glance mode (`AtAGlance`, one section taking an owner and its running drivers), so a row
reads the same in both places and a later dashboard widget (#1826) can register it as it is. It
renders in a page and in a blade, keeps its value drawer in its own state rather than the page's
address, and is absent when nothing starred is held or the reader lacks `driver:read`. Overview
used to repeat no value; it now repeats the starred ones, by design.
