---
title: "What a component or system relies on is one graph of typed relationships"
date: 2026-12-14
status: "Accepted"
summary: "Components and systems form one graph joined by typed relationships: manages, schedules, membership, runtime and connection. Each type is a catalog row with a closed set of behaviors, stored in its own table and declared by drivers through provides and uses. A system slot is filled by a component or child system through membership, or by a service's record through its manages row. Placement, product, tags and lifecycle stay fields; location is the one tree. It replaces dependencies, identity bindings, system members, slot assignments and the instance parent columns"
refs: [3624, 3756, 50, 422, 752, 1743, 1002, 1248, 2036, 3331, 1282, 2877, 2875, 2895, 2910, 2927, 3062, 3200, 3249, 3556, 3601, 3605, 3607, 3625, 4544]
---

- **Date:** 2026-12-14, revised 2026-12-18 and 2026-12-19 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/), [core entities](/concepts/fleet/core-entities/), [collection](/concepts/collection/), [alarms and actions](/concepts/health-and-alarms/alarms-actions/), [commands](/concepts/telemetry/commands/), [identity and access](/concepts/access/identity-access/), [health](/concepts/health-and-alarms/health/), [outposts](/concepts/collection/outposts/)
- **Context:** Omniglass manages systems, and a system works only when what it relies on works.
  Today those facts live in stores that do not read each other: dependencies and their
  proposals, the component and system parent columns, system members, slot assignments, and
  identity bindings with their unbound inbox
  ([ADR-1282](/developer/architecture/decisions/adr-1282/)). One PDU outlet is
  written four times; health cannot see dependencies and correlation cannot see slots;
  component and system alarms group two ways
  ([ADR-3200](/developer/architecture/decisions/adr-3200/)); that a cloud reports on a
  system is invisible to alarms.
- **Decision:** the [relationships page](/concepts/fleet/relationships/) holds the detail as each phase builds it;
  these are the choices.
  1. **One graph.** Components and systems are joined by relationships, each word the same in the API,
     the console and the docs. A recorded state change, once also called an "edge", is a
     transition (the shipped word). "Edge outpost" and "at the edge" keep their network meaning.
  2. **One catalog row per relationship type**, rendered into the generated
     relationship type catalog on the [relationships page](/concepts/fleet/relationships/). A row
     has an upstream and a downstream and can name an instance on either end. Each type says how
     many upstreams it allows and which behaviors it has (explains, routes values, commands,
     inherits); behaviors are a closed set the code owns. Five types:
     - **Manages** ("manages", "managed by"): one thing adds management to another, and Omniglass
       often reaches it that way, such as a cloud platform and the displays and codecs it manages
       (XiO Cloud, SageVue, SystemOn, ZDM), a control system and the sensors on its bus, or a DSP
       server and its DSP children. Relaying data is secondary. The instance is a record on the
       managing component, with its key and value. It carries values in, and commands and declared
       values out.
     - **Schedules** ("schedules", "scheduled by"): a booking service describes how a room is
       used rather than managing it. The instance is a calendar resource ID. Added bare in phase 1
       (one table and a type catalog entry, rows and history only) to hold the booking services'
       records on rooms; both lab booking services use it, the pushed booking service and the
       polled `scheduling-service`. Booking slot fills come with the bookings work
       ([#3062](https://github.com/hyperscaleav/omniglass/issues/3062)). In 0.3.0 its only
       behavior is routes values; it explains nothing and is not a grid row until #3062.
     - **Membership** ("member of", "has member"): a component or child system sits in a system,
       on one of its slots.
     - **Runtime** ("runs on", "runs"): it stops running when the upstream stops, such as a card
       in a frame's bay. Built with bays.
     - **Connection** ("connected to"): port to port, with one medium from a medium catalog and one
       or more protocols from a protocol catalog, each protocol with its own direction. Power,
       network, signal and control are protocols, not types; behaviors such as explains, takes
       down and gates live on the protocol catalog. Built after the connection design.
       **Amended (#3752):** which alarm causes which stays a list in the code, and the gate is on the kind of
       connection ([ADR-3752](/developer/architecture/decisions/adr-3752/)).
       **Amended (#4174):** which alarm causes which is a correlation rule in a table
       ([ADR-4174](/developer/architecture/decisions/adr-4174/)).
  3. **One table per type.** There is no containment type: where a thing sits is a field (decision 10).
  4. **Drivers declare relationships** with `provides` and `uses`; each function's `identity:` block becomes its `record_key`, keeping its
     own extract path. A
     record is stored on what it describes; a part of an upstream stays on it and is read
     through. A push token never decides where a record lands: only a component can own a push,
     and a managing component's keyed records land through its manages rows (a booking service's
     through its schedules rows). A collection path, such as a sensor on a processor's bus, is an
     explicit manages row with the bus address as its record key; when the managing component is
     down, what it manages reads as unreachable, not failed.
     Amends [ADR-0422](/developer/architecture/decisions/adr-0422/) (a system's values arrive
     through a relationship, not a push naming it),
     [ADR-0752](/developer/architecture/decisions/adr-0752/) (the fence is unchanged and now
     covers a service's records) and [ADR-1743](/developer/architecture/decisions/adr-1743/)
     (the push face renders keyed records under the service).
  5. **One manages type for values in and commands out.** What a managing component can do is what
     its driver exposes: its commands come from the driver's own command listing, with no flag on
     the row. A manages row is logical and carries no protocol; a managed thing also has its own
     connections for how it is wired, and the two records coexist. An application protocol such as
     HTTPS may be added to a manages row later as an optional field.
  6. **Instances are the rows an upstream reports**, named on a relationship by `upstream_instance` and
     `downstream_instance`, and a form labels that input by its row
     noun; [#2910](https://github.com/hyperscaleav/omniglass/issues/2910) stands, so products
     declare no counts.
  7. **A system reads its slots.** A slot is filled by a component or a child system through
     membership, or, for a `serves` slot, by a service's record through its manages row (a booking
     service's through its schedules row, with the bookings work); how a system turns its slots
     into health is the health model (#3331's ADR). Membership is for things that sit in a system;
     manages and schedules are for things that describe it. One managing component serves the whole
     fleet, with one manages or schedules row per record. A system may fill a slot on any system
     the caller may write; there is no "inside" rule.
     **Amended (#3756, 2026-12-24):** there is no `serves` slot. A slot asks for a service by the
     component type it accepts, as it asks for a display: **UCC Service**, **Booking Service** or
     **Recording Service**, or **Service** for any of them. So a driver no longer says what its
     records serve; the `serves` field is gone from the driver spec, and no release had it. The service
     fills it through its manages row and never becomes a member
     ([ADR-3756](/developer/architecture/decisions/adr-3756/)).
  8. **An alarm is a consequence of a root only in each type's scope**, as the per-type
     consequence scope table on the [relationships page](/concepts/fleet/relationships/) says, and
     only along the relationship types its own rule's consequence grid allows. The grid sits on the
     downstream rule, defaults from what the rule reads, and may narrow a type to named upstream
     rules; it never links one rule to another, and the upstream's open alarm is the root. The
     built-in connection-loss and unknown-data rules ship with manages allowed, narrowed to the
     managing component's own offline and unreachable rules, so a down managing component explains
     the lost data of what it manages but not a fault the thing reports about itself. Held commands
     are roots, and one root chooser serves component and system alarms. An alarm that reads
     several sources is a consequence only when every failing source has a root. The shipped words
     root alarm and consequence stay.
  9. **Permission per type:** update on the downstream plus the type's upstream permission; no
     separate relationship permission. (**Amended (#3889):** making a manages or schedules row now takes
     `component:update` and `command:issue` on both components, or update on both ends when it leads to a
     system, and update on either end ends one,
     [ADR-3889](/developer/architecture/decisions/adr-3889/).) (**Amended (#4165):** a connection
     follows the same rule, and the list names what feeds a component its reader can read, with its port and no id,
     [ADR-4165](/developer/architecture/decisions/adr-4165/).) Access to a system is access to all its data, including
     values that arrive through manages and schedules rows. Every relationship list (a system's, a
     component's, the fleet's, and a managing component's own page) holds only what the viewer can
     read and says nothing of what it leaves out: no name and no count. **Amended (#4472):** every relationship is listed,
     and an end the viewer cannot read is its name and label alone
     ([ADR-4472](/developer/architecture/decisions/adr-4472/)). A service's unmatched records
     show only to someone who may update the service (`component:update`) (a service outside read is a 404, one readable but not updatable a
     403). Each unmatched record carries the `relationship_type` that would match it, the type its
     service's driver provides for that key: manages, or schedules for a booking service's room.
     Membership widens no grant until system parents come out (decision 10), when it takes over
     access scope. **Amended (#4588):** system parents are gone, and membership gives no right
     ([ADR-4588](/developer/architecture/decisions/adr-4588/)).
  10. **Fields, not relationships.** A field says where or what something is: one value from a
      tree or list the customer keeps. Location is the one tree, from campus to room, with systems
      at its ends. Product, tags and lifecycle are fields. Type parents stay, as true inheritance.
      Instance parents come out: system parents once membership carries access scope, the tag and
      variable cascade and notification batching; component parents once runtime bays are built.
      **Amended (#4588):** system parents are gone, and access goes by a role on the system or on a
      location it is in ([ADR-4588](/developer/architecture/decisions/adr-4588/)).
      **Amended (#3781):** the test for fact versus relationship is [ADR-3781](/developer/architecture/decisions/adr-3781/).
  11. **One cycle check.** The relationship engine refuses a cycle in any type that inherits or
      explains, so a system cannot be a member of a system that is a member of it.
  **Amended (#4544, 2026-12-31):** for systems, one check follows memberships and parents together, at every
  write of either, under one lock. No system can go inside one it already holds by any mix of the two. A
  loop already stored stays, and only a new write is refused. Creating a system under a parent does not run
  the check: a system that does not exist yet holds nothing, so it cannot close a loop. **Amended (#4588):**
  there are no parents, so the check follows memberships only.
  12. **Manages and schedules** (decided 2026-12-19). Observation and management are one type,
      **manages** ("manages" / "managed by"); it was briefly named proxy on 2026-12-18. These
      platforms mainly add management; relaying data is secondary. Booking services get a fifth
      type, **schedules**, added bare in phase 1; booking slot fills come with the bookings work
      ([#3062](https://github.com/hyperscaleav/omniglass/issues/3062)). Built in #3633: the
      `observation` type and its table became `manages`, and its history rows now say manages.
      The phase 1 migration moved each identity binding to a relationship: a booking binding (key
      `sched-room-id` or `booking-room-id`, to a system) to a schedules row, every other one to a
      manages row. Every relationship is on a record, except membership; none is on a port. The word follows the
      type: a value, firing or alarm names the service it came through as "managed by" over a
      manages row and "scheduled by" over a schedules row, by the service's label.
      **Amended (#3755):** a membership is on no record: it joins a component or a system to the
      system it is a member of, and carries no key or value.
- **Note (2026-12-21, [#3755](https://github.com/hyperscaleav/omniglass/issues/3755)):** membership is
  built. `membership_relationship` replaces system members, and `slot_fill` replaces slot assignments;
  each fill hangs on a membership row. (**Amended (#3756, 2026-12-24):** a service's fill hangs on its manages row
  instead, [ADR-3756](/developer/architecture/decisions/adr-3756/).) The migration
  carries every member and assignment forward, and a child system in a slot becomes a member of the
  system it fills. A system is a member of another only while it fills one of its slots. (**Amended (#4569):** a system can be
  a member with no slot, [ADR-4569](/developer/architecture/decisions/adr-4569/).) The inside rule
  is gone: a system fills a slot on any system the caller may write, and the loop check (decision 11)
  refuses A a member of B when B is already a member of A at any depth. Membership is made through the
  system's members and slots; `POST /relationships` refuses it. Until system parents come out
  ([#3780](https://github.com/hyperscaleav/omniglass/issues/3780)), which systems are inside a system
  for an alarm's root still follows parents. (**Amended (#4544, 2026-12-31):** it follows memberships too.
  Inside a system are the systems that fill its slots, which are its members, the systems it is the parent of,
  and theirs, at any depth, so a cause in any of them reads as the system's own. It changes only `own` or `impacted`:
  a child system in no slot still moves nothing in the outer one's health.) (**Amended (#4588):** there
  are no system parents, so inside a system is its members, at any depth.) Deleting a component or a system that fills a slot ends its
  fills in the same step, each audited, where it was refused before
  ([ADR-0051](/developer/architecture/decisions/adr-0051/) is amended to match).
- **Rejected:**
  - Keeping the stores apart and adding another for clouds.
  - One generic relationship table: weak constraints, and every hot path filters by type.
  - Containment as a type or a column: where a thing sits is its location, and a frame's card is a
    runtime bay.
  - Observation and management as two types: what a managing component can do is what its driver
    exposes, so a second type or a flag on the row adds nothing.
  - A booking service as a manages row: it describes how a room is used rather than managing it.
  - The names edge (a graph word an operator would have to learn; it also clashed with the
    outpost and state-change senses), relation (reads as a database term), report (KPI and SLA
    reports), `at` (a time), setting (a platform preference), platform (it means Omniglass's own
    install), access (clashes with permissions), proxy (these platforms mainly add management,
    not relay data), assignment and link, and any other console label that differs from its
    API field.
  - Network, power and signal as types: one cable often carries several, so they are protocols
    on one connection.
  - A service record filling a slot through membership: the whole service would become a member
    of every room it serves.
  - Storing a cloud's records on the cloud: wider read scope, the instance cap, lost history,
    one root for every system.
  - Product outlet and port counts: they reverse #2910.
  - Listing a standard's expected services beside its slots: a second way for a system to need
    things.
  - A component per system for each service (a placeholder in every system): thousands of made-up
    components, each with its own credentials and polling.
  - A slot's count as a quorum.
  - Routes and paths as stored relationships: a route is live configuration a driver reports as a
    value, and a path is worked out by chaining connections and routes when someone asks.
- **Reverses and amends:**
  - Reverses [ADR-3556](/developer/architecture/decisions/adr-3556/)'s rejection of a stored
    feed relationship.
  - Reverses [ADR-2895](/developer/architecture/decisions/adr-2895/)'s "along every kind of
    dependency": an alarm is a consequence of a root only in each type's scope.
  - Reverses the option [ADR-2927](/developer/architecture/decisions/adr-2927/) rejected,
    "raising the alarm and marking it consequential"; its rule that probe samples land in
    history stands.
  - Amends [ADR-2036](/developer/architecture/decisions/adr-2036/) ("parent system" retires
    for membership; "subsystem" stays), #1248 (its levels and the `drift` rename, on the Relationships page),
    [ADR-1282](/developer/architecture/decisions/adr-1282/),
    [ADR-2875](/developer/architecture/decisions/adr-2875/) and
    [ADR-3200](/developer/architecture/decisions/adr-3200/).
- **Consequences:** the move is planned in
  [#3624](https://github.com/hyperscaleav/omniglass/issues/3624), one PR per phase, each green on
  `main`. History is carried forward. In 0.3.0 the old dependency table keeps grouping power,
  host, path and signal alarms beside the new tables; the consequence grid lists those kinds under
  their future names, so rules written against it survive the move to connections and runtime.
