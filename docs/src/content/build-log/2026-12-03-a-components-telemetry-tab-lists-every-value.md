---
title: "A component's Telemetry tab lists every value, grouped by key, instance, kind or none (#3093)"
date: 2026-12-03
refs: [3093, 3061]
---

A component page has four tabs: Overview, Telemetry, Timeline and Configure. Telemetry is one quiet
list of every value the component holds, built on a new `FlatTable` primitive (the table `FlatList`
now draws through, with a fixed trailing actions cell): a kind icon, the name with its unit, the value
and Last observed, grouped by key (a key's instances as one line of chips fading into a popover),
instance (by the driver's row noun, never merging two nouns), kind or none, with a kind filter and a
text filter, all three in the address. Freshness shows only by exception: a stale age in the warning
colour with a trailing clock, a default tag where the contract stands in. Each row's ⋯ menu offers
Source, the rule that wrote a computed value, History, Alarm on this and Remove on a missing
instance, each only to a viewer who may take it. Last observed reads through one accessor
(`lib/last_observed.ts`) that #3091's `observed_at` replaces. Vitals, the instance tables and
Overview's metrics grid are gone, and Activity's commands, events and logs moved under the Timeline,
so an old `?tab=activity` address lands there. The Trend column (#3094) and the value drawer (#3095)
come next.
