---
title: "The Timeline is the overlay alone: events, logs and commands are lanes (#3096, #2929)"
date: 2026-12-03
refs: [3096, 2929, 3061]
---

A component's Timeline tab draws the overlay and nothing under it. The events, logs and commands that
Activity's lists held are lanes on the one axis; a lane mark opens the rows it stands for, and a command
opens as a `CommandItem` (#2929): one quiet line (when, what was asked, its outcome and why) that opens
in place to its lifecycle and three groups (what was asked, how it settled, where it ran), with a link
that lands on the Timeline (`?tab=timeline&command=<id>`). `CommandsPanel`, the metrics grid under the
overlay and the two occurrence lists are gone; Issue a command and the empty lane's "why nothing can
reach it" moved onto the commands lane header and body. A lane group with nothing in range folds to its
header and count, rows read the catalog's label (the raw key on the tooltip), a system's member health
folds into a Members group of labelled rows, the teaching line is an InfoTip beside the reading, and
the lane headers match Telemetry's group headers. The overlay's readout and the endpoint blade's last
poll reads go through `formatValue`, so a ratio reads as a percent. Reading commands needs
`command:read`; without it the lane says so instead of failing its read.
