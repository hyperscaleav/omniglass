---
title: "A lab's places read as the site calls them, and a sign shares its conference room"
date: 2026-12-02
status: Accepted
summary: "The scale plan labels every place it seeds, generated from the plan: a building by its manifest name in words, a floor by its number, a room by the label of the system it holds; names stay the addresses. A standard may share another's rooms (shares_room_with), so the corporate signage sits in the divisible conference rooms and the learner's world has a room holding two systems. A no-outpost scale lab enrolls its first site's outpost, silent, and lands the training room's members' worked series. Diverges from ADR-2757.2, which kept the location's label the address."
refs: [2934, 2863, 2757]
---

- **Date:** 2026-12-02 | **Status:** Accepted | **Pages:** [the lab](/developer/contributing/lab/), [simulation](/concepts/collection/simulation/)
- **Decision:** (#2934, the architect's rulings for the docs on the one world.) The scale plan labels
  every place it seeds, generated from the plan and never listed by hand: a building by its manifest
  name in words ("Tower", "Annex", "Main"), a floor by its number ("Floor 12"), and a room by what its
  company names it, the label of the system it holds ("Auditorium", "Huddle 1"), the first the plan
  places there when a room holds two. Every name stays the address it was, so the walkthroughs, the
  tapes, the marketing pins and the scenes' roles keep working. A standard may declare
  `shares_room_with`: the k-th system of it at a site is bound in the room of the site's k-th system of
  the named standard, and takes a room of its own when the site has fewer; the corporate signage shares
  the divisible conference rooms, the room booking sign at the door. Totals and every other system's
  room are unchanged. A scale lab with no outpost enrolls and claims its first site's outpost with no
  process behind it, so the check-in timer reads it silent, and the training scene lands the training
  room's members' series as their outpost would have, so the room rules compute the room's values.
- **Context:** The docs on the one world read a room as "Hq Tower 12 01" and a building as "Hq Tower",
  labels the server rendered from the address, so Explore told an address twice and no room held two
  systems. [ADR-2757.2](/developer/architecture/decisions/adr-2757-2/)
  kept the location's label the address and the system's the name; the architect ruled that a place
  reads as its site calls it, the address staying in its name. A component's health still needs an
  endpoint that has delivered (or an alarm), so a lab with no outpost reads its unfaulted components
  unknown; no endpoint is faked to read them healthy.

- **Amendment (#3192):** the same seed-time rule extends to components. The plan generates a placed
  component's label from the slot it fills (the standard's slot label, a variant's own over its
  parents'), numbered by the slot ordinal when the slot holds several, so a lectern PC reads "Lectern PC"
  rather than its type's "Computer". A component filling no slot, a system member or a service, keeps
  the type's label (or the manifest's). Labels stay generated at seed time in one place
  (`componentRow.label`); no read-time derivation is added, and the platform's own label for a component
  an operator places is unchanged.
  A re-seed of a kept lab relabels an existing seeded component only when it still reads as the seed
  once labelled it (its type's label, numbered by the slot ordinal), so an operator's own rename is
  never overwritten.
