---
title: "A switch port is a path dependency, and discovery proposes edges an operator decides"
date: 2026-12-03
status: Accepted
summary: "A path edge may name the upstream's port (as a power edge names its outlet), and the port's link as the switch reports it explains the dependent. The switch's LLDP neighbor and forwarding tables are read as instance tables, and a server pass proposes each component found on exactly one port, with the entries as evidence, in a dependency_proposal table shaped like the edge (dependent, upstream, kind, outlet or port), for an operator to accept (record or move the edge) or dismiss (never propose that edge again). Nothing is applied without acceptance; a change in the tables is a new proposal, never a rewrite. LLDP names the port where it and the forwarding table disagree; an address proposes only on a port carrying one known component. The proposal table is the primitive #2895's other sources propose through"
refs: [2875, 1648, 2877, 2895, 2861]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [core entities](/concepts/fleet/core-entities/#proposed-connections-discovery-proposes-an-operator-decides), [fleet](/user-guide/basics/fleet/), [drivers](/admin-guide/catalog/drivers/), [simulation](/concepts/collection/simulation/)
- **Decision:**
  1. **A port is a column of the path edge, not a new kind.** `component_dependency` gains `port`,
     optional on a `path` edge and refused on every other kind, as `outlet` is on `power`. A switch
     port is what a device is reached through, so it is the path kind's instance, named as the
     switch's port table names it (its ifName, the instance its `link-state` lands at, ADR-2877).
     The API keeps `outlet` and adds `port` beside it rather than generalizing both into one
     instance field, so no released route changes shape (*current-best*: one `instance` field for
     both is the cleaner model, and a later breaking change could fold them). **Amended (#3752):** a
     `path` link is now stored as a connection, and its port is the connection's `from_port`
     ([ADR-3752](/developer/architecture/decisions/adr-3752/)).
  2. **A down port explains; it does not hold.** The dependency list reads each named port's
     `link-state` on its upstream (`port_state`: up, down, unknown), and the console marks a down
     port on the dependent's upstream row and the switch's downstream row, and a named port the
     switch reports no link on (*no link reported*), so a mistyped port is visible rather than
     silently explaining nothing. A PoE cut is read
     through the link it takes down (the powered device goes dark); a port that keeps its link
     with its PoE cut is not told apart in this cut. The hold a path edge carries still follows the
     upstream's own gate (ADR-1652): a port-level hold is #2895's correlation to decide.
  3. **Discovery proposes into one table, in the edge's shape.** `dependency_proposal` names the
     edge it would record (dependent, upstream, kind, outlet or port, `''` for none), its `source`
     (`switch-tables`), its `evidence` (the table, row, field, value and the port each entry
     names) and its state (open, accepted, dismissed), one row per edge shape. A source reconciles
     its open proposals on an upstream: a finding opens one or refreshes it, an exact declared
     edge is not proposed, and an open proposal it no longer finds is withdrawn. Declaring an
     edge (a create, or an accept that records or moves one) withdraws any open proposal of
     exactly that edge in the same transaction, so the list never offers what is already
     declared; a proposal of another shape stays. A dismissed row
     keeps that exact edge from being proposed again; any other shape (the component on another
     port) is a new proposal. Accepting records the edge through the same insert a create uses
     (its cycle check) or, when the two components already have an edge of the kind, moves it to
     the proposed port or outlet. Both decisions are audited. Any source may write any kind, so
     #2895's routing-data sources propose signal edges through the same table.
     **Amended (#4167):** the table is `connection_proposal`, its states are pending, approved and rejected, and a person
     decides each one in Approvals, with the rights making it by hand takes
     ([ADR-4167](/developer/architecture/decisions/adr-4167/)).
  4. **The tables and the matcher.** The switch driver reads `lldpRemTable` and
     `dot1qTpFdbTable` as instance tables named by their index (neither has a name column), and
     its port table's `ifIndex` as `port-index`, the number those tables name a port by. A pure
     matcher (`internal/discovery`) pairs the live rows with components by name, reported
     `hostname` (or its first label) and reported `mac-address`. LLDP is the neighbor's own word
     and names the port where the two tables disagree, the forwarding entry kept as evidence with
     its own port. A learned address proposes only on a port carrying one known component and
     whose LLDP neighbor, if it names a known component, is that component (an uplink carries everything beyond it). A
     component on two ports, a neighbor naming two components and a name or MAC two components
     share propose nothing. The server runs the pass once a minute, serialized across replicas by
     an advisory lock. The lldpRemLocalPortNum and the forwarding port are read as ifIndex
     (*current-best*: true of the simulated switch and of many real ones; a switch whose bridge
     port or LLDP port numbers differ needs dot1dBasePortIfIndex and lldpLocPortTable, a later
     read, and until then its proposals name the bare number, which reads no link and says so).
     A chassis ID is matched as text (*current-best*): the simulated switch serves the MAC as
     text, where a real one sends six raw octets under subtype 4, which the transport does not
     yet render as a MAC, so on real gear the chassis ID evidence does not match. A neighbor
     that names no known component leaves the forwarding table its say on that port, so a
     device advertising a factory system name is still proposed by its learned address.
     **Amended (#3808):** the tables' port is no longer read as ifIndex by a fixed rule. Each
     poll declares `port_of` (a lookup and a key expression), and a poll emitting these keys
     with no `port_of` is refused; see [ADR-3808](/developer/architecture/decisions/adr-3808/).
  5. **Scope.** A proposal is listed only when the caller reads both its ends (`component:read`),
     and an accept or a dismiss costs `component:update` on the dependent; an end outside read is
     the non-disclosing 404. **Amended (#4165):** an accept now takes what making the connection
     takes, `component:update` and `command:issue` on both components; a dismiss is as it was
     ([ADR-4165](/developer/architecture/decisions/adr-4165/)).
     **Amended (#4167):** a proposal is listed only when the caller reads both its ends and may update at least one. Approving
     and rejecting take the same rights, `component:update` and `command:issue` on both components
     ([ADR-4167](/developer/architecture/decisions/adr-4167/)).
- **Context:** #2875, found during #2861's PoE switch trial (the architect, 2026-11-28: "certain
  switch ports will have dependencies, and ideally we can automatically discover them"). AV gear
  hangs off switch ports the way it hangs off PDU outlets, and the switch already knows what is
  plugged where. The architect's rule for the dependency graph (#2895) is that discovery proposes
  and an operator accepts, never applied silently, so the proposal had to be a first-class row
  with its evidence rather than a side effect of a poll. No proposal or suggestion primitive
  existed to reuse, so this one is shaped by the edge rather than by switch ports. The simulated
  switch serves both tables from the lab world, and its port's link follows its peer, so the lab
  exercises discovery and a down port end to end.
