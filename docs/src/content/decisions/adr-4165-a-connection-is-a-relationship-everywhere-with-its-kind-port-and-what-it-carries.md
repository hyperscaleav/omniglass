---
title: "A connection is a relationship everywhere, with its kind, port and what it carries"
date: 2026-12-29
status: Accepted
summary: "Power, network and signal links leave the dependency routes. They are relationships of the type connection, read, made and ended like the rest, each with its kind, its port and what it carries. Making one takes update and command on both components, and update on either end ends it. A reader sees the name and port of what feeds a component they can read, with no id. The words path, power and signal become network, ac_power, video and audio."
refs: [4165, 3752, 3624, 3633, 3889, 3869, 4036, 3808, 3635, 4167]
---

- **Date:** 2026-12-29 | **Status:** Accepted | **Pages:** [core entities](/concepts/fleet/core-entities/#connections-and-hosts-what-a-component-needs), [relationships](/concepts/fleet/relationships/#reading-relationships), [explore your fleet](/user-guide/basics/fleet/#relationships), [commands](/concepts/telemetry/commands/#the-hold-set-follows-connections-and-hosts), [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms)
- **Context:** [ADR-3752](/developer/architecture/decisions/adr-3752/) stored each cable or link as a connection, but
  people still read and wrote it as a dependency, in words of its own (path, power, signal). So one cable had two names,
  and the console joined two lists to show one.
- **Decision:**
  1. **One read and one write.** `connection` is a relationship type. The relationship routes list, make, end and purge
     it, and carry its `kind`, `upstream_port`, `port_state` and `carries`. The dependency routes keep only host links,
     until [#3635](https://github.com/hyperscaleav/omniglass/issues/3635).
  2. **One word for one thing.** The API, the console and the docs all read the kinds, their labels and their verbs from one
     catalog. A cause travels along `network`, `ac_power`, `video` or `audio`, where it said path, power or signal.
     A signal link for control is an `rs232-control` connection.
  3. **Rights as for manages.** Making a connection takes `component:update` and `command:issue` on both components,
     and accepting a proposed one takes the same. Update on either end ends one. Connections made earlier stay.
  4. **What feeds it is named.** A reader who can read a component sees the name, the label and the port of what feeds
     it, with no id, when they cannot open that. What a component feeds and they cannot open is left out, with no count.
     **Amended (#4472):** both ends are listed, by name and label alone, with no port on the end the reader cannot open
     ([ADR-4472](/developer/architecture/decisions/adr-4472/)).
  5. **PoE is read off the port.** The list adds PoE to a network link while the switch says the port gives power. It
     is never stored on the link, so an older link shows it too.
  6. **Rules read the ports by what leaves them.** `component.dependent_ports` becomes
     `component.connection_ports.network.source`. A migration rewrites saved rules. Their history and their open alarms stay.
  7. **A hold says what takes the endpoints down.** The outpost is told `reboot` or `power`. It is a new field, so an
     older outpost ignores it.
  8. **On the Relationships tab a connection is a row of its own,** never folded under a system. The tab's rule holds: only
     what a component manages is folded ([ADR-4036](/developer/architecture/decisions/adr-4036/) decision 8).
- **Rejected:**
  - Keeping the old routes as aliases. They would need two sets of words for one row, and there is no production install.
  - Listing every connection of the fleet with no end named. Most components have several, so it is refused, as it is for
    memberships.
  - Counting what a reader cannot see. A count beside a named switch says how much of the fleet is hidden.
- **Amends:** [ADR-3624](/developer/architecture/decisions/adr-3624/) decision 9,
  [ADR-3633](/developer/architecture/decisions/adr-3633/) decision 4 and
  [ADR-3752](/developer/architecture/decisions/adr-3752/) decision 6.
