---
title: "A system's slots show hidden occupants as a count, not as empty (#3033)"
date: 2026-12-03
refs: [3033, 3021, 3037]
---

A reader who cannot open some of a slot's occupants (#3021, #3037) was shown them as missing:
the slot strip drew a hidden occupant as an empty square, System Zoom matched a position label to
an occupant by list index so a visible occupant could borrow a hidden one's label, and the Add
component flow counted "N in it" from the names the reader may read. `GET /systems/{name}/health`
now carries a per-slot `hidden`: how many assigned components the caller may not read, a count
with no names and no ids (zero for a reader who can open every occupant). The console draws
those as "N not visible to you" on the strip and the member list, matches Zoom's positions to
occupants by name, and counts every slot from its full `assigned`. Tests:
`TestSystemHealthSlotsStayInComponentScope` and `TestASystemHealthNamesOnlyTheComponentsItsReaderCanOpen`
(both readers), plus the strip, Zoom, member-row and Add component flow suites.
