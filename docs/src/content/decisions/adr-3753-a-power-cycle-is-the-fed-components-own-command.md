---
title: "A power cycle is the fed component's own command, sent by what feeds it"
date: 2026-12-31
status: Accepted
summary: "`power-cycle` and `poe-cycle` are command types on the fed component. The PDU or switch sends them as its own outlet or port command, the server rechecks the connection when it hands one out, and a feeder the reader may not open gives its name alone."
refs: [3753, 3634, 3889, 1155]
---

- **Date:** 2026-12-31 | **Status:** Accepted | **Pages:** [commands](/concepts/telemetry/commands/)
- **Decision:**
  1. Two command types, `power-cycle` (an AC power connection) and `poe-cycle` (a switch port that
     powers over PoE), issued on the fed component with no params. `command:issue` there is the whole
     check, as [ADR-3889](/developer/architecture/decisions/adr-3889/) says.
  2. The command row belongs to the fed component. The value it intends, and its settlement, are the
     PDU's or switch's outlet or port: a cause needs a value from a device.
  3. The connection is checked and locked at issue, and checked again in the transaction that hands
     the command to an outpost. A cycle whose outlet or port changed is not sent: it fails if it was
     never handed out, and ends sent, not confirmed if it was.
  4. A reader who may not open the PDU gets its name and label alone, as
     [ADR-4472](/developer/architecture/decisions/adr-4472/) says of a closed end: no outlet or port, state or
     current on the card or the command, and no reading that settled it. A refusal does say why, so
     it can say that the outlet is off, gone or never reported, that the PDU or switch is down, or that
     it feeds something else, with its name and never which outlet or port (the architect's ruling,
     2026-12-31).
  5. A page on the fed component is woken when the PDU or switch is read. Rules and calculations do
     not read the outlet's values through the connection.
  6. `settled_by` gains `check`: a power cycle the server did not send.
  7. Only the shipped types are power cycles. An install's own type of the same name stays its own.
  8. Cycling a component that others get their network through is allowed, with a warning (the
     architect's ruling, 2026-12-31). The power read gives `network_dependents`: each component
     behind it over network connections, however far down, counted once and not itself. It is a
     count with no names or ids, and includes components the reader may not open, because they lose
     their network too. The API does not refuse on it.
- **Context:** #3753. The alternative for (1) was to send `set-outlet` on the PDU, which needs a
  grant on the PDU and so reaches all its outlets. A single type for both would have had one name for
  two ways of cutting power with different settling values. For (5), a read through the connection in
  rule evaluation adds work to every alarm evaluation for no ask yet.
