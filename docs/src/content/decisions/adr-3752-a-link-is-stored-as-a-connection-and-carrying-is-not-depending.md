---
title: "A link is stored as a connection, and carrying is not depending"
date: 2026-12-28
status: "Accepted"
summary: "Power, network and signal links are stored as connections: one row for each cable or link, with the protocols it carries and who relies on it. Each protocol names the end that provides it, and only that makes the other end depend on it. One table worked out from the connections and the host links is what alarms, holds and polling read. One write rule in Go makes, moves or refuses. A control link no longer explains a missing signal."
refs: [3752, 3624, 3779, 3808, 2895, 1652, 1648, 2875, 3635, 3663]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [core entities](/concepts/fleet/core-entities/#how-a-connection-is-stored), [relationships](/concepts/fleet/relationships/), [data model](/developer/architecture/data-model/), [storage](/developer/architecture/storage/)
- **Context:** A power, path or signal link was one row that said "this component depends on that one".
  That says too little about a cable. One cable can carry two things. Two switches can be joined
  with neither one above the other. A link had no input port, and a link that moved kept no trace of
  where it was. [ADR-3624](/developer/architecture/decisions/adr-3624/) ruled that such a link is a
  connection. This is how connections are stored.
- **Decision:**
  1. **Three tables hold the facts.** `connection_relationship` is one cable or link: its two
     ends, their ports, its kind and medium, when it was made and when it ended.
     `connection_relationship_protocol` is what it carries. `connection_claim` is who relies on it:
     a person, an accepted proposal, or the move from the old table. **Amended (#3809):** or a
     line a standard declares, for a system
     ([ADR-3809](/developer/architecture/decisions/adr-3809/)). The kinds, media and
     protocols are declared in code and written by the boot seed, as the port types are
     ([ADR-3808](/developer/architecture/decisions/adr-3808/)). Only what today's links
     need is there.
  2. **Carrying is not depending.** A protocol on a connection has a direction, which way it flows, and a
     provider, the end the other one depends on for it. Only the provider makes a dependency.
     A protocol with no provider is carried and nothing more, so a ring of switches holds nothing.
  3. **One table to read.** `connection_edge` has one row for each protocol of a live connection that has a
     provider. The host links, which stay in `component_dependency` until
     [#3635](https://github.com/hyperscaleav/omniglass/issues/3635), are copied in. The choice of an
     alarm's cause, the hold sets, the path gate and the simulator's wiring read it and nothing
     else, so no read joins two stores. A cable with two protocols has two rows, so a read that wants pairs must
     ask for each pair once.
  4. **One write rule, in Go.** A new connection is made, or takes the place of the one there, or is
     refused. Two connections cannot share a known input port, nor join the same two components for the
     same protocol while either names no input port. A person's write is then refused, and an accepted
     proposal moves the link: the old connection ends and a new one is made. A loop is refused.
     **Amended (#4167):** a proposal is approved in Approvals, and says which connection it ends
     ([ADR-4167](/developer/architecture/decisions/adr-4167/)).
     The rows, the derived rows and the audit rows are one transaction. A unique index backs the rule
     for the input port, and another for a pair with no input port.
  5. **A control link explains no missing signal.** It carries commands, not a picture. This amends
     [ADR-2895](/developer/architecture/decisions/adr-2895/), where every role behaved the same.
     An open alarm that named such a cause is checked again after the upgrade, loses it, and people are
     told about the alarm.
  6. **The dependency routes stay as they were.** They read and write the same words, and their audit rows keep
     the name `component_dependency`. An accepted move is one update, on the link that ended, and
     names the connection that took its place. The move answers with that connection, so its id and
     its creation time are new. Before, the old row was changed in place and kept both.
     **Amended (#4165):** the dependency routes keep only host links. Connections are read, made and ended as
     relationships, and their audit rows say `relationship`, [ADR-4165](/developer/architecture/decisions/adr-4165/).
- **Rejected:**
  - A trigger on the old table that keeps the new ones in step. Two shapes would hold the same fact,
    and the rule for who may move a link would live in SQL.
  - Reading the connections and the host links together in each alarm read. A walk over two stores cannot use
    one index, and it was slower in a trial on a large fleet.
  - A trigger that keeps `connection_edge` up to date. The rows come from the write rule alone, so
    the code that decides them can be read and tested in Go. One trigger does remain: a row that goes marks its
    dependent to be checked again ([#3663](https://github.com/hyperscaleav/omniglass/issues/3663)). It
    also sees the rows a deleted component takes with it.
  - Storing which alarm causes which on the protocol. The list stays in the code, and each cause names the
    protocols it travels along. **Amended (#4174):** the list is the correlation rules, and each names its protocols
    ([ADR-4174](/developer/architecture/decisions/adr-4174/)).
  - Marking a network link as carrying PoE because the switch reports power on the port. That is a
    reading, and it changes; the link is what was declared. **Amended (#4165):** this stands for
    what is stored. The list adds PoE while the switch says the port gives power, [ADR-4165](/developer/architecture/decisions/adr-4165/).
  - Making the move in one migration. The tables, the rows and the dropped columns are three, so the
    data move can be run twice in a test and undone.
- **Consequences:** Going back down puts each live link in the old table. A connection that had
  already ended has no place there, and only the audit log keeps it.
