---
title: "What a component or system relies on is one graph of typed relationships"
date: 2026-12-14
status: "Accepted"
summary: "Components and systems form one graph joined by typed relationships. Each type is a catalog row with a closed set of behaviors, stored in its own table (containment is a column), declared by drivers through provides and uses. A system slot is filled by a component, a child system or a service's record. It replaces dependencies, identity bindings, system members and slot assignments, and renames both parent columns inside_id"
refs: [3624, 50, 422, 752, 1743, 1002, 1248, 2036, 3331, 1282, 2877, 2875, 2895, 2910, 2927, 3200, 3249, 3556, 3601, 3605, 3607, 3625]
---

- **Date:** 2026-12-14 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/), [core entities](/concepts/fleet/core-entities/), [collection](/concepts/collection/), [alarms and actions](/concepts/health-and-alarms/alarms-actions/), [commands](/concepts/telemetry/commands/), [identity and access](/concepts/access/identity-access/), [health](/concepts/health-and-alarms/health/), [outposts](/concepts/collection/outposts/)
- **Context:** Omniglass manages systems, and a system works only when what it relies on works.
  Today those facts live in stores that do not read each other: dependencies and their
  proposals, the component and system parent columns, system members, slot assignments, and
  identity bindings with their unbound inbox
  ([ADR-1282](/developer/architecture/decisions/adr-1282/)). One PDU outlet is
  written four times; health cannot see dependencies and correlation cannot see slots;
  component and system alarms group two ways
  ([ADR-3200](/developer/architecture/decisions/adr-3200/)); the fact that a cloud observes a
  system is invisible to alarms.
- **Decision:** the [relationships page](/concepts/fleet/relationships/) holds the detail as each phase builds it;
  these are the choices.
  1. **One graph.** Components and systems are joined by relationships, each word the same in the API,
     the console and the docs. A recorded state change, once also called an "edge", is a
     transition (the shipped word). "Edge outpost" and "at the edge" keep their network meaning.
  2. **One catalog row per relationship type**, rendered into the generated
     relationship type catalog on the [relationships page](/concepts/fleet/relationships/): power, connection, host, signal, observation,
     management, containment and assignment. Behaviors are a closed set the code owns.
  3. **One table per type**, except a type with one upstream per downstream and no instance,
     which is a column: containment is `inside_id`, so scope checks stay join-free and the
     component table gains no other column. A card's card slot lives on its host relationship.
  4. **Drivers declare relationships** with `provides` and `uses`; each function's `identity:` block becomes its `record_key`, keeping its
     own extract path. A
     record is stored on what it describes; a part of an upstream stays on it and is read
     through. A push token never decides where a record lands: only a component can own a push,
     and a service component's keyed records land through its observation relationships.
     Amends [ADR-0422](/developer/architecture/decisions/adr-0422/) (a system's values arrive
     through a relationship, not a push naming it),
     [ADR-0752](/developer/architecture/decisions/adr-0752/) (the fence is unchanged and now
     covers a service's records) and [ADR-1743](/developer/architecture/decisions/adr-1743/)
     (the push face renders keyed records under the service).
  5. **Observation and management are separate types.** Values coming in and commands and
     declared values going out are two relationships, often from two upstreams, so a booking service
     never reads as control, and observed values and declared values each have a path for config
     work ([#1248](https://github.com/hyperscaleav/omniglass/issues/1248)).
  6. **Instances are the rows an upstream reports**, named on a relationship by `upstream_instance` and
     `downstream_instance`, and a form labels that input by its row
     noun; [#2910](https://github.com/hyperscaleav/omniglass/issues/2910) stands, so products
     declare no counts.
  7. **A system reads its slots.** A slot is filled by a component, a child system or a
     service's record, through a relationship; how a system turns its slots into health is the health
     model (#3331's ADR). One service component
     serves the whole fleet, with one relationship per record. Assignment widens no grant.
  8. **An alarm is a consequence of a root only in each type's scope**, through components that
     are dark or unseen whether or not they alarm, with gates winning loops, held commands as
     roots and one root chooser for component and system alarms. The shipped words root alarm
     and consequence stay.
  9. **Permission per type:** update on the downstream plus the type's upstream permission; no
     separate relationship permission.
- **Rejected:**
  - Keeping the stores apart and adding another for clouds.
  - One generic relationship table: weak constraints, and every hot path filters by type.
  - A containment table: a join on every scope check, and a name store to keep in step.
  - The names edge (a graph word an operator would have to learn; it also clashed with the
    outpost and state-change senses), link (port link state), relation (reads as a database
    term), report (KPI and SLA reports), path (renamed connection), membership (renamed
    assignment), `at` (a time), setting (a platform preference), and any other console label
    that differs from its API field.
  - Storing a cloud's records on the cloud: wider read scope, the instance cap, lost history,
    one root for every system.
  - One type for observation and management: a booking service would read as control, and
    values and declared values often come from different upstreams.
  - Product outlet and port counts: they reverse #2910.
  - Listing a standard's expected services beside its slots: a second way for a system to need
    things.
  - A component per system for each service (a placeholder in every system): thousands of made-up
    components, each with its own credentials and polling.
  - A slot's count as a quorum, and the route as a signal relationship: system alarms name one component,
    and the route names no controller.
- **Reverses and amends:**
  - Reverses [ADR-3556](/developer/architecture/decisions/adr-3556/)'s rejection of a stored
    feed relationship.
  - Reverses [ADR-2895](/developer/architecture/decisions/adr-2895/)'s "along every kind of
    dependency": an alarm is a consequence of a root only in each type's scope.
  - Reverses the option [ADR-2927](/developer/architecture/decisions/adr-2927/) rejected,
    "raising the alarm and marking it consequential"; its rule that probe samples land in
    history stands.
  - Amends [ADR-2036](/developer/architecture/decisions/adr-2036/) ("parent system" retires
    for "inside"; "subsystem" stays), #1248 (its levels and the `drift` rename, on the Relationships page),
    [ADR-1282](/developer/architecture/decisions/adr-1282/),
    [ADR-2875](/developer/architecture/decisions/adr-2875/) and
    [ADR-3200](/developer/architecture/decisions/adr-3200/).
- **Consequences:** the move is planned in
  [#3624](https://github.com/hyperscaleav/omniglass/issues/3624), one PR per phase, each green on
  `main`. History is carried forward.
