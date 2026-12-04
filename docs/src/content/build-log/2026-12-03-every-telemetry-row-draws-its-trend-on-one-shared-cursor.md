---
title: "Every Telemetry row draws its trend on one shared cursor (#3094)"
date: 2026-12-03
refs: [3094, 3061]
---

The component's Telemetry list gains a Trend column that takes the row's spare width, each trend in
one 16px box over the page's time range: a metric's sparkline, a property's state strip, a metric
key's envelope across its instances (median strong, lowest and highest thin) and a property key's
share over time. A property value keeps one colour everywhere, its position in the catalog's declared
values, from a new `lib/state_palette` (three hues with no health meaning, validated as a set on the
dark surface); a value held the whole range draws quiet grey, and more changes than the width can show
fold into one band. Every row sits on the existing `CursorProvider`: pointing at any trend draws a
hairline at the same instant in every row, the hovered or focused row reads that instant in a tooltip,
the Trend header names the time, and the arrow keys, Home, End and Escape drive it; the Value column
stays current. The trends come from one `/views:run` that follows the component's topic on the tab's
stream, never a timer, so a viewer without `view:read` sees the list without the column. The time
range picker governs Telemetry as well as the Timeline. `TimeseriesChart` gains a synced spark,
`StateStrip` a track of its own and `FlatTable` a column header of its own. A probe's row, which had
no menu, now offers Source (the outpost's own probe over its endpoint), History and Alarm on this.
