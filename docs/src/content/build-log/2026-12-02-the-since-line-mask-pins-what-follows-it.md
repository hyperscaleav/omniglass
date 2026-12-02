---
title: "The since-line mask pins what follows it (#2827)"
date: 2026-12-02
refs: [2827]
---

`make docs-shots-check` failed on four shots (`entity-blade`, `entity-edit-face`,
`fleet-location`, `fleet-location-systems`) with a 2,298 to 2,300 pixel box at the tag pill, and a
capture whose lab was a few minutes old aborted because the since-line rendered 185px wide in a
184px box. Both had one cause: the box was declared at the since-line's left edge, but the tag pill
follows the line on its row and sits where the text ends. A wider line moved the pill, and a box
wider than the text covered part of the pill and left the rest live, so the baseline moved with the
wall clock (the hour, AM against PM, the lab's age).

The fix is in the capture, not the console. A declared mask gains `pin: true`: the baseline render
sets the value to its declared width for the length of the shot, paints the box over that, and puts
the page back. What follows the value is laid out from the same x on every capture and stays live,
so the pill is still gated. The four since-line masks pin at 240px, sized over the widest line the
console can print (a line reads 168px at an age of minutes, and a month name, a two-digit day and an
age such as `23h 59m` add about 30px); the width check
still runs on the natural width before the pin, so a line wider than the box fails by name.

The alternatives were masking the whole header row (the verdict badge and the pill would stop being
gated, which is the region the declared box was kept for) and fixing the width in the console (the
header's design is out of scope). The clean shots the docs embed keep the real layout.
