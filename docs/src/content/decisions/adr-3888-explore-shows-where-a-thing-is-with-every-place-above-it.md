---
title: "Explore shows where a thing is, with every place above it"
date: 2026-12-24
status: Accepted
summary: "Whatever you can open in Explore sits at its real spot in the tree, under every location above it up to the top. A location you may not open is its name as plain text: no id, link, health, count, tag or type, and nothing about what else is in it. A component inside another, with none of its own, sits where the nearest component above it with a location is; a system inside another has only its own location (amended by #4569); a thing with no location sits under Not placed. The group \"Placed nowhere you can see\" is gone. Every other page that says where a thing is names the same locations (#4029). Extends the rule of ADR-3869 from the one location to all the ones above it."
refs: [3888, 4029, 3869, 3886, 861]
---

- **Date:** 2026-12-24 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#scopes-and-scope-operators), [the fleet](/user-guide/basics/fleet/), [ui](/developer/architecture/ui/), [api](/developer/architecture/api/)
- **Decision:** (#3888) [ADR-3869](/developer/architecture/decisions/adr-3869/) names the one location a
  component or a system points at. This names every location above it, in Explore and in the read behind it.
  1. **The rule.** A location, system or component you can open sits at its real spot in Explore, with every
     location above it up to the top. This holds for a location too, which ADR-3869 left out.
  2. **A location you may not open** is its label, or its name when it has none, as plain text. You get
     no id, link, health, count, tag or type. Nothing says what else is in it: a location beside it, or
     a system in it that you cannot read, is not there and is not hinted at. Opening it by its id or its name is
     refused exactly as before.
  3. **The answer.** `GET /views/fleet` gives a row an `above` list only where the caller may not read the
     location directly over it. The list runs from the outside in, starting at the nearest location above
     that they may read, or at the top. Each entry is the name-only reference of ADR-3869: `{name, label}`,
     plus the `id` when the caller may read that location. A component the caller can read, whose location
     and systems they cannot, is listed under `components` with the same `above`. Someone who reads every
     location gets neither field, so their answer is the size it was.
  4. **Never read, not dropped later.** One statement in the Storage Gateway walks up from all the rows at
     once. It reads each location's name, label and parent and no other column.
  5. **Two places with one label.** Names are unique under a parent, so the path of names tells any two
     places apart. The console keys on that path, and the server sends no key of its own.
  6. **No location** is its own case. A system or a component with none sits under **Not placed**.
     **Amended (#4030):** a system inside another, with no location of its own, is where the nearest system
     above it with a location is, at any depth. It sits under **Not placed** only when no system above it
     has a location. Someone who may open only the inner system sees the names of the locations above it, by
     rule 2, and learns nothing new about the outer system. The place is worked out as it is read and never
     stored. The answer says `location_inherited`, so a reader can tell it from a location of its own.
     **Amended (#4569):** this now holds for a component only. A system has only its own location, and with
     none it is under **Not placed** ([ADR-4569](/developer/architecture/decisions/adr-4569/)).
- **Context:** the architect, 2026-12-24. Explore put everything whose location you could not read under
  "Placed nowhere you can see", next to things that had no location at all. Someone given one system could
  not say which building it was in, and an owner who sees everything read that a system was out of sight
  when it had only never been placed.
- **Cost accepted:** someone given one system learns the names of the locations above it. A sensitive
  location name would show too.
- **What stays as it was.** Search never finds a location you cannot read. `GET /locations` lists only the
  ones you can, and a location's own read still names its parent only when you can open that parent.
- **Not chosen:** a flat list of hidden places with a made-up key for each, to join the rows to. A key is
  one more thing that could be tried somewhere, and the names already say which place is which. Also not
  chosen: the health of what you can see, added up on a place you cannot open. It would read as the health
  of the place. Such a place starts open instead, so trouble beneath it is on the page.
- **Amended (#4029):** the architect, 2026-12-25: every page that says where a thing is names the same
  locations, not Explore alone. That is the path at the top of a system's, a component's and a location's page,
  the Location card on pages and side panels, Alarms, Outposts and Simulation.
  1. **The answer.** `GET /components` and a component's own read give `above` beside `location_withheld`.
     `GET /alarms` and the outpost reads give it on every row with a location. In these it starts at the top, and
     only a location the caller may read carries its `id`. An outpost's `location_id` is now left out where the
     caller may not read that location; before, it was always sent.
  2. **Whose location it is.** The architect, 2026-12-26: a component with no location of its own, inside
     another component, is where the nearest one above it with a location is. Whoever may open the inner one is
     told that location by rule 2, even when they may not open the outer one, on its page, in Explore, in
     Simulation and on its alarms. The component reads and the fleet view say `location_inherited`, and
     `location` and `location_id` stay the component's own. Nothing else about the outer component is given.
     A component placed only through a system is told that system's location only when the caller may read the
     system; the ruling does not cover that case.
  3. **Everyone's fleet view.** Someone who reads every location still gets no `above`. They now get
     `components` too, for each component that is in no system and is placed only through the component it is
     in. Before, those sat under **Not placed**.
  4. **One walk.** The fleet view and these reads share the walk up the tree in the Storage Gateway, and the
     pages share one drawing of the path.
