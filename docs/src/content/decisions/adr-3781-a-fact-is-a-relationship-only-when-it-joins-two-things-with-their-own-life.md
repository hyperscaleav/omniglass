---
title: "A fact is a relationship only when it joins two things with their own life, otherwise it is a field"
date: 2026-12-21
status: "Accepted"
summary: "Location, product, tags, lifecycle and type parents are fields. Manages, schedules, membership, runtime and connection are relationships. A fact is a relationship when it joins two fleet things that each have their own life, can be many to many, or can explain an alarm. Instance parents come out, there is no inside or containment type, and a port is a part of a component, not a relationship."
refs: [3781, 3624, 3780, 3635, 3804, 3808, 3820]
---

- **Date:** 2026-12-21 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/#fields-and-relationships)
- **Context:** [ADR-3624](/developer/architecture/decisions/adr-3624/) made one graph of typed
  relationships and left four facts as fields, but it did not say how to tell the two apart. Without a
  test, each new fact starts the same argument: is a frame's card "inside" the frame, is a room "inside"
  a building, is a system "inside" a system. The answer decides where the fact is stored, who may change
  it, and whether it can explain an alarm.
- **Decision:**
  1. **The test.** A fact is a relationship when it joins two fleet things that each have their own
     life, can be many to many, or can explain an alarm. Otherwise it is a field.
  2. **Fields:**
     - **Location.** It is the one tree. Where a thing sits is its location, not an "inside"
       relationship. A thing has one place, and the tree is the customer's own list.
     - **Product.** One value from a catalog. The product has no life in the fleet.
     - **Tags.** Labels the customer keeps. A tag explains no alarm.
     - **Lifecycle.** A state the thing is in, not a second thing.
     - **Type parents.** True inheritance: a type takes what its parent type has. They stay.
  3. **Relationships:** manages, schedules, membership, runtime and connection, as
     [ADR-3624](/developer/architecture/decisions/adr-3624/) defines them. Each joins two things that
     each have their own life, and each can explain an alarm or carry a value.
  4. **Instance parents come out.** System parents come out in phase 4b
     ([#3780](https://github.com/hyperscaleav/omniglass/issues/3780)). Component parents come out with
     bays in phase 3 ([#3635](https://github.com/hyperscaleav/omniglass/issues/3635)). Each reader of
     `parent_id` moves to a runtime bay, membership, location or manages, as those issues list.
  5. **Data and its subject** (ruled 2026-12-21, [#3820](https://github.com/hyperscaleav/omniglass/issues/3820)).
     Data is stored on the component that reported it, under the instance or record it was reported for.
     Which component or system it describes is a relationship. **Amended (#3820):** built for a
     service's records linked to components, as [ADR-3820](/developer/architecture/decisions/adr-3820/)
     records; a record linked to a system still lands on the system.
  6. **A port is not a relationship** (ruled 2026-12-21,
     [#3804](https://github.com/hyperscaleav/omniglass/issues/3804),
     [#3808](https://github.com/hyperscaleav/omniglass/issues/3808)). A port is an entity on a
     component. Its name is the instance key, its type is the physical connector, and its protocols say
     what it carries. A connection is the relationship between two ports.
- **Rejected:**
  - An inside or containment relationship type. Where a thing sits is its location, and a frame's card
    is a runtime bay, so a third word for "inside" has no fact left to hold.
  - Location as a relationship. A place does have health and access grants, but both run down the
    tree: a place has one parent, a thing sits in one place, and nothing is ever many to many. Health
    rolls up and grants pass down along the tree, never across from one peer to another, so the tree
    already answers every question a relationship would.
  - Keeping instance parents beside relationships. Two ways to say the same fact drift apart, and a
    parent column cannot be many to many or explain an alarm.
  - A port as a relationship end with no entity of its own. It would have nothing to name, and its
    connector and protocols would have no home.
- **Consequences:** a new fact is placed by the test, not by argument. The Relationships page carries
  the test. The page describes only what is built: instance parents still in place is a limit there
  today, data stored where reported reached the page with #3820, and ports as entities reach it with the
  slice that builds them (#3808).
