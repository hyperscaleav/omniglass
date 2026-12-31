---
title: "Every relationship is listed, and an end you cannot open is its name"
date: 2026-12-30
status: Accepted
summary: "Every relationship of a row you can read is listed. An end you cannot open is its name and label as plain text, with no id, link, health, tags, type, location or port. One rule covers relationships, host links, members, slots and ports. Amends ADR-3633, ADR-3869, ADR-4165 and ADR-3624."
refs: [4472, 3633, 3869, 4165, 3624]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#scopes-and-scope-operators), [relationships](/concepts/fleet/relationships/#reading-relationships), [the fleet](/user-guide/basics/fleet/)
- **Decision:** (#4472) A list of what a row is joined to leaves nothing out.
  1. **The rule.** An end the reader cannot open is its name and label, with no id and nothing else of it.
     It covers relationships and connections, host links, a system's members, the occupants of its slots,
     the systems inside it, and what is plugged into a port.
  2. **What goes with the end.** The port on it goes too. Where it is the end that reports, so do the
     record's key and value, when it was last reported and whether it is missing.
  3. **What stays.** The relationship's own id, type, kind, how it was made and when: either end may end
     it (#3889), and ending it needs the id.
  4. **Never read.** The storage query selects none of the withheld columns for that row.
  5. **Where the names go.** A row of a list keeps its place with no id. Where a list carries ids or
     health for what it names (slot occupants, loose members, port ends), the closed ones are a list of
     their own beside it.
- **Context:** the architect, 2026-12-30: a related system outside your access is "a plain text reference
  like all other relationships that we can't access". The pages already named some things a reader could
  not open (ADR-3869), while their lists dropped others with no count, so a system's relationships looked
  complete when they were not.
- **Changes earlier rulings:** [ADR-3633](/developer/architecture/decisions/adr-3633/) decision 4 and
  [ADR-3869](/developer/architecture/decisions/adr-3869/), which left these rows out.
  [ADR-4165](/developer/architecture/decisions/adr-4165/) decision 4, which showed a hidden feeder's port
  and hid what a source fed. [ADR-3624](/developer/architecture/decisions/adr-3624/) decision 9.
- **Cost accepted:** anyone who reads one end of a connection now learns the name of the other. A reader of
  a PDU learns what it feeds. They no longer learn which outlet feeds a display they can read, which
  ADR-4165 gave them.
- **Not chosen:** keeping the feeder's port. The ruling gives a name and a label, and a port is a fact
  about the thing that cannot be opened.
