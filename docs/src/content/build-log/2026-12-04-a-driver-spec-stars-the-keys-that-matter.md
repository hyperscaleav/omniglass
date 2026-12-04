---
title: "A driver spec stars the keys that matter (#3159)"
date: 2026-12-04
refs: [3159, 3069]
---

A driver spec gains `stars`, the ordered list of keys worth seeing at a glance. A star is a whole
key the spec emits, on the metric or property lane, listed once; the write refuses anything else
with a 422 naming the key and the reason. The driver list and get reads carry `stars`, each
resolved along the search path to its key, lane and namespace, derived from the spec on every read
and never stored twice. The reference is [the driver spec](/developer/driver-spec/#stars).
