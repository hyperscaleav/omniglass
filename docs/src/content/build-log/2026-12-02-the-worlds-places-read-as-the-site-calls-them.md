---
title: "The world's places read as the site calls them, a sign shares the conference room, and a docs lab holds a silent outpost (#2934)"
date: 2026-12-02
refs: [2934, 2863]
---

The world side of the docs on the one world
([ADR-2934](/architecture/decisions/#adr-2934-a-labs-places-read-as-the-site-calls-them-and-a-sign-shares-its-conference-room)).
The scale plan labels every place it seeds, generated from the plan: a building by its manifest name
("Tower", "Main"), a floor by its number ("Floor 12") and a room by the system it holds ("Auditorium",
"Huddle 1"), every name unchanged. A standard may share another's rooms (`shares_room_with`), and the
corporate signage shares the divisible conference rooms, so at the learner's 20 systems
`hq-tower-12-01` holds the conference room and its Signage. Explore's expander names a folded row's
outer places, so two sites' buildings both called Main read apart. A scale lab with no outpost
enrolls and claims `edge-hq` with no process behind it, so outpost-silent raises on it, and the
training scene lands the training room's people counter and control processor series as their
outpost would have, so the room rules compute the room's occupancy and temperature. The walkthroughs
and marketing shots that named a rendered address name the place's label, the six walkthroughs that
put a device in the signage room put it in the conference room, and the recorders' guard holds every
room a recording names to the default world.

A learner's lab kept from before this change holds the headquarters' sign in a room of its own and
the generated labels, so its next run is refused as another plan's lab: start it over with
`omniglass lab run --fresh`.
