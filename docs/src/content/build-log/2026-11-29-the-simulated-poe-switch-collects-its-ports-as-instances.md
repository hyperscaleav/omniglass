---
title: "The simulated PoE switch collects its ports as instances, its size a model row (#2892)"
date: 2026-11-29
refs: [2892, 2877, 2875]
---

The tenth slice of the table-instances epic, ADR-2877 point 3. **A network switch's ports are a
table.** The Gantry PoE line is a new simulated family, a managed Power over Ethernet switch read over
SNMP, in 8, 24 and 48 ports. Its models differ by one field of their row, the port count: each serves
one row per port in its port table, an `snmp.Table` read as each request arrives (IF-MIB's ifTable,
ifXTable's ifName and ifHighSpeed, and the vendor arc's per-port PoE draw and error total), beside the
system group, RFC 3621's detection status and main supply watts, and the chassis (cpu, temperature,
fan, PoE milliwatts and budget used).

Its driver, `gantry-poe-snmp`, reads identity and the chassis, and its `ports` poll walks ifName,
ifOperStatus, ifHighSpeed and the two vendor columns, joined by the port's index. Each row is one
instance named by its ifName, so port 3 is `link-state[ge3]`, `link-speed[ge3]`,
`port-poe-power[ge3]` and `port-error-count[ge3]`, and no catalog type names a port: `link-state`
widens to a switch port and the three metrics are generic. The one driver reads every model, the rows
it serves being the only difference.

The ports are wired by a fixed rule, so a room's rack is the same every time: the bar on port 1, the
camera on 2, the codec on 3, the touch panel on 4, the scheduling panel on 5, the people counter on 6,
the control processor on 7, the last port the uplink and every port between them empty. A port's
peer is the component of that product in the switch's own room, named by an identity token in the
port's defaults; a room without it leaves the port empty, and an empty port is down at no speed and
no power. A new room-peer form, `{room-component:mac:<product>}`, is the MAC derived from the
peer's id, the one it reports of itself where its family reports a MAC, so the switch can say what it
learned on each port. A model's state overlay (each model carries its own ports) now expands its
identity tokens per room like the family's state; before, a token in an overlay stayed its text.

What a real switch knows of its neighbors is served and not collected, for #2875's dependency
discovery to read: LLDP-MIB's `lldpRemTable` (each peer's chassis MAC, port and system name) and
Q-BRIDGE-MIB's `dot1qTpFdbTable` (each peer's MAC and the port it was learned on). The divisible
conference standard gains a `network-switch` slot, filled by the PoE 8 in the corporate lab's
Auditorium and in both dev-fleet boardrooms (whose room peers are the fleet's, the dev lab placing
nothing in a room).

The driver contract names a walk's served rows as the poll does, by the declared name column read
from the agent apart from the collector, so it holds every port of every model to its four signals
(84 table rows across the shipped walks), and a focused test holds the switch's walk to `ge1` through
`geN` on each model in the family's own table.
