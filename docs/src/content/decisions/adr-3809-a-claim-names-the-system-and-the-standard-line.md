---
title: "A connection's claim can name the system and the standard's line it came from"
date: 2026-12-31
status: Accepted
summary: "A standard declares connections between slot positions. Filling a system's slots makes them as ordinary connections, each with a claim that names the system and the standard's line. A refill moves only that system's claim, and the connection ends when its last claim goes. Where a connection comes from is worked out on read. A system can choose another port for a line, or that it is not wired there, and only that choice is stored."
refs: [3809, 3752, 3889, 3869, 3756]
---

- **Date:** 2026-12-31 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/#connections-a-standard-declares), [standards](/admin-guide/catalog/standards/#connections-what-is-cabled-to-what), [data model](/developer/architecture/data-model/)
- **Decision:** (#3809)
  1. **Real connections, not a view.** Filling both ends makes a connection through the one write rule
     ([ADR-3752](/developer/architecture/decisions/adr-3752/)). Alarms, holds and polling read it like any
     other.
  2. **The claim says who.** `connection_claim` gains the source `standard`, with the system and the
     standard's line. Two systems that share a connection hold one claim each.
  3. **Only this system's claim moves.** A refill releases it from the old connection and places it on
     the new one. A connection with no claim left ends.
  4. **Both ends are checked, before any write.** `component:update` and `command:issue` on each, as for a
     connection made by hand ([ADR-3889](/developer/architecture/decisions/adr-3889/)). Releasing a claim
     takes `component:update` on either end of the old connection.
     This narrows [ADR-4147](/developer/architecture/decisions/adr-4147/): a create that makes
     connections needs these rights, not only the create permissions.
  5. **Nothing a standard does reaches a built system by itself.** A new, changed or removed line shows
     on each system to apply (the architect, 2026-12-31). Applying a removal gives up the claim, and the
     same holds for what an old standard declared after a system moves to another. The same line declared
     again before then takes the connection back.
  6. **Where it comes from is worked out on read**, by comparing the system's connections with its
     standard's lines. Nothing about it is stored to go stale.
  7. **Connections belong to their components** (the architect, 2026-12-31). Deleting a system drops its
     claims and ends nothing. A connection left with no claim gets a claim of its own when a system takes
     it up, so that system letting go never ends it.
- **Amended (#3809):** a system can differ from one line: another port, or not wired there.
  1. **Only the choice is stored.** `system_connection_choice` holds the system, the standard's line, and
     either "not wired" or the ports chosen. A port left empty follows the standard. It is keyed by the
     line and not by a connection, so it holds through a refill and through later changes to the line.
     "Changed here" and "Not wired here" are worked out on read from it.
  2. **The connection moves at once**, by this system's claim alone, or the write is refused whole. It is
     refused when a connection this system cannot move is in the way, so a system never gives one up for
     one it does not get. Going back when the system holds nothing is never refused for that reason: what
     is there stays, and the row says how it differs.
  3. **Changing what a system expects takes `system:update`.** A connection it makes takes
     `component:update` and `command:issue` on both ends, and one it gives up takes `component:update` on
     either end, as above.
  4. **A choice is about one line of one standard.** A line withdrawn takes its choices with it, and what a
     system still holds for it shows as a removal to apply, changed there or not. A system moved to another
     standard keeps its choices unused, and has them again if it moves back.
  5. **Not chosen:** keeping the choice on the claim, which ends with the claim and so could not say "not
     wired here". Waiting for Apply to move the connection, which would leave the person's own change
     undone on the page where they made it.
- **Context:** every system built from a standard is cabled the same way, and drawing that by hand on each
  one is the work the standard exists to remove.
- **Not chosen:** showing the standard's lines on a system without making connections, which alarms could
  not read. Applying an edit to every built system at once, which would move cables nobody had looked at.
